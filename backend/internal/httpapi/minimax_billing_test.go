package httpapi

import (
	"encoding/json"
	"testing"
)

func TestMiniMaxBillingUsesPublishedGenerationUnits(t *testing.T) {
	image := withMiniMaxImageBilling(json.RawMessage(`{"imageCount":2}`))
	video := withMiniMaxVideoBilling(json.RawMessage(`{"status":"succeeded","resolution":"2K","taskType":"generation","usage":{"inputSeconds":3,"outputSeconds":5,"inputImageCount":7,"totalTokens":999999}}`))
	for name, item := range map[string]struct {
		raw  json.RawMessage
		want int64
	}{
		"image": {image, 50},
		"video": {video, 6800},
	} {
		var value struct {
			Billing miniMaxBillingEstimate `json:"billingEstimate"`
		}
		if err := json.Unmarshal(item.raw, &value); err != nil {
			t.Fatal(err)
		}
		if value.Billing.Version != miniMaxPricingVersion || value.Billing.Currency != "CNY" || value.Billing.AmountMilli != item.want {
			t.Fatalf("%s billing=%+v", name, value.Billing)
		}
	}
}

func TestMiniMaxBillingDoesNotUseTokensForNormalVideo(t *testing.T) {
	first := withMiniMaxVideoBilling(json.RawMessage(`{"status":"succeeded","resolution":"768P","taskType":"generation","usage":{"inputSeconds":0,"outputSeconds":5,"inputImageCount":0,"totalTokens":1}}`))
	second := withMiniMaxVideoBilling(json.RawMessage(`{"status":"succeeded","resolution":"768P","taskType":"generation","usage":{"inputSeconds":0,"outputSeconds":5,"inputImageCount":0,"totalTokens":999999999}}`))
	readAmount := func(raw json.RawMessage) int64 {
		var value struct {
			Billing miniMaxBillingEstimate `json:"billingEstimate"`
		}
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		return value.Billing.AmountMilli
	}
	if readAmount(first) != readAmount(second) {
		t.Fatalf("normal H3 estimate changed with token count: %s != %s", first, second)
	}
}
