package minimaxpricing

import "testing"

func TestPublishedPricing(t *testing.T) {
	if amount, ok := ImageMilliCNY(2); !ok || amount != 50 {
		t.Fatalf("image amount=%d ok=%v", amount, ok)
	}
	if amount, ok := H3GenerationMilliCNY("2K", 3, 5, 7); !ok || amount != 6800 {
		t.Fatalf("video amount=%d ok=%v", amount, ok)
	}
	if _, ok := H3GenerationMilliCNY("1080P", 0, 5, 0); ok {
		t.Fatal("unsupported resolution was priced")
	}
}
