package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"cpa-quota/internal/model"
)

const (
	opencodeUsageURL  = "https://opencode.ai/inference/go/v1/usage"
	opencodeUserAgent = "cpa-quota/0.9.0"
)

type opencodeGoProvider struct{}

func init() {
	register([]string{"opencode-go"}, opencodeGoProvider{})
}

type opencodeUsageResponse struct {
	Usage map[string]opencodeUsageWindow `json:"usage"`
}

type opencodeUsageWindow struct {
	Status   string   `json:"status"`
	Percent  *float64 `json:"percent"`
	ResetsAt string   `json:"resetsAt"`
}

func (opencodeGoProvider) Fetch(ctx *Context) (model.QuotaFetchResponse, error) {
	key := firstNonEmpty(
		lookupString(ctx.Auth, "api_key", "apiKey", "access_token", "accessToken"),
		lookupString(ctx.Metadata, "api_key", "apiKey", "access_token", "accessToken"),
		strings.TrimSpace(ctx.Attributes["api_key"]),
	)
	if key == "" {
		return model.QuotaFetchResponse{}, fmt.Errorf("OpenCode Go credential is missing an API key")
	}
	response, err := ctx.HTTP.Do(http.MethodGet, opencodeUsageURL, map[string]string{
		"Authorization": "Bearer " + key,
		"Accept":        "application/json",
		"User-Agent":    opencodeUserAgent,
	}, nil)
	if err != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("OpenCode Go request quota: %w", err)
	}
	payload, errDecode := decodeBody(response)
	if errDecode != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("OpenCode Go quota: %w", errDecode)
	}
	return parseOpenCodeQuota(payload)
}

func (opencodeGoProvider) Reset(*Context) (model.QuotaResetResponse, error) {
	return model.QuotaResetResponse{Success: false, Message: "OpenCode Go does not support quota reset"}, nil
}

func parseOpenCodeQuota(payload map[string]any) (model.QuotaFetchResponse, error) {
	raw, errMarshal := json.Marshal(payload)
	if errMarshal != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("OpenCode Go quota payload: %w", errMarshal)
	}
	var parsed opencodeUsageResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("decode OpenCode Go quota response: %w", err)
	}
	if len(parsed.Usage) == 0 {
		return model.QuotaFetchResponse{}, fmt.Errorf("OpenCode Go quota response has no readings")
	}
	order := []struct {
		upstream string
		window   string
	}{
		{upstream: "rolling", window: "five_hour"},
		{upstream: "weekly", window: "weekly"},
		{upstream: "monthly", window: "monthly"},
	}
	group := model.QuotaGroup{DisplayName: "OpenCode Go"}
	for _, item := range order {
		reading, exists := parsed.Usage[item.upstream]
		if !exists {
			continue
		}
		if reading.Status == "rate-limited" {
			group.Buckets = append(group.Buckets, model.QuotaBucket{
				Window:            item.window,
				RemainingFraction: 0,
				ResetTime:         isoFromAny(reading.ResetsAt),
			})
			continue
		}
		if reading.Percent == nil {
			return model.QuotaFetchResponse{}, fmt.Errorf("OpenCode Go %s quota percentage invalid", item.upstream)
		}
		percent := *reading.Percent
		if percent < 0 || percent > 100 {
			return model.QuotaFetchResponse{}, fmt.Errorf("OpenCode Go %s quota percentage invalid", item.upstream)
		}
		group.Buckets = append(group.Buckets, model.QuotaBucket{
			Window:            item.window,
			RemainingFraction: remainingFromUsedPercent(percent),
			ResetTime:         isoFromAny(reading.ResetsAt),
		})
	}
	if len(group.Buckets) == 0 {
		return model.QuotaFetchResponse{}, fmt.Errorf("OpenCode Go quota response has no usage windows")
	}
	return model.QuotaFetchResponse{Groups: []model.QuotaGroup{group}}, nil
}
