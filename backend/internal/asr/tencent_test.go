package asr

import (
	"encoding/binary"
	"math"
	"net/url"
	"testing"
	"time"
)

func TestTencentSignedURLContainsRequiredParametersWithoutSecretKey(t *testing.T) {
	client := NewTencent(TencentConfig{
		AppID:           "123456",
		SecretID:        "AKID-example",
		SecretKey:       "must-not-appear",
		EngineModelType: "16k_zh",
		Timeout:         10 * time.Second,
	})
	raw := client.signedURL("voice-id", time.Unix(1_700_000_000, 0))
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if parsed.Host != tencentHost || parsed.Path != "/asr/v2/123456" {
		t.Fatalf("unexpected endpoint %s", parsed.Redacted())
	}
	if query.Get("secretid") != "AKID-example" || query.Get("voice_id") != "voice-id" || query.Get("signature") == "" {
		t.Fatalf("missing signed parameters: %v", query)
	}
	if query.Get("secretkey") != "" || query.Get("signature") == "must-not-appear" {
		t.Fatal("secret key leaked into signed URL")
	}
}

func TestPCMFloat32IsClampedAndResampled(t *testing.T) {
	values := []float32{-2, -0.5, 0.5, 2}
	input := make([]byte, len(values)*4)
	for index, value := range values {
		binary.LittleEndian.PutUint32(input[index*4:], math.Float32bits(value))
	}
	output, err := pcmF32ToS16LE(input, 32000, 16000)
	if err != nil {
		t.Fatal(err)
	}
	if len(output) != 4 {
		t.Fatalf("output bytes=%d", len(output))
	}
	if got := int16(binary.LittleEndian.Uint16(output[:2])); got != -32767 {
		t.Fatalf("first sample=%d", got)
	}
	if got := int16(binary.LittleEndian.Uint16(output[2:])); got != 32767 {
		t.Fatalf("last sample=%d", got)
	}
}

func TestPCMRejectsUnalignedPayload(t *testing.T) {
	if _, err := pcmF32ToS16LE([]byte{1, 2, 3}, 48000, 16000); err == nil {
		t.Fatal("expected unaligned PCM payload to fail")
	}
}
