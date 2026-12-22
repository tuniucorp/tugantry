package videoindex

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientValidatesWorkerResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-TuGantry-Filename") != "clip.mp4" {
			t.Fatal("missing worker request metadata")
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"durationMs":2000,"width":1280,"height":720,"segments":[{"startMs":0,"endMs":2000,"title":"登机","summary":"旅客登机","labels":["机场"],"visualEmbedding":[1,0],"textEmbedding":[0,1],"confidence":0.9}]}`)
	}))
	defer server.Close()
	client := New(server.URL, "token", time.Second)
	result, err := client.Analyze(context.Background(), strings.NewReader("video"), 5, "video/mp4", "clip.mp4")
	if err != nil || len(result.Segments) != 1 || result.Segments[0].Title != "登机" {
		t.Fatalf("Analyze() = %#v, %v", result, err)
	}
}

func TestValidateRejectsOverlappingSegments(t *testing.T) {
	result := Result{DurationMS: 2000, Width: 10, Height: 10, Segments: []Segment{
		{StartMS: 0, EndMS: 1200, Summary: "one", VisualEmbedding: []float64{1}, TextEmbedding: []float64{1}, Confidence: 1},
		{StartMS: 1000, EndMS: 2000, Summary: "two", VisualEmbedding: []float64{1}, TextEmbedding: []float64{1}, Confidence: 1},
	}}
	err := Validate(&result)
	if err == nil {
		t.Fatal("expected overlap rejection")
	}
}
