package qichachapolicy

import (
	"errors"
	"testing"
)

func TestValidateArgv(t *testing.T) {
	service, tool, err := ValidateArgv([]string{"company", "get_company_registration_info", "企查查科技股份有限公司", "--json"})
	if err != nil || service != "company" || tool != "get_company_registration_info" {
		t.Fatalf("valid command rejected: %s %s %v", service, tool, err)
	}
	for _, argv := range [][]string{
		{"history", "get_historical_shareholders", "某公司", "--json"},
		{"company", "new_tool", "某公司", "--json"},
		{"document", "parse_document", "--file_url", "https://example.com/a", "--json"},
	} {
		if _, _, err := ValidateArgv(argv); !errors.Is(err, ErrToolNotEnabled) {
			t.Fatalf("unreviewed tool was not rejected: %v: %v", argv, err)
		}
	}
	if _, _, err := ValidateArgv([]string{"company", "get_company_registration_info", "某公司"}); err == nil {
		t.Fatal("non-JSON command was accepted")
	}
	if _, _, err := ValidateArgv([]string{"company", "get_company_registration_info", "某公司", "--authorization=stolen", "--json"}); err == nil {
		t.Fatal("credential override was accepted")
	}
}
