package minimax

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type ImagePayload struct {
	Prompt          string `json:"prompt"`
	AspectRatio     string `json:"aspectRatio"`
	Count           int    `json:"count"`
	PromptOptimizer bool   `json:"promptOptimizer"`
}

type VideoPayload struct {
	Prompt     string `json:"prompt"`
	Duration   int    `json:"duration"`
	Resolution string `json:"resolution"`
	Ratio      string `json:"ratio"`
}

func ValidateImage(input ImagePayload) (ImagePayload, string, string, error) {
	input.Prompt = strings.TrimSpace(input.Prompt)
	if input.Prompt == "" || len(input.Prompt) > 1500 || unsafeText(input.Prompt) {
		return ImagePayload{}, "", "", errors.New("invalid prompt")
	}
	if input.AspectRatio == "" {
		input.AspectRatio = "1:1"
	}
	if input.Count == 0 {
		input.Count = 1
	}
	allowed := map[string]bool{"1:1": true, "16:9": true, "4:3": true, "3:2": true, "2:3": true, "3:4": true, "9:16": true, "21:9": true}
	if !allowed[input.AspectRatio] || input.Count < 1 || input.Count > 4 {
		return ImagePayload{}, "", "", errors.New("invalid image format")
	}
	body, _ := json.Marshal(input)
	return input, digest(body), fmt.Sprintf("生成 %d 张 image-01 图片，比例 %s，提示词：%q", input.Count, input.AspectRatio, input.Prompt), nil
}

func ValidateVideo(input VideoPayload) (VideoPayload, string, string, error) {
	input.Prompt = strings.TrimSpace(input.Prompt)
	if input.Prompt == "" || len(input.Prompt) > 2000 || unsafeText(input.Prompt) {
		return VideoPayload{}, "", "", errors.New("invalid prompt")
	}
	if input.Duration == 0 {
		input.Duration = 5
	}
	if input.Resolution == "" {
		input.Resolution = "2K"
	}
	if input.Ratio == "" {
		input.Ratio = "16:9"
	}
	allowedRatio := map[string]bool{"21:9": true, "16:9": true, "4:3": true, "1:1": true, "3:4": true, "9:16": true}
	if input.Duration < 4 || input.Duration > 15 || (input.Resolution != "768P" && input.Resolution != "2K") || !allowedRatio[input.Ratio] {
		return VideoPayload{}, "", "", errors.New("invalid video format")
	}
	body, _ := json.Marshal(input)
	return input, digest(body), fmt.Sprintf("生成 MiniMax-H3 视频，%d 秒 %s，比例 %s，提示词：%q", input.Duration, input.Resolution, input.Ratio, input.Prompt), nil
}

func digest(body []byte) string { sum := sha256.Sum256(body); return hex.EncodeToString(sum[:]) }
func unsafeText(value string) bool {
	return strings.ContainsAny(value, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x0b\x0c\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f\x7f")
}
