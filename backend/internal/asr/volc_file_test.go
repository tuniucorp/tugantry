package asr

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestVolcFileIntegration(t *testing.T) {
	apiKey := strings.TrimSpace(os.Getenv("VOLC_ASR_API_KEY"))
	audioPath := strings.TrimSpace(os.Getenv("VOLC_ASR_TEST_AUDIO"))
	if apiKey == "" || audioPath == "" {
		t.Skip("set VOLC_ASR_API_KEY and VOLC_ASR_TEST_AUDIO to run the real provider test")
	}
	file, err := os.Open(audioPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	result, err := NewVolcFile(apiKey, 2*time.Minute).Recognize(context.Background(), file, info.Size(), "mp3")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(result.Text) == "" || result.DurationMS <= 0 || len(result.Segments) == 0 {
		t.Fatalf("incomplete real ASR result: duration=%d segments=%d text_empty=%t", result.DurationMS, len(result.Segments), strings.TrimSpace(result.Text) == "")
	}
	t.Logf("real ASR succeeded: duration_ms=%d segments=%d text=%q", result.DurationMS, len(result.Segments), result.Text)
}

func TestVolcFileSendsBoundedBase64AndParsesUtterances(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/auc/bigmodel/recognize/flash" || r.Header.Get("X-Api-Key") != "volc-key" || r.Header.Get("X-Api-Resource-Id") != volcFileResourceID || r.Header.Get("X-Api-Sequence") != "-1" || r.Header.Get("X-Api-Request-Id") != "request-id" {
			t.Fatalf("unexpected request path=%q headers=%v", r.URL.Path, r.Header)
		}
		var input struct {
			User struct {
				UID string `json:"uid"`
			} `json:"user"`
			Audio struct {
				Data string `json:"data"`
			} `json:"audio"`
			Request struct {
				ModelName      string `json:"model_name"`
				EnableITN      bool   `json:"enable_itn"`
				ShowUtterances bool   `json:"show_utterances"`
			} `json:"request"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		decoded, err := base64.StdEncoding.DecodeString(input.Audio.Data)
		if err != nil || string(decoded) != "audio" || input.User.UID != "tugantry-video-index" || input.Request.ModelName != "bigmodel" || !input.Request.EnableITN || !input.Request.ShowUtterances {
			t.Fatalf("unexpected input: %#v decoded=%q err=%v", input, decoded, err)
		}
		w.Header().Set("X-Api-Status-Code", "20000000")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"audio_info":{"duration":2499},"result":{"text":"关闭透传。","utterances":[{"start_time":450,"end_time":1530,"text":"关闭透传。"}]}}`))
	}))
	defer upstream.Close()

	client := NewVolcFile("volc-key", time.Second)
	client.endpoint = upstream.URL + "/api/v3/auc/bigmodel/recognize/flash"
	client.newID = func() (string, error) { return "request-id", nil }
	result, err := client.Recognize(context.Background(), strings.NewReader("audio"), 5, "mp3")
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "关闭透传。" || result.DurationMS != 2499 || len(result.Segments) != 1 || result.Segments[0].StartMS != 450 || result.Segments[0].EndMS != 1530 {
		t.Fatalf("result = %#v", result)
	}
}

func TestVolcFileTreatsSilenceAsEmptySuccess(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("X-Api-Status-Code", "20000003")
	}))
	defer upstream.Close()
	client := NewVolcFile("volc-key", time.Second)
	client.endpoint = upstream.URL
	client.newID = func() (string, error) { return "request-id", nil }
	result, err := client.Recognize(context.Background(), strings.NewReader("audio"), 5, "mp3")
	if err != nil || result.Text != "" || len(result.Segments) != 0 {
		t.Fatalf("result=%#v err=%v", result, err)
	}
}

func TestVolcFileRejectsOversizedAudioBeforeNetwork(t *testing.T) {
	client := NewVolcFile("volc-key", time.Second)
	if _, err := client.Recognize(context.Background(), strings.NewReader("x"), maxVolcAudioBytes+1, "mp3"); err == nil {
		t.Fatal("expected oversized audio rejection")
	}
}
