package provider

import (
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"cpa-quota/internal/model"
)

const defaultGoogleUltraBaseURL = "https://generativelanguage.googleapis.com"

type googleUltraProvider struct{}

func init() {
	register([]string{"google-ultra", "google_ultra", "google-ai-ultra"}, googleUltraProvider{})
}

func resolveGoogleUltraUsageURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultGoogleUltraBaseURL
	}
	lower := strings.ToLower(base)
	switch {
	case strings.HasSuffix(lower, "/v1beta"):
		base = base[:len(base)-len("/v1beta")]
	case strings.HasSuffix(lower, "/v1alpha"):
		return base + ":getUsagePerUserQuota"
	}
	return base + "/v1alpha:getUsagePerUserQuota"
}

func (googleUltraProvider) Fetch(ctx *Context) (model.QuotaFetchResponse, error) {
	token := firstNonEmpty(
		lookupString(ctx.Metadata, "access_token", "accessToken"),
		lookupString(ctx.Auth, "access_token", "accessToken"),
		lookupString(ctx.Metadata, "token"),
	)
	if token == "" {
		return model.QuotaFetchResponse{}, fmt.Errorf("google-ultra credential is missing an access token")
	}

	clientVersion := firstNonEmpty(
		ctx.Attributes["header:User-Agent"],
		ctx.Attributes["header:x-goog-api-client"],
		ctx.Attributes["client_version"],
		lookupString(ctx.Metadata, "client_version", "client-version"),
		ctx.GoogleUltraClientVersion,
	)

	headers := map[string]string{
		"Authorization": "Bearer " + token,
		"Accept":        "application/json",
	}
	if clientVersion != "" {
		headers["User-Agent"] = clientVersion
		headers["x-goog-api-client"] = clientVersion
	}

	endpoint := resolveGoogleUltraUsageURL(firstNonEmpty(ctx.Attributes["base_url"], lookupString(ctx.Metadata, "base_url")))
	resp, err := ctx.HTTP.Do(http.MethodGet, endpoint, headers, nil)
	if err != nil {
		return model.QuotaFetchResponse{}, err
	}
	payload, errDecode := decodeBody(resp)
	if errDecode != nil {
		if clientVersion == "" {
			return model.QuotaFetchResponse{}, fmt.Errorf("google-ultra quota: %w (configure google_ultra_client_version in cpa-quota plugin settings if upstream requires client attribution headers)", errDecode)
		}
		return model.QuotaFetchResponse{}, fmt.Errorf("google-ultra quota: %w", errDecode)
	}
	return parseGoogleUltraQuota(payload)
}

func (googleUltraProvider) Reset(*Context) (model.QuotaResetResponse, error) {
	return model.QuotaResetResponse{Success: false, Message: "Google AI Ultra does not support quota reset"}, nil
}

func parseGoogleUltraQuota(payload map[string]any) (model.QuotaFetchResponse, error) {
	rawPercent, hasPercent := payload["remainingPercentage"]
	if !hasPercent {
		rawPercent, hasPercent = payload["remaining_percentage"]
	}
	var remainingPercent float64
	hasValidPercent := false
	if hasPercent && rawPercent != nil {
		val, ok := mapNumber(rawPercent)
		if !ok || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 || val > 100 {
			return model.QuotaFetchResponse{}, fmt.Errorf("google-ultra quota returned invalid remainingPercentage")
		}
		remainingPercent = val
		hasValidPercent = true
	}

	rawReset, hasReset := payload["resetTime"]
	if !hasReset {
		rawReset, hasReset = payload["reset_time"]
	}
	resetTime := ""
	if hasReset && rawReset != nil {
		text, ok := rawReset.(string)
		if !ok {
			return model.QuotaFetchResponse{}, fmt.Errorf("google-ultra quota returned invalid resetTime")
		}
		trimmed := strings.TrimSpace(text)
		if trimmed != "" {
			parsed, errParse := time.Parse(time.RFC3339Nano, trimmed)
			if errParse != nil {
				return model.QuotaFetchResponse{}, fmt.Errorf("google-ultra quota returned malformed resetTime")
			}
			resetTime = parsed.UTC().Format(time.RFC3339)
		}
	}

	// Proto3 JSON can omit zero remainingPercentage when resetTime confirms exhaustion.
	if !hasValidPercent && resetTime == "" {
		return model.QuotaFetchResponse{}, fmt.Errorf("google-ultra quota response is empty")
	}

	return model.QuotaFetchResponse{
		Subscription: &model.QuotaSubscription{Plan: "Google AI Ultra"},
		Groups: []model.QuotaGroup{{
			DisplayName: "Google AI Ultra",
			Buckets: []model.QuotaBucket{{
				Window:            "monthly",
				RemainingFraction: clampFraction(remainingPercent / 100),
				ResetTime:         resetTime,
			}},
		}},
	}, nil
}
