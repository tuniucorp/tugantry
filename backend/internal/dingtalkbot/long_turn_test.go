package dingtalkbot

import (
	"testing"
)

func TestTurnLifetimeHasNoDeadlineAndCloseCancels(t *testing.T) {
	b := &Bot{}
	ctx := b.turnContext()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("Turn must not have a total deadline")
	}
	b.Close()
	if ctx.Err() == nil {
		t.Fatal("shutdown did not cancel Turn")
	}
	if b.turnContext().Err() == nil {
		t.Fatal("closed bot restarted its lifetime")
	}
	p := NewHTTPProcessor("http://backend.invalid", "test-token")
	if p.client.Timeout != 0 {
		t.Fatal("worker stream has total timeout")
	}
}
