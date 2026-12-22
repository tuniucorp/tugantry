package hunyuan3d

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type Payload struct {
	Mode         string `json:"mode"`
	Prompt       string `json:"prompt,omitempty"`
	AttachmentID string `json:"attachmentId,omitempty"`
	ImageSHA256  string `json:"imageSha256,omitempty"`
	ImageName    string `json:"imageName,omitempty"`
	Model        string `json:"model,omitempty"`
	GenerateType string `json:"generateType,omitempty"`
	ResultFormat string `json:"resultFormat,omitempty"`
	EnablePBR    bool   `json:"enablePbr"`
	FaceCount    int64  `json:"faceCount,omitempty"`
}

func Validate(input Payload) (Payload, string, string, error) {
	input.Mode = strings.ToLower(strings.TrimSpace(input.Mode))
	if input.Mode == "" {
		input.Mode = "pro"
	}
	if input.Mode != "pro" {
		return Payload{}, "", "", errors.New("invalid mode")
	}
	input.Prompt = strings.TrimSpace(input.Prompt)
	if (input.Prompt == "") == (input.AttachmentID == "") {
		return Payload{}, "", "", errors.New("exactly one input is required")
	}
	maxPrompt := 1024
	if len([]rune(input.Prompt)) > maxPrompt || unsafeText(input.Prompt) {
		return Payload{}, "", "", errors.New("invalid prompt")
	}
	if input.AttachmentID != "" && (!opaqueID(input.AttachmentID) || len(input.ImageSHA256) != 64 || input.ImageName == "") {
		return Payload{}, "", "", errors.New("invalid image")
	}
	input.ResultFormat = strings.ToUpper(strings.TrimSpace(input.ResultFormat))
	allowedFormats := map[string]bool{"": true, "STL": true, "USDZ": true, "FBX": true}
	if !allowedFormats[input.ResultFormat] {
		return Payload{}, "", "", errors.New("invalid format")
	}
	{
		if input.Model == "" {
			input.Model = "3.1"
		}
		if input.Model != "3.0" && input.Model != "3.1" {
			return Payload{}, "", "", errors.New("invalid model")
		}
		if input.GenerateType == "" {
			input.GenerateType = "Normal"
		}
		if !map[string]bool{"Normal": true, "LowPoly": true, "Geometry": true, "Sketch": true}[input.GenerateType] {
			return Payload{}, "", "", errors.New("invalid generate type")
		}
		if input.Model == "3.1" && input.GenerateType == "LowPoly" {
			return Payload{}, "", "", errors.New("unsupported low poly")
		}
		if input.FaceCount == 0 {
			input.FaceCount = 500000
		}
		if input.FaceCount < 3000 || input.FaceCount > 1500000 {
			return Payload{}, "", "", errors.New("invalid face count")
		}
	}
	body, _ := json.Marshal(input)
	sum := sha256.Sum256(body)
	source := fmt.Sprintf("文字提示词：%q", input.Prompt)
	if input.AttachmentID != "" {
		source = fmt.Sprintf("当前任务图片：%s（SHA-256 %s…）", input.ImageName, input.ImageSHA256[:12])
	}
	preview := fmt.Sprintf("使用混元生 3D Pro 生成模型；输出格式：%s；PBR：%t；%s", defaultFormat(input.ResultFormat), input.EnablePBR, source)
	return input, hex.EncodeToString(sum[:]), preview, nil
}

func defaultFormat(value string) string {
	if value == "" {
		return "服务默认格式"
	}
	return value
}
func opaqueID(value string) bool {
	if len(value) < 8 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-", r)) {
			return false
		}
	}
	return true
}
func unsafeText(value string) bool {
	return strings.ContainsAny(value, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x0b\x0c\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f\x7f")
}
