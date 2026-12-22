package qichachapolicy

import (
	_ "embed"
	"encoding/json"
)

//go:embed pricing.json
var pricingJSON []byte

const PricingVersion = "qcc-mcp-2026-09-12"

var prices = func() map[string]int64 {
	var data struct {
		Version       string           `json:"version"`
		CreditsPerCNY int              `json:"creditsPerCNY"`
		Credits       map[string]int64 `json:"credits"`
	}
	if json.Unmarshal(pricingJSON, &data) != nil || data.Version != PricingVersion || data.CreditsPerCNY != 10 {
		panic("invalid Qichacha pricing snapshot")
	}
	for _, price := range data.Credits {
		if price <= 0 || price > 100000 {
			panic("invalid Qichacha credit price")
		}
	}
	return data.Credits
}()

// ReferencePrice returns milli-CNY, not a provider charge. Unknown tools are
// unpriced; the pricing snapshot never expands the execution allowlist.
func ReferencePrice(service, tool string) (int64, bool) {
	credits, known := prices[tool]
	return credits * 100, known && allowedTools[service][tool]
}
