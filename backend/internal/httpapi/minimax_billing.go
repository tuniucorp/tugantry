package httpapi

import (
	"encoding/json"

	"tugantry/backend/internal/minimaxpricing"
)

const miniMaxPricingVersion = minimaxpricing.Version

type miniMaxBillingEstimate struct {
	Version     string `json:"version"`
	Currency    string `json:"currency"`
	AmountMilli int64  `json:"amountMilli"`
	Basis       string `json:"basis"`
}

// withMiniMaxImageBilling records a versioned estimate from the provider's
// successful-image count. The integer amount uses 1/1000 CNY so image-01's
// ¥0.025 public rate remains exact.
func withMiniMaxImageBilling(raw json.RawMessage) json.RawMessage {
	var result map[string]any
	if json.Unmarshal(raw, &result) != nil {
		return raw
	}
	count, ok := jsonInteger(result["imageCount"])
	if !ok || count < 0 || count > 4 {
		return raw
	}
	amount, ok := minimaxpricing.ImageMilliCNY(int64(count))
	if !ok {
		return raw
	}
	result["billingEstimate"] = miniMaxBillingEstimate{
		Version: miniMaxPricingVersion, Currency: "CNY", AmountMilli: amount, Basis: "successful_images",
	}
	clean, err := json.Marshal(result)
	if err != nil {
		return raw
	}
	return clean
}

// withMiniMaxVideoBilling records the public H3 generation estimate. Normal
// H3 generation is billed by input/output video seconds and resolution, not by
// usage.total_tokens; audio is free and only images beyond five are billed.
func withMiniMaxVideoBilling(raw json.RawMessage) json.RawMessage {
	var result struct {
		Status     string `json:"status"`
		Resolution string `json:"resolution"`
		TaskType   string `json:"taskType"`
		Usage      struct {
			InputSeconds    int64 `json:"inputSeconds"`
			OutputSeconds   int64 `json:"outputSeconds"`
			InputImageCount int64 `json:"inputImageCount"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Status != "succeeded" || result.TaskType != "generation" {
		return raw
	}
	amount, ok := minimaxpricing.H3GenerationMilliCNY(result.Resolution, result.Usage.InputSeconds, result.Usage.OutputSeconds, result.Usage.InputImageCount)
	if !ok {
		return raw
	}
	estimate := miniMaxBillingEstimate{
		Version:     miniMaxPricingVersion,
		Currency:    "CNY",
		AmountMilli: amount,
		Basis:       "h3_generation_seconds_and_excess_images",
	}
	var output map[string]any
	if json.Unmarshal(raw, &output) != nil {
		return raw
	}
	output["billingEstimate"] = estimate
	clean, err := json.Marshal(output)
	if err != nil {
		return raw
	}
	return clean
}

func jsonInteger(value any) (int, bool) {
	number, ok := value.(float64)
	if !ok || number < 0 || number > 4 || number != float64(int(number)) {
		return 0, false
	}
	return int(number), true
}
