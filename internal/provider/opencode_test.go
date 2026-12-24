package provider

import "testing"

func TestOpenCodeGoFetch(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "opencode-go", `{"type":"opencode-go","api_key":"oc-key"}`, nil, map[string]fakeResponse{
		opencodeUsageURL: {status: 200, body: `{"usage":{"rolling":{"status":"ok","percent":8,"resetsAt":"2026-12-24T12:05:17.000Z"},"weekly":{"status":"ok","percent":34,"resetsAt":"2026-12-28T00:00:00.000Z"},"monthly":{"status":"ok","percent":45,"resetsAt":"2027-01-16T02:30:45.000Z"}}}`},
	}, captured)
	response, err := opencodeGoProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(response.Groups) != 1 || response.Groups[0].DisplayName != "OpenCode Go" {
		t.Fatalf("groups = %#v", response.Groups)
	}
	group := response.Groups[0]
	if bucket := findBucket(group, "five_hour"); bucket == nil || !near(bucket.RemainingFraction, 0.92) || bucket.ResetTime == "" {
		t.Fatalf("five_hour bucket = %#v", bucket)
	}
	if bucket := findBucket(group, "weekly"); bucket == nil || !near(bucket.RemainingFraction, 0.66) {
		t.Fatalf("weekly bucket = %#v", bucket)
	}
	if bucket := findBucket(group, "monthly"); bucket == nil || !near(bucket.RemainingFraction, 0.55) {
		t.Fatalf("monthly bucket = %#v", bucket)
	}
	call := captured[opencodeUsageURL]
	if got := call.header.Get("Authorization"); got != "Bearer oc-key" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := call.header.Get("User-Agent"); got != opencodeUserAgent {
		t.Fatalf("User-Agent = %q", got)
	}
}

func TestOpenCodeGoRateLimited(t *testing.T) {
	ctx := contextFor(t, "opencode-go", `{"type":"opencode-go","api_key":"oc-key"}`, map[string]fakeResponse{
		opencodeUsageURL: {status: 200, body: `{"usage":{"rolling":{"status":"rate-limited","resetsAt":"2026-12-24T12:05:17.000Z"},"weekly":{"status":"ok","percent":100}}}`},
	})
	response, err := (opencodeGoProvider{}).Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if bucket := findBucket(response.Groups[0], "five_hour"); bucket == nil || bucket.RemainingFraction != 0 {
		t.Fatalf("five_hour bucket = %#v", bucket)
	}
	if bucket := findBucket(response.Groups[0], "weekly"); bucket == nil || bucket.RemainingFraction != 0 {
		t.Fatalf("weekly bucket = %#v", bucket)
	}
}

func TestOpenCodeGoRequiresKey(t *testing.T) {
	ctx := contextFor(t, "opencode-go", `{"type":"opencode-go"}`, map[string]fakeResponse{})
	if _, err := (opencodeGoProvider{}).Fetch(ctx); err == nil {
		t.Fatal("expected missing key error")
	}
}
