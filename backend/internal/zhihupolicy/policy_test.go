package zhihupolicy

import (
	"errors"
	"testing"
)

func TestValidateArgv(t *testing.T) {
	if op, err := ValidateArgv([]string{"call", "search-zhihu", `{"query":"上海酒店","count":5}`}); err != nil || op != "search-zhihu" {
		t.Fatalf("got %q, %v", op, err)
	}
	if _, err := ValidateArgv([]string{"call", "unknown", `{}`}); !errors.Is(err, ErrOperationNotEnabled) {
		t.Fatalf("got %v", err)
	}
	if _, err := ValidateArgv([]string{"call", "hot", `{"endpoint":"https://evil"}`}); err == nil {
		t.Fatal("expected unknown field rejection")
	}
}
