package provider

import "testing"

func TestOllamaCloudFetchCurrentPlan(t *testing.T) {
	captured := map[string]capturedCall{}
	ctx := contextForCapture(t, "ollama-cloud", `{"type":"ollama-cloud","api_key":"ollama-key"}`, nil, map[string]fakeResponse{
		ollamaBalanceURL: {status: 200, body: `{"included":{"balance_usd":52.5,"allowance_usd":60,"period":{"from":"2026-01-01T00:00:00Z","until":"2026-02-01T00:00:00Z"}},"purchased":{"balance_usd":2.5}}`},
	}, captured)
	response, err := ollamaCloudProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(response.Groups) != 1 || response.Groups[0].DisplayName != "Ollama Cloud" {
		t.Fatalf("groups = %#v", response.Groups)
	}
	bucket := findBucket(response.Groups[0], "monthly")
	if bucket == nil || !near(bucket.RemainingFraction, 0.875) || bucket.ResetTime == "" {
		t.Fatalf("monthly bucket = %#v", bucket)
	}
	if len(response.Summary) != 2 {
		t.Fatalf("summary = %#v", response.Summary)
	}
	if response.Summary[0].Key != "ollama_included_balance" || !near(response.Summary[0].Value, 52.5) || response.Summary[0].Format != "currency" {
		t.Fatalf("included metric = %#v", response.Summary[0])
	}
	if response.Summary[1].Key != "ollama_purchased_balance" || !near(response.Summary[1].Value, 2.5) {
		t.Fatalf("purchased metric = %#v", response.Summary[1])
	}
	call := captured[ollamaBalanceURL]
	if got := call.header.Get("Authorization"); got != "Bearer ollama-key" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := call.header.Get("User-Agent"); got != ollamaUserAgent {
		t.Fatalf("User-Agent = %q", got)
	}
}

func TestOllamaCloudFetchLegacyWindows(t *testing.T) {
	ctx := contextFor(t, "ollama", `{"type":"ollama","api_key":"ollama-key"}`, map[string]fakeResponse{
		ollamaBalanceURL: {status: 200, body: `{"included":{"session":{"remaining_percent":87.5,"resets_at":"2026-01-10T15:00:00Z"},"weekly":{"remaining_percent":60,"resets_at":"2026-01-12T00:00:00Z"}},"purchased":{"balance_usd":2.5}}`},
	})
	response, err := ollamaCloudProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if bucket := findBucket(response.Groups[0], "five_hour"); bucket == nil || !near(bucket.RemainingFraction, 0.875) {
		t.Fatalf("five_hour bucket = %#v", bucket)
	}
	if bucket := findBucket(response.Groups[0], "weekly"); bucket == nil || !near(bucket.RemainingFraction, 0.6) {
		t.Fatalf("weekly bucket = %#v", bucket)
	}
}

func TestOllamaCloudFetchPayAsYouGo(t *testing.T) {
	ctx := contextFor(t, "ollama-cloud", `{"type":"ollama-cloud","api_key":"ollama-key"}`, map[string]fakeResponse{
		ollamaBalanceURL: {status: 200, body: `{"included":{"balance_usd":0,"allowance_usd":0,"period":{"from":"2026-01-01T00:00:00Z","until":"2026-01-31T00:00:00Z"}},"purchased":{"balance_usd":10}}`},
	})
	response, err := ollamaCloudProvider{}.Fetch(ctx)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(response.Groups) != 0 {
		t.Fatalf("pay-as-you-go should not show quota bucket, got %#v", response.Groups)
	}
	if len(response.Summary) != 2 {
		t.Fatalf("summary = %#v", response.Summary)
	}
}

func TestOllamaCloudFetchUsesAttributeKey(t *testing.T) {
	ctx := contextFor(t, "ollama-cloud", `{}`, map[string]fakeResponse{
		ollamaBalanceURL: {status: 200, body: `{"included":{"balance_usd":30,"allowance_usd":60,"period":{"until":"2026-02-01T00:00:00Z"}},"purchased":{"balance_usd":0}}`},
	})
	ctx.Attributes = map[string]string{"api_key": "attr-key"}
	if _, err := (ollamaCloudProvider{}).Fetch(ctx); err != nil {
		t.Fatalf("fetch with attribute key: %v", err)
	}
}

func TestOllamaCloudFetchRequiresKey(t *testing.T) {
	ctx := contextFor(t, "ollama-cloud", `{"type":"ollama-cloud"}`, map[string]fakeResponse{})
	if _, err := (ollamaCloudProvider{}).Fetch(ctx); err == nil {
		t.Fatal("expected missing API key error")
	}
}

func TestOllamaCloudFetchRejectsUpstreamError(t *testing.T) {
	ctx := contextFor(t, "ollama-cloud", `{"type":"ollama-cloud","api_key":"bad"}`, map[string]fakeResponse{
		ollamaBalanceURL: {status: 401, body: `{"error":"unauthorized"}`},
	})
	if _, err := (ollamaCloudProvider{}).Fetch(ctx); err == nil {
		t.Fatal("expected upstream error")
	}
}

func TestOllamaCloudIsRegistered(t *testing.T) {
	for _, name := range []string{"ollama-cloud", "ollama"} {
		if _, ok := Get(name); !ok {
			t.Fatalf("%s provider is not registered", name)
		}
	}
}
