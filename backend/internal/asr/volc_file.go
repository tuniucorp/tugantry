package asr

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	volcFileEndpoint     = "https://openspeech.bytedance.com/api/v3/auc/bigmodel/recognize/flash"
	volcFileResourceID   = "volc.bigasr.auc_turbo"
	maxVolcAudioBytes    = 100 << 20
	maxVolcResponseBytes = 8 << 20
)

type VolcFile struct {
	apiKey   string
	client   *http.Client
	endpoint string
	newID    func() (string, error)
}

func NewVolcFile(apiKey string, timeout time.Duration) *VolcFile {
	return &VolcFile{
		apiKey:   strings.TrimSpace(apiKey),
		client:   &http.Client{Timeout: timeout, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
		endpoint: volcFileEndpoint,
		newID:    newRequestID,
	}
}

func (v *VolcFile) Recognize(ctx context.Context, audio io.Reader, size int64, format string) (FileResult, error) {
	var result FileResult
	format = strings.ToLower(strings.TrimSpace(format))
	if audio == nil || size <= 0 || size > maxVolcAudioBytes || format != "mp3" || v.apiKey == "" {
		return result, errors.New("invalid Volcengine ASR audio or configuration")
	}
	requestID, err := v.newID()
	if err != nil {
		return result, errors.New("create Volcengine ASR request")
	}

	const prefix = `{"user":{"uid":"tugantry-video-index"},"audio":{"data":"`
	const suffix = `"},"request":{"model_name":"bigmodel","enable_itn":true,"enable_punc":true,"enable_ddc":true,"show_utterances":true}}`
	body, writer := io.Pipe()
	go func() {
		var writeErr error
		if _, writeErr = io.WriteString(writer, prefix); writeErr == nil {
			encoder := base64.NewEncoder(base64.StdEncoding, writer)
			_, writeErr = io.CopyN(encoder, audio, size)
			closeErr := encoder.Close()
			if writeErr == nil {
				writeErr = closeErr
			}
		}
		if writeErr == nil {
			_, writeErr = io.WriteString(writer, suffix)
		}
		_ = writer.CloseWithError(writeErr)
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.endpoint, body)
	if err != nil {
		_ = body.Close()
		return result, err
	}
	req.ContentLength = int64(len(prefix)+len(suffix)) + int64(base64.StdEncoding.EncodedLen(int(size)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", v.apiKey)
	req.Header.Set("X-Api-Resource-Id", volcFileResourceID)
	req.Header.Set("X-Api-Request-Id", requestID)
	req.Header.Set("X-Api-Sequence", "-1")
	response, err := v.client.Do(req)
	if err != nil {
		return result, fmt.Errorf("call Volcengine file ASR: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("volcengine file ASR returned HTTP %d", response.StatusCode)
	}
	statusCode := strings.TrimSpace(response.Header.Get("X-Api-Status-Code"))
	if statusCode == "20000003" { // Silence is a valid empty transcription.
		return result, nil
	}
	if statusCode != "20000000" {
		if statusCode == "" {
			return result, errors.New("invalid Volcengine file ASR response")
		}
		return result, fmt.Errorf("volcengine file ASR failed with status %s", safeProviderMessage(statusCode))
	}

	data, err := io.ReadAll(io.LimitReader(response.Body, maxVolcResponseBytes+1))
	if err != nil || len(data) > maxVolcResponseBytes {
		return result, errors.New("invalid Volcengine file ASR response")
	}
	var output struct {
		AudioInfo struct {
			Duration int64 `json:"duration"`
		} `json:"audio_info"`
		Result struct {
			Text       string `json:"text"`
			Utterances []struct {
				StartTime int64  `json:"start_time"`
				EndTime   int64  `json:"end_time"`
				Text      string `json:"text"`
				SpeakerID int    `json:"speaker_id"`
			} `json:"utterances"`
			Additions struct {
				Duration string `json:"duration"`
			} `json:"additions"`
		} `json:"result"`
	}
	if json.Unmarshal(data, &output) != nil || output.AudioInfo.Duration < 0 {
		return result, errors.New("invalid Volcengine file ASR response")
	}
	result.DurationMS = output.AudioInfo.Duration
	if result.DurationMS == 0 && output.Result.Additions.Duration != "" {
		if parsed, parseErr := strconv.ParseInt(output.Result.Additions.Duration, 10, 64); parseErr == nil && parsed >= 0 {
			result.DurationMS = parsed
		}
	}
	result.Text = strings.TrimSpace(output.Result.Text)
	for _, utterance := range output.Result.Utterances {
		text := strings.TrimSpace(utterance.Text)
		if text == "" || utterance.StartTime < 0 || utterance.EndTime <= utterance.StartTime || (result.DurationMS > 0 && utterance.EndTime > result.DurationMS+1000) {
			continue
		}
		result.Segments = append(result.Segments, FileSegment{StartMS: utterance.StartTime, EndMS: utterance.EndTime, Text: text, SpeakerID: utterance.SpeakerID})
	}
	return result, nil
}

func newRequestID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32], nil
}
