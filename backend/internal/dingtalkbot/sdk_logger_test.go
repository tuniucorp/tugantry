package dingtalkbot

import "testing"

func TestDingTalkSDKEventDoesNotRenderArguments(t *testing.T) {
	tests := map[string]string{
		"connect success, sessionId=[%s]":                                      "connected",
		"StreamClient reconnect success":                                       "reconnected",
		"StreamClient reconnect error, attempt=[%d] error=[%s]":                "reconnect_failed",
		"connection process read message error: messageType=[%d] message=[%s]": "read_failed",
		"ping time out, connection is closing":                                 "ping_timeout",
	}
	for format, want := range tests {
		if got := dingTalkSDKEvent(format); got != want {
			t.Fatalf("dingTalkSDKEvent(%q) = %q, want %q", format, got, want)
		}
	}
	if got := dingTalkSDKEvent("raw frame %s"); got != "" {
		t.Fatalf("unknown SDK log format must not be rendered, got %q", got)
	}
}
