package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"cpa-quota/internal/model"
)

const (
	zhipuQuotaURL         = "https://bigmodel.cn/api/monitor/usage/quota/limit"
	zhipuQuotaFallbackURL = "https://open.bigmodel.cn/api/monitor/usage/quota/limit"
)

type zhipuProvider struct{}

func init() {
	register([]string{"zhipu", "glm"}, zhipuProvider{})
}

type zhipuQuotaResponse struct {
	Data struct {
		Level  string             `json:"level"`
		Limits []zhipuQuotaLimits `json:"limits"`
	} `json:"data"`
	Code    json.RawMessage `json:"code"`
	Msg     string          `json:"msg"`
	Message string          `json:"message"`
}

type zhipuQuotaLimits struct {
	Type          string  `json:"type"`
	Unit          int     `json:"unit"`
	Percentage    float64 `json:"percentage"`
	NextResetTime float64 `json:"nextResetTime"`
}

func (zhipuProvider) Fetch(ctx *Context) (model.QuotaFetchResponse, error) {
	key := firstNonEmpty(
		lookupString(ctx.Auth, "api_key", "apiKey", "access_token", "accessToken"),
		lookupString(ctx.Metadata, "api_key", "apiKey", "access_token", "accessToken"),
		strings.TrimSpace(ctx.Attributes["api_key"]),
	)
	if key == "" {
		return model.QuotaFetchResponse{}, fmt.Errorf("GLM credential is missing an API key")
	}

	var lastErr error
	for _, endpoint := range []string{zhipuQuotaURL, zhipuQuotaFallbackURL} {
		response, err := ctx.HTTP.Do(http.MethodGet, endpoint, map[string]string{
			"Authorization": key,
			"Accept":        "application/json",
		}, nil)
		if err != nil {
			lastErr = fmt.Errorf("GLM request quota: %w", err)
			continue
		}
		payload, errDecode := decodeBody(response)
		if errDecode != nil {
			lastErr = fmt.Errorf("GLM quota: %w", errDecode)
			continue
		}
		result, errParse := parseZhipuQuota(payload)
		if errParse != nil {
			lastErr = errParse
			continue
		}
		return result, nil
	}
	return model.QuotaFetchResponse{}, lastErr
}

func (zhipuProvider) Reset(*Context) (model.QuotaResetResponse, error) {
	return model.QuotaResetResponse{Success: false, Message: "GLM Coding Plan does not support quota reset"}, nil
}

func parseZhipuQuota(payload map[string]any) (model.QuotaFetchResponse, error) {
	raw, errMarshal := json.Marshal(payload)
	if errMarshal != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("GLM quota payload: %w", errMarshal)
	}
	var parsed zhipuQuotaResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("decode GLM quota response: %w", err)
	}
	if len(parsed.Code) > 0 && string(parsed.Code) != "null" && string(parsed.Code) != "200" && string(parsed.Code) != `"200"` && string(parsed.Code) != "0" && string(parsed.Code) != `"0"` {
		message := firstNonEmpty(parsed.Msg, parsed.Message)
		if message == "" {
			message = "unknown error"
		}
		return model.QuotaFetchResponse{}, fmt.Errorf("GLM API error %s: %s", strings.Trim(string(parsed.Code), `"`), message)
	}
	if parsed.Data.Limits == nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("GLM quota response missing data.limits")
	}

	group := model.QuotaGroup{DisplayName: "GLM"}
	for _, limit := range parsed.Data.Limits {
		window := zhipuWindow(limit.Type, limit.Unit)
		if window == "" {
			continue
		}
		description := ""
		if window == "mcp" {
			description = "MCP monthly calls"
		}
		bucket := model.QuotaBucket{
			Window:            window,
			RemainingFraction: clampFraction(1 - limit.Percentage/100),
			ResetTime:         isoFromUnixMillis(limit.NextResetTime),
			Description:       description,
		}
		group.Buckets = append(group.Buckets, bucket)
	}

	response := model.QuotaFetchResponse{}
	if level := strings.TrimSpace(parsed.Data.Level); level != "" {
		response.Subscription = &model.QuotaSubscription{Plan: level}
	}
	if len(group.Buckets) > 0 {
		response.Groups = []model.QuotaGroup{group}
	}
	return response, nil
}

func zhipuWindow(limitType string, unit int) string {
	switch strings.ToUpper(strings.TrimSpace(limitType)) {
	case "TOKENS_LIMIT":
		switch unit {
		case 3:
			return "five_hour"
		case 6:
			return "weekly"
		}
	case "TIME_LIMIT":
		return "mcp"
	}
	return ""
}
