package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"tugantry/backend/internal/asr"
)

const maxVoiceChunk = 256 << 10

type voiceControl struct {
	Type       string `json:"type"`
	SampleRate int    `json:"sampleRate"`
}

type voiceEvent struct {
	Type               string `json:"type"`
	Text               string `json:"text,omitempty"`
	FullText           string `json:"fullText,omitempty"`
	Message            string `json:"message,omitempty"`
	MaxDurationSeconds int    `json:"maxDurationSeconds,omitempty"`
}

func (s *Server) speechToText(w http.ResponseWriter, r *http.Request) {
	if s.speech == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "asr_unavailable"})
		return
	}
	upgrader := websocket.Upgrader{
		HandshakeTimeout: 10 * time.Second,
		Error: func(w http.ResponseWriter, request *http.Request, status int, err error) {
			// Never log raw headers, websocket keys, cookies or error text from
			// the client. Keep the precise failure as a static diagnostic code.
			reason := voiceHandshakeFailure(err)
			client := "browser"
			if strings.Contains(request.UserAgent(), "NiuPai-iOS/") {
				client = "ios_app"
			}
			slog.WarnContext(request.Context(), "ASR websocket handshake rejected",
				"reason", reason, "status", status, "client_kind", client,
				"http_major", request.ProtoMajor, "http_minor", request.ProtoMinor)
			w.Header().Set("Sec-WebSocket-Version", "13")
			writeJSON(w, status, map[string]string{"error": "asr_handshake_rejected", "reason": reason})
		},
		CheckOrigin: func(request *http.Request) bool {
			origin := request.Header.Get("Origin")
			for _, allowed := range s.cfg.AllowedOrigins {
				if origin == allowed {
					return true
				}
			}
			return false
		},
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(maxVoiceChunk)

	var session asr.Session
	var sampleRate int
	var receivedBytes int64
	maxDuration := s.cfg.ASRMaxDuration
	if maxDuration <= 0 {
		maxDuration = 5 * time.Minute
	}
	defer func() {
		if session != nil {
			_ = session.Close()
		}
	}()

	for {
		messageType, payload, readErr := conn.ReadMessage()
		if readErr != nil {
			if !websocket.IsCloseError(readErr, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				slog.DebugContext(r.Context(), "voice input connection closed", "error", readErr)
			}
			return
		}
		switch messageType {
		case websocket.TextMessage:
			var control voiceControl
			if len(payload) > 1024 || json.Unmarshal(payload, &control) != nil {
				writeVoiceError(conn, "语音输入请求无效")
				return
			}
			switch control.Type {
			case "start":
				if session != nil || control.SampleRate < 8000 || control.SampleRate > 96000 {
					writeVoiceError(conn, "语音输入参数无效")
					return
				}
				ctx, cancel := context.WithTimeout(r.Context(), s.cfg.ASRTimeout)
				session, err = s.speech.Start(ctx, control.SampleRate)
				cancel()
				if err != nil {
					slog.ErrorContext(r.Context(), "start speech recognition", "error", err)
					writeVoiceError(conn, "语音识别服务暂不可用")
					return
				}
				sampleRate = control.SampleRate
				if conn.WriteJSON(voiceEvent{Type: "listening", MaxDurationSeconds: int(maxDuration / time.Second)}) != nil {
					return
				}
			case "stop":
				if session == nil {
					writeVoiceError(conn, "语音输入尚未开始")
					return
				}
				result, finishErr := session.Finish()
				session = nil
				if finishErr != nil {
					slog.ErrorContext(r.Context(), "finish speech recognition", "error", finishErr)
					writeVoiceError(conn, "语音识别失败，请重试")
					return
				}
				text := strings.TrimSpace(result.FullText)
				if text == "" {
					_ = conn.WriteJSON(voiceEvent{Type: "final"})
					return
				}
				_ = conn.WriteJSON(voiceEvent{Type: "final", Text: text, FullText: text})
				return
			default:
				writeVoiceError(conn, "不支持的语音输入操作")
				return
			}
		case websocket.BinaryMessage:
			if session == nil || sampleRate == 0 {
				writeVoiceError(conn, "语音输入尚未开始")
				return
			}
			receivedBytes += int64(len(payload))
			duration := time.Duration(receivedBytes) * time.Second / time.Duration(sampleRate*4)
			if duration > maxDuration {
				writeVoiceError(conn, "已达到单次语音输入时长上限")
				return
			}
			result, writeErr := session.WritePCM(payload)
			if writeErr != nil {
				slog.ErrorContext(r.Context(), "stream speech audio", "error", writeErr)
				writeVoiceError(conn, "语音识别连接中断，请重试")
				return
			}
			if result.FullText != "" {
				if conn.WriteJSON(voiceEvent{Type: "partial", Text: result.Text, FullText: result.FullText}) != nil {
					return
				}
			}
		default:
			writeVoiceError(conn, "不支持的语音数据格式")
			return
		}
	}
}

func voiceHandshakeFailure(err error) string {
	if err == nil {
		return "unknown"
	}
	message := err.Error()
	for _, item := range []struct{ fragment, code string }{
		{"'Connection' header", "connection_upgrade_missing"},
		{"'Upgrade' header", "websocket_upgrade_missing"},
		{"request method is not GET", "method_invalid"},
		{"'Sec-Websocket-Version' header", "version_invalid"},
		{"'Sec-WebSocket-Key' header", "key_invalid"},
		{"origin not allowed", "origin_rejected"},
		{"does not implement http.Hijacker", "hijacker_unavailable"},
	} {
		if strings.Contains(message, item.fragment) {
			return item.code
		}
	}
	return "upgrade_failed"
}

func writeVoiceError(conn *websocket.Conn, message string) {
	_ = conn.WriteJSON(voiceEvent{Type: "error", Message: message})
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
}
