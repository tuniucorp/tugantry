package qichachapolicy

import "testing"

func TestReferencePrices(t *testing.T) {
	for _, tt := range []struct {
		service, tool string
		amount        int64
	}{{"company", "get_company_registration_info", 300}, {"tender", "search_company_tenders", 300}, {"company", "get_shareholder_info", 2000}} {
		amount, known := ReferencePrice(tt.service, tt.tool)
		if !known || amount != tt.amount {
			t.Fatalf("%s: %d %v", tt.tool, amount, known)
		}
	}
	for _, tt := range [][2]string{{"company", "new_tool"}, {"evil", "get_company_registration_info"}, {"history", "get_history_shareholder_info"}} {
		if _, known := ReferencePrice(tt[0], tt[1]); known {
			t.Fatalf("unapproved tool priced: %v", tt)
		}
	}
}
