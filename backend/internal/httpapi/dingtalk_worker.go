package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"tugantry/backend/internal/dingtalkbot"
)

const (
	maxDingTalkWorkerBody  = 40 << 20
	maxDingTalkImageBytes  = 7 << 20
	maxDingTalkMessageText = 64 << 10
)

func (s *Server) processDingTalkWorkerMessage(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if len(token) == 0 || len(token) != len(s.cfg.DingTalkWorkerToken) || subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.DingTalkWorkerToken)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var input dingtalkbot.WorkerRequest
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxDingTalkWorkerBody+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input.Version != dingtalkbot.WorkerProtocolVersion {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_dingtalk_message"})
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) || !validDingTalkWorkerMessage(input.Message) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_dingtalk_message"})
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	encoder := json.NewEncoder(w)
	emit := func(progress dingtalkbot.Progress) error {
		err := encoder.Encode(dingtalkbot.WorkerEvent{
			Version: dingtalkbot.WorkerProtocolVersion,
			Type:    "progress",
			Content: progress.Content,
			Status:  progress.Status,
		})
		if flusher != nil {
			flusher.Flush()
		}
		return err
	}
	reply, err := s.ProcessDingTalkMessageStream(r.Context(), input.Message, emit)
	_ = encoder.Encode(dingtalkbot.WorkerEvent{
		Version: dingtalkbot.WorkerProtocolVersion,
		Type:    "result",
		Content: reply,
		Failed:  err != nil,
	})
	if flusher != nil {
		flusher.Flush()
	}
}

func validDingTalkWorkerMessage(message dingtalkbot.Message) bool {
	if message.ID == "" || len(message.ID) > 512 || message.SenderStaffID == "" || len(message.SenderStaffID) > 512 ||
		(message.ConversationType != "" && message.ConversationType != "1" && message.ConversationType != "2") ||
		(message.ConversationType == "1" && message.SenderCorpID == "") || len(message.SenderCorpID) > 512 ||
		!dingTalkConversationIDPattern.MatchString(message.OpenConversationID) || strings.TrimSpace(message.Text) == "" ||
		len(message.Text) > maxDingTalkMessageText || strings.ContainsRune(message.Text, '\x00') ||
		len(message.ConversationTitle) > 200 || len(message.Images) > 4 || hasControlCharacter(message.ID) ||
		hasControlCharacter(message.SenderStaffID) || hasControlCharacter(message.SenderCorpID) || hasControlCharacter(message.ConversationTitle) {
		return false
	}
	for _, image := range message.Images {
		if image.Name == "" || len(image.Name) > 200 || hasControlCharacter(image.Name) || len(image.Data) == 0 || len(image.Data) > maxDingTalkImageBytes {
			return false
		}
	}
	return true
}
