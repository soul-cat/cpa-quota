package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"cpa-quota/internal/model"
)

const (
	ollamaBalanceURL = "https://ollama.com/api/balance"
	ollamaUserAgent  = "cpa-quota/0.9.1"
)

type ollamaCloudProvider struct{}

func init() {
	register([]string{"ollama-cloud", "ollama"}, ollamaCloudProvider{})
}

type ollamaBalanceResponse struct {
	Included *struct {
		BalanceUSD   *float64      `json:"balance_usd"`
		AllowanceUSD *float64      `json:"allowance_usd"`
		Period       *ollamaPeriod `json:"period"`
		Session      *ollamaWindow `json:"session"`
		Weekly       *ollamaWindow `json:"weekly"`
	} `json:"included"`
	Purchased *struct {
		BalanceUSD *float64 `json:"balance_usd"`
	} `json:"purchased"`
}

type ollamaPeriod struct {
	From  string `json:"from"`
	Until string `json:"until"`
}

type ollamaWindow struct {
	RemainingPercent *float64 `json:"remaining_percent"`
	ResetsAt         string   `json:"resets_at"`
}

func (ollamaCloudProvider) Fetch(ctx *Context) (model.QuotaFetchResponse, error) {
	key := firstNonEmpty(
		lookupString(ctx.Auth, "api_key", "apiKey", "access_token", "accessToken"),
		lookupString(ctx.Metadata, "api_key", "apiKey", "access_token", "accessToken"),
		strings.TrimSpace(ctx.Attributes["api_key"]),
	)
	if key == "" {
		return model.QuotaFetchResponse{}, fmt.Errorf("Ollama Cloud credential is missing an API key")
	}
	response, err := ctx.HTTP.Do(http.MethodGet, ollamaBalanceURL, map[string]string{
		"Authorization": "Bearer " + key,
		"Accept":        "application/json",
		"User-Agent":    ollamaUserAgent,
	}, nil)
	if err != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("Ollama Cloud request quota: %w", err)
	}
	payload, errDecode := decodeBody(response)
	if errDecode != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("Ollama Cloud quota: %w", errDecode)
	}
	return parseOllamaQuota(payload)
}

func (ollamaCloudProvider) Reset(*Context) (model.QuotaResetResponse, error) {
	return model.QuotaResetResponse{Success: false, Message: "Ollama Cloud does not support quota reset"}, nil
}

func parseOllamaQuota(payload map[string]any) (model.QuotaFetchResponse, error) {
	raw, errMarshal := json.Marshal(payload)
	if errMarshal != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("Ollama Cloud quota payload: %w", errMarshal)
	}
	var parsed ollamaBalanceResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("decode Ollama Cloud quota response: %w", err)
	}
	if parsed.Included == nil && parsed.Purchased == nil {
		return model.QuotaFetchResponse{}, fmt.Errorf("Ollama Cloud quota response has no balance data")
	}

	group := model.QuotaGroup{DisplayName: "Ollama Cloud"}
	response := model.QuotaFetchResponse{}
	if included := parsed.Included; included != nil {
		if included.Session != nil && included.Session.RemainingPercent != nil {
			group.Buckets = append(group.Buckets, model.QuotaBucket{
				Window:            "five_hour",
				RemainingFraction: clampFraction(*included.Session.RemainingPercent / 100),
				ResetTime:         isoFromAny(included.Session.ResetsAt),
			})
		}
		if included.Weekly != nil && included.Weekly.RemainingPercent != nil {
			group.Buckets = append(group.Buckets, model.QuotaBucket{
				Window:            "weekly",
				RemainingFraction: clampFraction(*included.Weekly.RemainingPercent / 100),
				ResetTime:         isoFromAny(included.Weekly.ResetsAt),
			})
		}
		if included.BalanceUSD != nil && included.AllowanceUSD != nil && *included.AllowanceUSD > 0 {
			resetTime := ""
			if included.Period != nil {
				resetTime = isoFromAny(included.Period.Until)
			}
			group.Buckets = append(group.Buckets, model.QuotaBucket{
				Window:            "monthly",
				RemainingFraction: clampFraction(*included.BalanceUSD / *included.AllowanceUSD),
				ResetTime:         resetTime,
			})
		}
		if included.BalanceUSD != nil {
			response.Summary = append(response.Summary, model.QuotaMetric{
				Key:      "ollama_included_balance",
				Label:    "Included balance",
				Value:    *included.BalanceUSD,
				Format:   "currency",
				Currency: "USD",
			})
		}
	}
	if purchased := parsed.Purchased; purchased != nil && purchased.BalanceUSD != nil {
		response.Summary = append(response.Summary, model.QuotaMetric{
			Key:      "ollama_purchased_balance",
			Label:    "Purchased balance",
			Value:    *purchased.BalanceUSD,
			Format:   "currency",
			Currency: "USD",
		})
	}
	if len(group.Buckets) > 0 {
		response.Groups = []model.QuotaGroup{group}
	}
	if len(response.Summary) == 0 && len(response.Groups) == 0 {
		return model.QuotaFetchResponse{}, fmt.Errorf("Ollama Cloud quota response has no readable balances")
	}
	return response, nil
}
