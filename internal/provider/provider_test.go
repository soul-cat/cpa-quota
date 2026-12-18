package provider

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"

	"cpa-quota/internal/hostapi"
	"cpa-quota/internal/model"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

type fakeResponse struct {
	status int
	body   string
}

type capturedCall struct {
	method string
	header http.Header
	body   []byte
}

func fakeClient(t *testing.T, routes map[string]fakeResponse) *hostapi.Client {
	t.Helper()
	return fakeClientCapture(t, routes, nil)
}

func fakeClientCapture(t *testing.T, routes map[string]fakeResponse, captured map[string]capturedCall) *hostapi.Client {
	t.Helper()
	call := func(method string, payload []byte) ([]byte, error) {
		if method != "host.http.do" {
			t.Fatalf("unexpected host method %s", method)
		}
		var request struct {
			Method  string              `json:"method"`
			URL     string              `json:"url"`
			Headers map[string][]string `json:"headers"`
			Body    []byte              `json:"body"`
		}
		if err := json.Unmarshal(payload, &request); err != nil {
			t.Fatalf("decode host request: %v", err)
		}
		if captured != nil {
			captured[request.URL] = capturedCall{
				method: request.Method,
				header: http.Header(request.Headers),
				body:   request.Body,
			}
		}
		response, ok := routes[request.URL]
		if !ok {
			response = fakeResponse{status: 404, body: `{"error":"not found"}`}
		}
		result, _ := json.Marshal(map[string]any{
			"StatusCode": response.status,
			"Headers":    map[string][]string{},
			"Body":       []byte(response.body),
		})
		return json.Marshal(map[string]any{
			"ok":     true,
			"result": json.RawMessage(result),
		})
	}
	return hostapi.New(call, "callback")
}

func contextFor(t *testing.T, provider, auth string, routes map[string]fakeResponse) *Context {
	t.Helper()
	return NewContext("idx", provider, []byte(auth), nil, nil, fakeClient(t, routes))
}

func contextForCapture(t *testing.T, provider, auth string, attributes map[string]string, routes map[string]fakeResponse, captured map[string]capturedCall) *Context {
	t.Helper()
	return NewContext("idx", provider, []byte(auth), nil, attributes, fakeClientCapture(t, routes, captured))
}

func codexRoutes() map[string]fakeResponse {
	return map[string]fakeResponse{
		codexUsageURL:        {status: 200, body: `{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_after_seconds":600}}}`},
		codexResetCreditsURL: {status: 200, body: `{"available_count":1}`},
		codexResetConsumeURL: {status: 200, body: `{"code":"reset"}`},
	}
}

func findBucket(group model.QuotaGroup, window string) *model.QuotaBucket {
	for index := range group.Buckets {
		if group.Buckets[index].Window == window {
			return &group.Buckets[index]
		}
	}
	return nil
}

func TestCodexFetch(t *testing.T) {
	ctx := contextFor(t, "codex", `{"access_token":"tok","account_id":"acc"}`, map[string]fakeResponse{
		codexUsageURL: {
			status: 200,
			body: `{
				"plan_type":"plus",
				"rate_limit":{"primary_window":{"used_percent":42,"limit_window_seconds":18000,"reset_after_seconds":600},
				              "secondary_window":{"used_percent":7,"limit_window_seconds":604800,"reset_at":1790500000}},
				"credits":{"balance":"12.5"}
			}`,
		},
		codexResetCreditsURL: {
			status: 200,
			body:   `{"available_count":2}`,
		},
	})
	response, err := codexProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if response.Subscription == nil || response.Subscription.Plan != "plus" {
		t.Fatalf("plan = %#v", response.Subscription)
	}
	if len(response.Groups) != 1 || len(response.Groups[0].Buckets) != 2 {
		t.Fatalf("groups = %#v", response.Groups)
	}
	if bucket := findBucket(response.Groups[0], "five_hour"); bucket == nil || !near(bucket.RemainingFraction, 0.58) {
		t.Fatalf("five hour bucket = %#v", bucket)
	}
	if bucket := findBucket(response.Groups[0], "weekly"); bucket == nil || !near(bucket.RemainingFraction, 0.93) {
		t.Fatalf("weekly bucket = %#v", bucket)
	}
	if len(response.Summary) != 2 {
		t.Fatalf("summary = %#v", response.Summary)
	}
}

func TestCodexFetchUsesSIWC(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "codex",
		`{"access_token":"outer","account_id":"outer-acc","use_siwc":true,"siwc":{"access_token":"siwc-token"}}`,
		nil, codexRoutes(), captured)
	if _, err := (codexProvider{}).Fetch(ctx); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	usage := captured[codexUsageURL]
	if got := usage.header.Get("Authorization"); got != "Bearer siwc-token" {
		t.Fatalf("usage authorization = %q", got)
	}
	if got := usage.header.Get("Chatgpt-Account-Id"); got != "" {
		t.Fatalf("usage account header = %q", got)
	}
	resetCredits := captured[codexResetCreditsURL]
	if got := resetCredits.header.Get("Authorization"); got != "Bearer siwc-token" {
		t.Fatalf("reset credits authorization = %q", got)
	}
	if got := resetCredits.header.Get("Originator"); got != "" {
		t.Fatalf("reset credits originator = %q", got)
	}

	if _, err := (codexProvider{}).Reset(ctx); err != nil {
		t.Fatalf("reset: %v", err)
	}
	consume := captured[codexResetConsumeURL]
	if consume.method != http.MethodPost || consume.header.Get("Authorization") != "Bearer siwc-token" {
		t.Fatalf("consume call = %#v", consume)
	}
}

func TestCodexFetchSIWCFallsBackToOuterToken(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "codex",
		`{"access_token":"outer","account_id":"outer-acc","use_siwc":true}`,
		nil, codexRoutes(), captured)
	if _, err := (codexProvider{}).Fetch(ctx); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	usage := captured[codexUsageURL]
	if got := usage.header.Get("Authorization"); got != "Bearer outer" {
		t.Fatalf("usage authorization = %q", got)
	}
	if got := usage.header.Get("Chatgpt-Account-Id"); got != "outer-acc" {
		t.Fatalf("usage account header = %q", got)
	}
	if got := captured[codexResetCreditsURL].header.Get("Originator"); got != "Codex Desktop" {
		t.Fatalf("reset credits originator = %q", got)
	}
}

func TestCodexFetchSIWCFromAttributes(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "codex",
		`{"access_token":"outer","account_id":"outer-acc","siwc":{"access_token":"siwc-token"}}`,
		map[string]string{"use_siwc": "true"}, codexRoutes(), captured)
	if _, err := (codexProvider{}).Fetch(ctx); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got := captured[codexUsageURL].header.Get("Authorization"); got != "Bearer siwc-token" {
		t.Fatalf("usage authorization = %q", got)
	}
}

func TestClaudeFetch(t *testing.T) {
	ctx := contextFor(t, "claude", `{"access_token":"tok"}`, map[string]fakeResponse{
		claudeUsageURL: {
			status: 200,
			body: `{
				"five_hour":{"utilization":80,"resets_at":"2026-09-24T05:00:00Z"},
				"seven_day":{"utilization":20,"resets_at":"2026-09-30T00:00:00Z"},
				"seven_day_opus":null,
				"extra_usage":{"is_enabled":true,"monthly_limit":20000,"used_credits":4200,"utilization":21}
			}`,
		},
		claudeProfileURL: {
			status: 200,
			body:   `{"account":{"has_claude_max":true},"organization":{"uuid":"00000000-0000-0000-0000-000000000001"}}`,
		},
		claudeGrantURL: {
			status: 200,
			body:   `{"cedar_ember":{"eligible":true,"at_limit":true,"grants":[{"id":"g1","resets_left":2}]}}`,
		},
	})
	response, err := claudeProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if response.Subscription == nil || response.Subscription.Plan != "Max" {
		t.Fatalf("plan = %#v", response.Subscription)
	}
	if bucket := findBucket(response.Groups[0], "five_hour"); bucket == nil || !near(bucket.RemainingFraction, 0.2) {
		t.Fatalf("five hour bucket = %#v", bucket)
	}
	if bucket := findBucket(response.Groups[0], "extra_usage"); bucket == nil || bucket.Description != "$42.00 / $200.00" {
		t.Fatalf("extra usage bucket = %#v", bucket)
	}
	if len(response.Summary) != 1 || response.Summary[0].Value != 2 {
		t.Fatalf("summary = %#v", response.Summary)
	}
}

func TestClaudeFetchPrefersFableLimit(t *testing.T) {
	for _, displayName := range []string{"Fable", "Fable 5.2"} {
		t.Run(displayName, func(t *testing.T) {
			ctx := contextFor(t, "claude", `{"access_token":"tok"}`, map[string]fakeResponse{
				claudeUsageURL: {
					status: 200,
					body: `{
						"five_hour":{"utilization":10,"resets_at":"2026-09-24T05:00:00Z"},
						"limits":[{"kind":"weekly_scoped","is_active":true,"percent":30,"resets_at":"2026-09-30T00:00:00Z",
							"scope":{"model":{"display_name":"` + displayName + `"}}}],
						"iguana_necktie":{"utilization":99,"resets_at":"2026-10-01T00:00:00Z"}
					}`,
				},
			})
			response, err := claudeProvider{}.Fetch(ctx)
			if err != nil {
				t.Fatalf("fetch: %v", err)
			}
			if bucket := findBucket(response.Groups[0], "seven_day_fable"); bucket == nil || !near(bucket.RemainingFraction, 0.7) {
				t.Fatalf("fable bucket = %#v", bucket)
			}
		})
	}
}

func TestClaudeFetchCloudSessionCredits(t *testing.T) {
	ctx := contextFor(t, "claude", `{"access_token":"tok"}`, map[string]fakeResponse{
		claudeUsageURL: {
			status: 200,
			body: `{
				"five_hour":{"utilization":10,"resets_at":"2026-09-24T05:00:00Z"},
				"iguana_necktie":{"limit_dollars":100,"used_dollars":5.043595,"remaining_dollars":94.956405,
					"utilization":5.043595,"resets_at":"2026-11-01T00:00:00Z"},
				"additional_credit_balance":{"limit_dollars":20,"used_dollars":0,"remaining_dollars":20,
					"utilization":0,"resets_at":null}
			}`,
		},
	})
	response, err := claudeProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	bucket := findBucket(response.Groups[0], "cloud_session_credits")
	if bucket == nil || !near(bucket.RemainingFraction, 0.94956405) || bucket.Description != "$5.04 / $100.00" {
		t.Fatalf("cloud session credits bucket = %#v", bucket)
	}
	if findBucket(response.Groups[0], "seven_day_fable") != nil {
		t.Fatalf("dollar-denominated iguana_necktie must not become a Fable window")
	}
	if balance := findBucket(response.Groups[0], "additional_credit_balance"); balance == nil || !near(balance.RemainingFraction, 1) {
		t.Fatalf("additional credit balance = %#v", balance)
	}
}

func TestClaudeReset(t *testing.T) {
	const organization = "00000000-0000-0000-0000-000000000001"
	claimURL := "https://api.anthropic.com/api/organizations/" + organization + "/reset_rate_limits"
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "claude", `{"access_token":"tok"}`, nil, map[string]fakeResponse{
		claudeGrantURL: {
			status: 200,
			body:   `{"cedar_ember":{"eligible":true,"at_limit":true,"grants":[{"id":"grant-1","resets_left":1,"usable_now":true}]}}`,
		},
		claudeProfileURL: {
			status: 200,
			body:   `{"organization":{"uuid":"00000000-0000-0000-0000-000000000001"}}`,
		},
		claimURL: {
			status: 200,
			body:   `{"result":"reset"}`,
		},
	}, captured)

	response, err := (claudeProvider{}).Reset(ctx)
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if !response.Success || response.Message != "reset" {
		t.Fatalf("reset response = %#v", response)
	}
	claim := captured[claimURL]
	if claim.method != http.MethodPost || claim.header.Get("Authorization") != "Bearer tok" {
		t.Fatalf("claim call = %#v", claim)
	}
}

func TestClaudeResetStatusFailures(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		message string
	}{
		{name: "rate limited", status: http.StatusTooManyRequests, message: "rate limited by Anthropic"},
		{name: "unauthorized", status: http.StatusUnauthorized, message: "Claude authentication failed"},
		{name: "forbidden", status: http.StatusForbidden, message: "Claude authentication failed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := contextFor(t, "claude", `{"access_token":"tok"}`, map[string]fakeResponse{
				claudeGrantURL: {status: test.status, body: `{}`},
			})
			response, err := (claudeProvider{}).Reset(ctx)
			if err != nil {
				t.Fatalf("reset: %v", err)
			}
			if response.Success || response.Message != test.message {
				t.Fatalf("reset response = %#v", response)
			}
		})
	}
}

func TestClaudeResetProfileAuthFailure(t *testing.T) {
	ctx := contextFor(t, "claude", `{"access_token":"tok"}`, map[string]fakeResponse{
		claudeGrantURL: {
			status: 200,
			body:   `{"cedar_ember":{"eligible":true,"at_limit":true,"grants":[{"id":"grant-1","resets_left":1,"usable_now":true}]}}`,
		},
		claudeProfileURL: {status: http.StatusUnauthorized, body: `{}`},
	})
	response, err := (claudeProvider{}).Reset(ctx)
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if response.Success || response.Message != "Claude authentication failed" {
		t.Fatalf("reset response = %#v", response)
	}
}

func TestClaudeResetRejectsMalformedIdentity(t *testing.T) {
	tests := []struct {
		name         string
		grantID      string
		organization string
		message      string
		calls        int
	}{
		{
			name:         "grant id",
			grantID:      "../grant",
			organization: "00000000-0000-0000-0000-000000000001",
			message:      "Claude reset grant id is invalid",
			calls:        1,
		},
		{
			name:         "organization id",
			grantID:      "grant-1",
			organization: "../organization",
			message:      "Claude organization id is unavailable",
			calls:        2,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			captured := map[string]capturedCall{}
			ctx := contextForCapture(t, "claude", `{"access_token":"tok"}`, nil, map[string]fakeResponse{
				claudeGrantURL: {
					status: 200,
					body:   fmt.Sprintf(`{"cedar_ember":{"eligible":true,"at_limit":true,"grants":[{"id":%q,"resets_left":1,"usable_now":true}]}}`, test.grantID),
				},
				claudeProfileURL: {
					status: 200,
					body:   fmt.Sprintf(`{"organization":{"uuid":%q}}`, test.organization),
				},
			}, captured)
			response, err := (claudeProvider{}).Reset(ctx)
			if err != nil {
				t.Fatalf("reset: %v", err)
			}
			if response.Success || response.Message != test.message {
				t.Fatalf("reset response = %#v", response)
			}
			if len(captured) != test.calls {
				t.Fatalf("claim should not be sent, captured calls = %#v", captured)
			}
		})
	}
}

func TestAntigravityFetch(t *testing.T) {
	ctx := contextFor(t, "antigravity", `{"access_token":"tok","installed":{"project_id":"proj"}}`, map[string]fakeResponse{
		antigravityQuotaURLs[0]: {
			status: 200,
			body: `{"groups":[{"displayName":"Gemini Models","description":"Models within this group: Gemini Flash",
				"buckets":[{"displayName":"Weekly Limit","window":"weekly","remainingFraction":0},
				           {"displayName":"Five Hour Limit","window":"5h","remainingFraction":1}]}]}`,
		},
	})
	response, err := antigravityProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(response.Groups) != 1 || len(response.Groups[0].Buckets) != 2 {
		t.Fatalf("groups = %#v", response.Groups)
	}
	if bucket := findBucket(response.Groups[0], "five_hour"); bucket == nil || bucket.RemainingFraction != 1 {
		t.Fatalf("five hour bucket = %#v", bucket)
	}
	if response.Groups[0].Buckets[0].Description == "" {
		t.Fatalf("description is empty")
	}
}

func TestAntigravityFetchMergesPartialSummaries(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "antigravity", `{"access_token":"tok","installed":{"project_id":"proj"}}`, nil, map[string]fakeResponse{
		antigravityQuotaURLs[0]: {
			status: 200,
			body:   `{"groups":[{"displayName":"Claude and GPT models","buckets":[{"bucketId":"claude-weekly","window":"weekly","remainingFraction":0.5}]}]}`,
		},
		antigravityQuotaURLs[1]: {
			status: 200,
			body: `{"groups":[{"displayName":"Claude and GPT models","buckets":[
				{"bucketId":"claude-weekly","window":"weekly","remainingFraction":0.1},
				{"bucketId":"claude-five-hour","window":"5h","remainingFraction":0.7}]}]}`,
		},
		antigravityQuotaURLs[2]: {
			status: 200,
			body:   `{"groups":[{"displayName":"Gemini Models","buckets":[{"bucketId":"gemini-weekly","window":"weekly","remainingFraction":0.9}]}]}`,
		},
	}, captured)

	response, err := antigravityProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(captured) != len(antigravityQuotaURLs) {
		t.Fatalf("probed %d hosts, want %d", len(captured), len(antigravityQuotaURLs))
	}
	if len(response.Groups) != 2 {
		t.Fatalf("groups = %#v", response.Groups)
	}
	claude := response.Groups[0]
	if claude.DisplayName != "Claude and GPT models" || len(claude.Buckets) != 2 {
		t.Fatalf("claude group = %#v", claude)
	}
	if bucket := findBucket(claude, "weekly"); bucket == nil || !near(bucket.RemainingFraction, 0.5) {
		t.Fatalf("weekly bucket = %#v", bucket)
	}
	if bucket := findBucket(claude, "five_hour"); bucket == nil || !near(bucket.RemainingFraction, 0.7) {
		t.Fatalf("five hour bucket = %#v", bucket)
	}
	if response.Groups[1].DisplayName != "Gemini Models" {
		t.Fatalf("gemini group = %#v", response.Groups[1])
	}
}

func TestAntigravityFetchStopsWhenGeminiIsPresent(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "antigravity", `{"access_token":"tok","installed":{"project_id":"proj"}}`, nil, map[string]fakeResponse{
		antigravityQuotaURLs[0]: {
			status: 200,
			body: `{"groups":[{"displayName":"Gemini Models","buckets":[{"bucketId":"gemini-weekly","window":"weekly","remainingFraction":0.9}]},
				{"displayName":"Claude and GPT models","buckets":[{"bucketId":"claude-weekly","window":"weekly","remainingFraction":0.5}]}]}`,
		},
	}, captured)

	response, err := antigravityProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(captured) != 1 {
		t.Fatalf("probed %d hosts, want 1", len(captured))
	}
	if got := captured[antigravityQuotaURLs[0]].header.Get("User-Agent"); got != antigravityUserAgent {
		t.Fatalf("antigravity user-agent = %q, want %q", got, antigravityUserAgent)
	}
	if len(response.Groups) != 2 {
		t.Fatalf("groups = %#v", response.Groups)
	}
}

func TestAntigravityFetchKeepsPartialSummaryOnErrors(t *testing.T) {
	ctx := contextFor(t, "antigravity", `{"access_token":"tok","installed":{"project_id":"proj"}}`, map[string]fakeResponse{
		antigravityQuotaURLs[0]: {
			status: 200,
			body:   `{"groups":[{"displayName":"Claude and GPT models","buckets":[{"bucketId":"claude-weekly","window":"weekly","remainingFraction":0.5}]}]}`,
		},
		antigravityQuotaURLs[1]: {status: 403, body: `{"error":"forbidden"}`},
		antigravityQuotaURLs[2]: {status: 403, body: `{"error":"forbidden"}`},
	})

	response, err := antigravityProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(response.Groups) != 1 || len(response.Groups[0].Buckets) != 1 {
		t.Fatalf("groups = %#v", response.Groups)
	}
}

func TestKimiFetch(t *testing.T) {
	ctx := contextFor(t, "kimi", `{"access_token":"tok"}`, map[string]fakeResponse{
		kimiUsageURL: {
			status: 200,
			body: `{"usage":{"used":30,"limit":100,"resetAt":"2026-09-30T00:00:00Z"},
				"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"remaining":15,"limit":20}}]}`,
		},
	})
	response, err := kimiProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(response.Groups) != 1 || len(response.Groups[0].Buckets) != 2 {
		t.Fatalf("groups = %#v", response.Groups)
	}
	if bucket := findBucket(response.Groups[0], "weekly"); bucket == nil || !near(bucket.RemainingFraction, 0.7) {
		t.Fatalf("weekly bucket = %#v", bucket)
	}
}

func TestKimiMonthlyLimit(t *testing.T) {
	ctx := contextFor(t, "kimi", `{"access_token":"tok"}`, map[string]fakeResponse{
		kimiUsageURL: {
			status: 200,
			body: `{"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"remaining":15,"limit":20}}],
				"usages":{"limit_month_total":{"used_ratio":0.25,"reset_time":"2026-10-31T00:00:00Z"}}}`,
		},
	})
	response, err := kimiProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(response.Groups) != 1 {
		t.Fatalf("groups = %#v", response.Groups)
	}
	bucket := findBucket(response.Groups[0], "monthly")
	if bucket == nil || !near(bucket.RemainingFraction, 0.75) || bucket.ResetTime != "2026-10-31T00:00:00Z" {
		t.Fatalf("monthly bucket = %#v", bucket)
	}
}

func TestKimiPlan(t *testing.T) {
	for _, provider := range []string{"kimi", "kimi-ai"} {
		for _, tc := range []struct {
			name   string
			status int
			body   string
			plan   string
		}{
			{"valid", 200, `{"user_id":"user","user_level_name":"  Allegretto  "}`, "Allegretto"},
			{"missing user", 200, `{"user_level_name":"Allegretto"}`, ""},
			{"empty user", 200, `{"user_id":" ","user_level_name":"Allegretto"}`, ""},
			{"invalid user", 200, `{"user_id":123,"user_level_name":"Allegretto"}`, ""},
			{"invalid plan", 200, `{"user_id":"user","user_level_name":123}`, ""},
			{"empty plan", 200, `{"user_id":"user","user_level_name":" "}`, ""},
			{"unavailable", 503, `{"error":"unavailable"}`, ""},
			{"invalid JSON", 200, `invalid`, ""},
		} {
			t.Run(provider+"/"+tc.name, func(t *testing.T) {
				usageURL := kimiUsageURL
				profileURL := "https://api.kimi.com/coding/v1/me"
				if provider == "kimi-ai" {
					usageURL = kimiAIUsageURL
					profileURL = "https://api.kimi.ai/coding/v1/me"
				}
				captured := map[string]capturedCall{}
				ctx := contextForCapture(t, provider, `{"access_token":"tok"}`, nil, map[string]fakeResponse{
					usageURL:   {status: 200, body: `{"usage":{"used":30,"limit":100}}`},
					profileURL: {status: tc.status, body: tc.body},
				}, captured)
				response, err := kimiProvider{}.Fetch(ctx)
				if err != nil {
					t.Fatalf("fetch: %v", err)
				}
				if len(response.Groups) != 1 || !near(response.Groups[0].Buckets[0].RemainingFraction, 0.7) {
					t.Fatalf("quota lost: %#v", response.Groups)
				}
				if tc.plan == "" {
					if response.Subscription != nil {
						t.Fatalf("unexpected subscription: %#v", response.Subscription)
					}
				} else if response.Subscription == nil || response.Subscription.Plan != tc.plan {
					t.Fatalf("subscription = %#v, want %s", response.Subscription, tc.plan)
				}
				if len(captured) != 2 || captured[profileURL].method != http.MethodGet ||
					captured[profileURL].header.Get("Authorization") != "Bearer tok" ||
					captured[profileURL].header.Get("Accept") != "application/json" {
					t.Fatalf("unexpected profile request: %#v", captured)
				}
			})
		}
	}
}

func TestClaudeSubscription(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile string
		plan    string
	}{
		{"max 5x", `{"account":{"has_claude_max":true},"organization":{"rate_limit_tier":"default_claude_max_5x"}}`, "Max 5x"},
		{"max 20x", `{"account":{"has_claude_max":true},"organization":{"rate_limit_tier":"  DEFAULT_CLAUDE_MAX_20X  "}}`, "Max 20x"},
		{"active team", `{"account":{"has_claude_max":true},"organization":{"organization_type":"claude_team","subscription_status":"active","rate_limit_tier":"default_claude_max_20x"}}`, "Team"},
		{"personal max", `{"account":{"has_claude_max":true},"organization":{"organization_type":"claude_team","subscription_status":"inactive","rate_limit_tier":"default_claude_ai"}}`, "Max"},
		{"pro", `{"account":{"has_claude_pro":true},"organization":{"rate_limit_tier":"default_claude_ai"}}`, "Pro"},
		{"free", `{"account":{"has_claude_max":false,"has_claude_pro":false},"organization":{"rate_limit_tier":"default_claude_ai"}}`, "Free"},
		{"unknown", `{"organization":{"rate_limit_tier":"default_claude_ai"}}`, ""},
		{"no profile", `null`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var profile map[string]any
			if err := json.Unmarshal([]byte(tc.profile), &profile); err != nil {
				t.Fatal(err)
			}
			subscription := claudeSubscription(profile)
			if tc.plan == "" {
				if subscription != nil {
					t.Fatalf("unexpected subscription: %#v", subscription)
				}
			} else if subscription == nil || subscription.Plan != tc.plan {
				t.Fatalf("subscription = %#v, want %s", subscription, tc.plan)
			}
		})
	}
}

func TestXaiFetch(t *testing.T) {
	ctx := contextFor(t, "xai", `{"access_token":"tok","sub":"user"}`, map[string]fakeResponse{
		xaiWeeklyURL: {
			status: 200,
			body:   `{"config":{"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","end":"2026-09-30T00:00:00Z"},"creditUsagePercent":60}}`,
		},
		xaiMonthlyURL: {
			status: 200,
			body:   `{"config":{"monthlyLimit":15000,"used":20000,"onDemandCap":10000,"billingPeriodEnd":"2026-10-01T00:00:00Z"}}`,
		},
	})
	response, err := xaiProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if response.Subscription == nil || response.Subscription.Plan != "SuperGrok" {
		t.Fatalf("plan = %#v", response.Subscription)
	}
	if bucket := findBucket(response.Groups[0], "weekly"); bucket == nil || !near(bucket.RemainingFraction, 0.4) {
		t.Fatalf("weekly bucket = %#v", bucket)
	}
	if bucket := findBucket(response.Groups[0], "on_demand"); bucket == nil || !near(bucket.RemainingFraction, 0.5) {
		t.Fatalf("on demand bucket = %#v", bucket)
	}
}

func TestDevinFetch(t *testing.T) {
	ctx := contextFor(t, "devin", `{"access_token":"tok"}`, map[string]fakeResponse{
		devinStatusURL: {
			status: 200,
			body: `{"userStatus":{"planStatus":{"planInfo":{"planName":"Pro"},
				"dailyQuotaRemainingPercent":85,"dailyQuotaResetAtUnix":1790500000,
				"weeklyQuotaRemainingPercent":40,"weeklyQuotaResetAtUnix":1791000000}}}`,
		},
	})
	response, err := devinProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if response.Subscription == nil || response.Subscription.Plan != "Pro" {
		t.Fatalf("plan = %#v", response.Subscription)
	}
	if bucket := findBucket(response.Groups[0], "daily"); bucket == nil || !near(bucket.RemainingFraction, 0.85) {
		t.Fatalf("daily bucket = %#v", bucket)
	}
}

func TestMetaFetch(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "meta", `{"dca_token":"tok"}`, nil, map[string]fakeResponse{
		metaQuotaURL: {
			status: 200,
			body: `{"subs_tier_name":"Pro","subs_usage":{"window":{"used_percent":35,"resets_at":1790500000,"window_duration_mins":180},
				"weekly":{"used_percent":70,"resets_at":1791000000}}}`,
		},
	}, captured)
	response, err := metaProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if call := captured[metaQuotaURL]; call.method != http.MethodPost ||
		call.header.Get("User-Agent") != "muse-code/1.0.2" ||
		call.header.Get("Authorization") != "Bearer tok" ||
		string(call.body) != "{}" {
		t.Fatalf("meta request = %#v", call)
	}
	if response.Subscription == nil || response.Subscription.Plan != "Pro" {
		t.Fatalf("plan = %#v", response.Subscription)
	}
	if bucket := findBucket(response.Groups[0], "session"); bucket == nil || !near(bucket.RemainingFraction, 0.65) {
		t.Fatalf("session bucket = %#v", bucket)
	}
	if bucket := findBucket(response.Groups[0], "session"); bucket.Description != "3 hour window" {
		t.Fatalf("session description = %q", bucket.Description)
	}
}

func TestCopilotFetch(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "copilot", `{"access_token":"infer-tok","refresh_token":"gho_valid_123"}`, nil, map[string]fakeResponse{
		copilotUserURL: {
			status: 200,
			body: `{
				"copilot_plan":"individual",
				"quota_reset_date":"2026-12-01",
				"quota_snapshots":{"premium_interactions":{"quota_remaining":1150.9,"entitlement":20000,"percent_remaining":5.7}}
			}`,
		},
	}, captured)

	response, err := copilotProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	call := captured[copilotUserURL]
	if call.method != http.MethodGet ||
		call.header.Get("Authorization") != "Bearer gho_valid_123" ||
		call.header.Get("User-Agent") != copilotUserAgent ||
		call.header.Get("Accept") != "application/json" {
		t.Fatalf("copilot request = %#v", call)
	}
	if response.Subscription == nil || response.Subscription.Plan != "individual" {
		t.Fatalf("subscription = %#v", response.Subscription)
	}
	if len(response.Groups) != 1 || len(response.Groups[0].Buckets) != 1 {
		t.Fatalf("groups = %#v", response.Groups)
	}
	bucket := response.Groups[0].Buckets[0]
	if bucket.Window != "premium_interactions" || !near(bucket.RemainingFraction, 0.057) ||
		bucket.Description != "1150.9 / 20000" || bucket.ResetTime != "2026-12-01T00:00:00Z" {
		t.Fatalf("bucket = %#v", bucket)
	}
}

func TestCopilotFetchEdgeCases(t *testing.T) {
	t.Run("percentage only and zero remaining", func(t *testing.T) {
		ctx := contextFor(t, "copilot", `{"refresh_token":"gho_ok"}`, map[string]fakeResponse{
			copilotUserURL: {
				status: 200,
				body:   `{"quota_snapshots":{"premium_interactions":{"percent_remaining":" 0 "}}}`,
			},
		})
		response, err := copilotProvider{}.Fetch(ctx)
		if err != nil {
			t.Fatalf("fetch: %v", err)
		}
		bucket := response.Groups[0].Buckets[0]
		if !near(bucket.RemainingFraction, 0) || bucket.Description != "" {
			t.Fatalf("bucket = %#v", bucket)
		}
	})

	t.Run("unlimited summary", func(t *testing.T) {
		ctx := contextFor(t, "copilot", `{"refresh_token":"gho_ok"}`, map[string]fakeResponse{
			copilotUserURL: {
				status: 200,
				body:   `{"copilot_plan":"enterprise","quota_snapshots":{"premium_interactions":{"unlimited":true}}}`,
			},
		})
		response, err := copilotProvider{}.Fetch(ctx)
		if err != nil {
			t.Fatalf("fetch: %v", err)
		}
		if len(response.Groups) != 0 || len(response.Summary) != 1 || response.Summary[0].Unit != "unlimited" {
			t.Fatalf("response = %#v", response)
		}
	})

	t.Run("requires refresh_token and never sends access_token", func(t *testing.T) {
		captured := map[string]capturedCall{}
		ctx := contextForCapture(t, "copilot", `{"access_token":"infer-only"}`, nil, map[string]fakeResponse{}, captured)
		if _, err := (copilotProvider{}).Fetch(ctx); err == nil {
			t.Fatal("expected error when refresh_token is missing")
		}
		if len(captured) != 0 {
			t.Fatalf("unexpected upstream calls: %#v", captured)
		}
	})

	t.Run("http error does not leak response body", func(t *testing.T) {
		ctx := contextFor(t, "copilot", `{"refresh_token":"gho_secret"}`, map[string]fakeResponse{
			copilotUserURL: {status: 401, body: `{"secret":"gho_secret"}`},
		})
		_, err := copilotProvider{}.Fetch(ctx)
		if err == nil || strings.Contains(err.Error(), "gho_secret") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestAntigravityFetchValidationRequired(t *testing.T) {
	const link = "https://accounts.google.com/signin/continue?test=1"
	denied := func(details string) fakeResponse {
		return fakeResponse{
			status: 403,
			body:   fmt.Sprintf(`{"error":{"message":"Verify this account.","details":%s}}`, details),
		}
	}

	t.Run("prefers actionable validation url across fallback failures", func(t *testing.T) {
		ctx := contextFor(t, "antigravity", `{"access_token":"tok","installed":{"project_id":"proj"}}`, map[string]fakeResponse{
			antigravityQuotaURLs[0]: denied(`[{"reason":"VALIDATION_REQUIRED"}]`),
			antigravityQuotaURLs[1]: denied(fmt.Sprintf(`[{"metadata":{"validation_url":%q}}]`, link)),
			antigravityQuotaURLs[2]: {status: 404, body: `{"error":"not found"}`},
		})
		_, err := antigravityProvider{}.Fetch(ctx)
		if err == nil || !strings.Contains(err.Error(), "Verify this account.") || !strings.Contains(err.Error(), link) {
			t.Fatalf("error = %v, want message and link", err)
		}
	})

	t.Run("validation wins over empty groups", func(t *testing.T) {
		ctx := contextFor(t, "antigravity", `{"access_token":"tok","installed":{"project_id":"proj"}}`, map[string]fakeResponse{
			antigravityQuotaURLs[0]: {status: 200, body: `{"groups":[]}`},
			antigravityQuotaURLs[1]: denied(fmt.Sprintf(`[{"metadata":{"validationUrl":%q}}]`, link)),
			antigravityQuotaURLs[2]: {status: 200, body: `{"groups":[{"buckets":[{}]}]}`},
		})
		_, err := antigravityProvider{}.Fetch(ctx)
		if err == nil || !strings.Contains(err.Error(), link) {
			t.Fatalf("error = %v, want validation error with link", err)
		}
	})

	t.Run("partial quota wins over validation challenge", func(t *testing.T) {
		ctx := contextFor(t, "antigravity", `{"access_token":"tok","installed":{"project_id":"proj"}}`, map[string]fakeResponse{
			antigravityQuotaURLs[0]: {
				status: 200,
				body:   `{"groups":[{"displayName":"Claude and GPT models","buckets":[{"bucketId":"claude-weekly","window":"weekly","remainingFraction":0.5}]}]}`,
			},
			antigravityQuotaURLs[1]: denied(fmt.Sprintf(`[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":%q}}]`, link)),
			antigravityQuotaURLs[2]: {status: 200, body: `{"groups":[]}`},
		})
		response, err := antigravityProvider{}.Fetch(ctx)
		if err != nil || len(response.Groups) != 1 {
			t.Fatalf("response = %#v, err = %v", response, err)
		}
	})

	t.Run("rejects untrusted validation urls", func(t *testing.T) {
		for _, unsafe := range []string{
			"javascript:alert(1)",
			"http://accounts.google.com/",
			"https://accounts.google.com.example.org/",
			"https://user@accounts.google.com/",
			"https://accounts.google.com:8080/",
		} {
			parsed := parseAntigravityValidationError(403, []byte(fmt.Sprintf(
				`{"error":{"message":"Verify this account.","details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":%q}}]}}`,
				unsafe,
			)))
			if parsed == nil || parsed.url != "" || parsed.message != "Verify this account." {
				t.Fatalf("unsafe %q -> %#v", unsafe, parsed)
			}
		}
	})

	t.Run("parses wrapped response.error and flat top-level details", func(t *testing.T) {
		wrapped := parseAntigravityValidationError(403, []byte(fmt.Sprintf(
			`{"response":{"error":{"message":"Wrapped verify.","details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":%q}}]}}}`,
			link,
		)))
		if wrapped == nil || wrapped.url != link || wrapped.message != "Wrapped verify." {
			t.Fatalf("wrapped = %#v", wrapped)
		}

		flat := parseAntigravityValidationError(403, []byte(fmt.Sprintf(
			`{"message":"Flat verify.","details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validationUrl":%q}}]}`,
			link,
		)))
		if flat == nil || flat.url != link || flat.message != "Flat verify." {
			t.Fatalf("flat = %#v", flat)
		}
	})
}

func TestCodexResetSelectsEarliestValidCreditID(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "codex", `{"access_token":"tok","account_id":"acc"}`, nil, map[string]fakeResponse{
		codexResetCreditsURL: {
			status: 200,
			body: `{
				"available_count": 4,
				"credits": [
					{"id":"expired-1","status":"available","reset_type":"codex_rate_limits","expires_at":"2020-01-01T00:00:00Z"},
					{"id":"other-type","status":"available","reset_type":"something_else","expires_at":"2099-01-02T00:00:00Z"},
					{"id":"later-id","status":"available","reset_type":"codex_rate_limits","expires_at":"2099-02-01T00:00:00Z"},
					{"id":"earliest-id","status":"available","reset_type":"codex_rate_limits","expires_at":"2099-01-10T00:00:00Z"}
				]
			}`,
		},
		codexResetConsumeURL: {status: 200, body: `{"code":"reset"}`},
	}, captured)

	resp, err := (codexProvider{}).Reset(ctx)
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if !resp.Success || resp.Message != "reset" {
		t.Fatalf("reset response = %#v", resp)
	}
	consume, ok := captured[codexResetConsumeURL]
	if !ok {
		t.Fatal("consume endpoint was not called")
	}
	if len(consume.header["OpenAI-Beta"]) != 1 || consume.header["OpenAI-Beta"][0] != "codex-1" || consume.header.Get("Originator") != "Codex Desktop" {
		t.Fatalf("unexpected consume headers: %#v", consume.header)
	}
	var payload map[string]string
	if err := json.Unmarshal(consume.body, &payload); err != nil {
		t.Fatalf("decode consume body: %v", err)
	}
	if payload["credit_id"] != "earliest-id" || payload["redeem_request_id"] == "" {
		t.Fatalf("unexpected consume payload: %#v", payload)
	}
}

func TestCodexResetSkipsConsumeWhenCreditsListHasNoSelectableEntries(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "codex", `{"access_token":"tok"}`, nil, map[string]fakeResponse{
		codexResetCreditsURL: {
			status: 200,
			body: `{
				"available_count": 1,
				"credits": [
					{"id":"expired-1","status":"available","reset_type":"codex_rate_limits","expires_at":"2020-01-01T00:00:00Z"}
				]
			}`,
		},
		codexResetConsumeURL: {status: 200, body: `{"code":"reset"}`},
	}, captured)

	resp, err := (codexProvider{}).Reset(ctx)
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if resp.Success {
		t.Fatalf("expected reset failure, got %#v", resp)
	}
	if _, called := captured[codexResetConsumeURL]; called {
		t.Fatal("consume should not be called when credits[] has no selectable entries")
	}
}

func TestGoogleUltraFetchAndZeroOmission(t *testing.T) {
	const defaultURL = "https://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota"
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "google-ultra", `{"access_token":"ultra-tok"}`, nil, map[string]fakeResponse{
		defaultURL: {
			status: 200,
			body:   `{"remainingPercentage":62.5,"resetTime":"2026-12-31T23:59:59.500Z"}`,
		},
	}, captured)
	ctx.GoogleUltraClientVersion = "ultra-cli/1.2.3"

	resp, err := (googleUltraProvider{}).Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if resp.Subscription == nil || resp.Subscription.Plan != "Google AI Ultra" {
		t.Fatalf("subscription = %#v", resp.Subscription)
	}
	if len(resp.Groups) != 1 || len(resp.Groups[0].Buckets) != 1 {
		t.Fatalf("groups = %#v", resp.Groups)
	}
	bucket := resp.Groups[0].Buckets[0]
	if bucket.Window != "monthly" || !near(bucket.RemainingFraction, 0.625) || bucket.ResetTime != "2026-12-31T23:59:59Z" {
		t.Fatalf("bucket = %#v", bucket)
	}
	call := captured[defaultURL]
	if call.header.Get("Authorization") != "Bearer ultra-tok" ||
		call.header.Get("User-Agent") != "ultra-cli/1.2.3" ||
		len(call.header["x-goog-api-client"]) != 1 || call.header["x-goog-api-client"][0] != "ultra-cli/1.2.3" {
		t.Fatalf("headers = %#v", call.header)
	}

	// Proto3 omits zero remainingPercentage when resetTime confirms exhaustion.
	zeroCtx := contextFor(t, "google-ultra", `{"access_token":"ultra-tok"}`, map[string]fakeResponse{
		defaultURL: {status: 200, body: `{"reset_time":"2027-01-01T00:00:00Z"}`},
	})
	zeroResp, err := (googleUltraProvider{}).Fetch(zeroCtx)
	if err != nil {
		t.Fatalf("zero fetch: %v", err)
	}
	if got := zeroResp.Groups[0].Buckets[0]; got.RemainingFraction != 0 || got.ResetTime != "2027-01-01T00:00:00Z" {
		t.Fatalf("zero bucket = %#v", got)
	}

	// Custom base_url ending in /v1beta normalizes to /v1alpha:getUsagePerUserQuota.
	const customURL = "https://proxy.example/gemini/v1alpha:getUsagePerUserQuota"
	customCtx := contextForCapture(t, "google_ultra", `{"access_token":"tok"}`, map[string]string{
		"base_url":          "https://proxy.example/gemini/v1beta/",
		"header:User-Agent": "attr-ver/2.0",
	}, map[string]fakeResponse{
		customURL: {status: 200, body: `{"remaining_percentage":100}`},
	}, captured)
	customResp, err := (googleUltraProvider{}).Fetch(customCtx)
	if err != nil {
		t.Fatalf("custom fetch: %v", err)
	}
	if got := customResp.Groups[0].Buckets[0]; !near(got.RemainingFraction, 1) {
		t.Fatalf("custom bucket = %#v", got)
	}
	if captured[customURL].header.Get("User-Agent") != "attr-ver/2.0" {
		t.Fatalf("custom UA = %q", captured[customURL].header.Get("User-Agent"))
	}

	// Empty object is rejected.
	emptyCtx := contextFor(t, "google-ultra", `{"access_token":"tok"}`, map[string]fakeResponse{
		defaultURL: {status: 200, body: `{}`},
	})
	if _, err := (googleUltraProvider{}).Fetch(emptyCtx); err == nil {
		t.Fatal("expected error for empty google-ultra response")
	}

	resetResp, err := (googleUltraProvider{}).Reset(ctx)
	if err != nil || resetResp.Success {
		t.Fatalf("reset = %#v, err = %v", resetResp, err)
	}
}
