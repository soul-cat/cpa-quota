package provider

import (
	"testing"
)

func zhipuQuotaBody() string {
	return `{
		"code": 200,
		"msg": "success",
		"data": {
			"level": "Pro",
			"limits": [
				{"type": "TOKENS_LIMIT", "unit": 3, "percentage": 100, "nextResetTime": 1798094220000},
				{"type": "TOKENS_LIMIT", "unit": 6, "percentage": 42, "nextResetTime": 1798431060000},
				{"type": "TIME_LIMIT", "unit": 5, "percentage": 1, "nextResetTime": 1799493000000}
			]
		}
	}`
}

func TestZhipuFetch(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "zhipu", `{"type":"zhipu","api_key":"zhipu-key"}`, nil, map[string]fakeResponse{
		zhipuQuotaURL: {status: 200, body: zhipuQuotaBody()},
	}, captured)

	response, err := zhipuProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if response.Subscription == nil || response.Subscription.Plan != "Pro" {
		t.Fatalf("plan = %#v", response.Subscription)
	}
	if len(response.Groups) != 1 || response.Groups[0].DisplayName != "GLM" {
		t.Fatalf("groups = %#v", response.Groups)
	}
	group := response.Groups[0]
	if bucket := findBucket(group, "five_hour"); bucket == nil || !near(bucket.RemainingFraction, 0) || bucket.ResetTime == "" {
		t.Fatalf("five_hour bucket = %#v", bucket)
	}
	if bucket := findBucket(group, "weekly"); bucket == nil || !near(bucket.RemainingFraction, 0.58) || bucket.ResetTime == "" {
		t.Fatalf("weekly bucket = %#v", bucket)
	}
	if bucket := findBucket(group, "mcp"); bucket == nil || !near(bucket.RemainingFraction, 0.99) || bucket.Description != "MCP monthly calls" {
		t.Fatalf("mcp bucket = %#v", bucket)
	}
	call, ok := captured[zhipuQuotaURL]
	if !ok {
		t.Fatalf("expected quota request to %s", zhipuQuotaURL)
	}
	if got := call.header.Get("Authorization"); got != "zhipu-key" {
		t.Fatalf("Authorization = %q, want raw API key", got)
	}
}

func TestZhipuFetchFallsBackToBigmodelHost(t *testing.T) {
	ctx := contextFor(t, "glm", `{"type":"glm","api_key":"zhipu-key"}`, map[string]fakeResponse{
		zhipuQuotaURL:         {status: 502, body: `{"error":"bad gateway"}`},
		zhipuQuotaFallbackURL: {status: 200, body: zhipuQuotaBody()},
	})
	response, err := zhipuProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if bucket := findBucket(response.Groups[0], "weekly"); bucket == nil || !near(bucket.RemainingFraction, 0.58) {
		t.Fatalf("weekly bucket = %#v", bucket)
	}
}

func TestZhipuFetchUsesAttributeKey(t *testing.T) {
	ctx := contextForCapture(t, "zhipu", `{}`, map[string]string{"api_key": "attr-key"}, map[string]fakeResponse{
		zhipuQuotaURL: {status: 200, body: zhipuQuotaBody()},
	}, map[string]capturedCall{})
	if _, err := (zhipuProvider{}).Fetch(ctx); err != nil {
		t.Fatalf("fetch with attribute key: %v", err)
	}
}

func TestZhipuFetchRequiresKey(t *testing.T) {
	ctx := contextFor(t, "zhipu", `{"type":"zhipu"}`, map[string]fakeResponse{})
	if _, err := (zhipuProvider{}).Fetch(ctx); err == nil {
		t.Fatal("expected missing API key error")
	}
}

func TestZhipuFetchRejectsAPIError(t *testing.T) {
	ctx := contextFor(t, "zhipu", `{"type":"zhipu","api_key":"bad"}`, map[string]fakeResponse{
		zhipuQuotaURL:         {status: 401, body: `{"code":"1001","msg":"invalid api key"}`},
		zhipuQuotaFallbackURL: {status: 401, body: `{"code":"1001","msg":"invalid api key"}`},
	})
	if _, err := (zhipuProvider{}).Fetch(ctx); err == nil {
		t.Fatal("expected upstream error")
	}
}

func TestZhipuIsRegistered(t *testing.T) {
	if _, ok := Get("zhipu"); !ok {
		t.Fatal("zhipu provider is not registered")
	}
	if _, ok := Get("glm"); !ok {
		t.Fatal("glm alias is not registered")
	}
}
