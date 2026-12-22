package dingtalkbot

import (
	"log/slog"
	"strings"

	streamlogger "github.com/open-dingtalk/dingtalk-stream-sdk-go/logger"
)

// EnableSafeSDKLogging exposes connection lifecycle failures without rendering
// SDK arguments. Some SDK log arguments contain session IDs or raw wire frames,
// so only the static format string is classified and emitted.
func EnableSafeSDKLogging() {
	streamlogger.SetLogger(safeSDKLogger{})
}

type safeSDKLogger struct{}

func (safeSDKLogger) Debugf(string, ...interface{}) {}

func (safeSDKLogger) Infof(format string, _ ...interface{}) {
	if event := dingTalkSDKEvent(format); event != "" {
		slog.Info("DingTalk Stream lifecycle", "event", event)
	}
}

func (safeSDKLogger) Warningf(format string, _ ...interface{}) {
	slog.Warn("DingTalk Stream warning", "event", dingTalkSDKEventOrUnknown(format))
}

func (safeSDKLogger) Errorf(format string, _ ...interface{}) {
	slog.Error("DingTalk Stream failure", "event", dingTalkSDKEventOrUnknown(format))
}

func (safeSDKLogger) Fatalf(format string, _ ...interface{}) {
	slog.Error("DingTalk Stream fatal failure", "event", dingTalkSDKEventOrUnknown(format))
}

func dingTalkSDKEventOrUnknown(format string) string {
	if event := dingTalkSDKEvent(format); event != "" {
		return event
	}
	return "sdk_failure"
}

func dingTalkSDKEvent(format string) string {
	switch {
	case strings.Contains(format, "connect success") && !strings.Contains(format, "reconnect"):
		return "connected"
	case strings.Contains(format, "reconnect success"):
		return "reconnected"
	case strings.Contains(format, "reconnect error"):
		return "reconnect_failed"
	case strings.Contains(format, "read message error"):
		return "read_failed"
	case strings.Contains(format, "write ping message error"):
		return "ping_write_failed"
	case strings.Contains(format, "ping time out"):
		return "ping_timeout"
	case strings.Contains(format, "connection process is closed"):
		return "connection_closed"
	case strings.Contains(format, "connect nil"):
		return "connection_missing"
	case strings.Contains(format, "processDataFrame panic"), strings.Contains(format, "connection process panic"):
		return "connection_panic"
	case strings.Contains(format, "decode data frame error"):
		return "frame_decode_failed"
	case strings.Contains(format, "send response error"), strings.Contains(format, "SendDataFrameResponse error"):
		return "callback_ack_failed"
	case strings.Contains(format, "No event handler found"):
		return "handler_missing"
	case strings.Contains(format, "handler process error"):
		return "handler_failed"
	case strings.Contains(format, "StreamClient close"):
		return "client_close_failed"
	default:
		return ""
	}
}
