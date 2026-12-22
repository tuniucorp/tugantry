package dingtalkbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const WorkerProtocolVersion = 1

var ErrRemoteProcessing = errors.New("DingTalk message processing failed in Backend")

type WorkerRequest struct {
	Version int     `json:"version"`
	Message Message `json:"message"`
}

type WorkerEvent struct {
	Version int    `json:"version"`
	Type    string `json:"type"`
	Content string `json:"content,omitempty"`
	Status  int    `json:"status,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
}

type HTTPProcessor struct {
	endpoint string
	token    string
	client   *http.Client
}

func NewHTTPProcessor(endpoint, token string) *HTTPProcessor {
	return &HTTPProcessor{
		endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/") + "/internal/v1/dingtalk/messages",
		token:    token,
		// Processing observes the complete Turn; only cancellation or a
		// transport failure should terminate this stream, not its total age.
		client: &http.Client{},
	}
}

func (p *HTTPProcessor) ProcessDingTalkMessage(ctx context.Context, message Message) (string, error) {
	return p.ProcessDingTalkMessageStream(ctx, message, nil)
}

func (p *HTTPProcessor) ProcessDingTalkMessageStream(ctx context.Context, message Message, emit func(Progress) error) (string, error) {
	images, err := message.LoadImages(ctx)
	if err != nil {
		return "读取钉钉图片失败，请重新发送。", err
	}
	message.Images, message.loadImages = images, nil
	body, err := json.Marshal(WorkerRequest{Version: WorkerProtocolVersion, Message: message})
	if err != nil {
		return "暂时无法处理这条消息，请稍后重试。", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return "暂时无法处理这条消息，请稍后重试。", err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/x-ndjson")
	resp, err := p.client.Do(req)
	if err != nil {
		return "暂时无法连接 TuGantry，请稍后重试。", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "暂时无法连接 TuGantry，请稍后重试。", fmt.Errorf("DingTalk Backend returned HTTP %d", resp.StatusCode)
	}
	decoder := json.NewDecoder(resp.Body)
	for {
		var event WorkerEvent
		if err = decoder.Decode(&event); errors.Is(err, io.EOF) {
			return "暂时无法处理这条消息，请稍后重试。", io.ErrUnexpectedEOF
		}
		if err != nil || event.Version != WorkerProtocolVersion {
			return "暂时无法处理这条消息，请稍后重试。", errors.New("invalid DingTalk Backend stream")
		}
		switch event.Type {
		case "progress":
			if emit != nil {
				if err = emit(Progress{Content: event.Content, Status: event.Status}); err != nil {
					return "暂时无法更新钉钉回复，请稍后重试。", err
				}
			}
		case "result":
			if event.Failed {
				return event.Content, ErrRemoteProcessing
			}
			return event.Content, nil
		default:
			return "暂时无法处理这条消息，请稍后重试。", errors.New("invalid DingTalk Backend event")
		}
	}
}
