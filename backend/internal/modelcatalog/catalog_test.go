package modelcatalog

import "testing"

func TestReviewedSelections(t *testing.T) {
	for _, tc := range []struct {
		enabled   []string
		def, goal string
		valid     bool
	}{
		{IDs(), Default(), Default(), true},
		{IDs(), "deepseek-flash", Default(), true},
		{nil, Default(), Default(), false},
		{IDs(), Default(), "deepseek-v4-flash-vision-exp", false},
		{IDs(), "unreviewed", Default(), false},
		{append(IDs(), "deepseek-v4-pro"), Default(), Default(), false},
	} {
		if err := ValidateConfiguredSelection(tc.enabled, tc.def, tc.goal); (err == nil) != tc.valid {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	m, _ := Lookup(Default())
	if m.ContextWindow != 256000 || m.MaxTokens != 128000 || m.AutoCompactTokenLimit != 220000 {
		t.Fatalf("unexpected default model limits: %+v", m)
	}
	if m.MaxTokens > m.ContextWindow || m.ContextWindow-m.AutoCompactTokenLimit < 16384 {
		t.Fatalf("invalid compaction headroom: %+v", m)
	}
	m.Efforts[0] = "changed"
	again, _ := Lookup(Default())
	if again.Efforts[0] == "changed" {
		t.Fatal("mutable catalog")
	}
}
