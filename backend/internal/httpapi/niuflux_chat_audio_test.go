package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"tugantry/backend/internal/niuflux"
)

func TestFluxChatWirePreservesLegacyAndExplicitSilence(t *testing.T) {
	for _, tc := range []struct {
		name, payload, body string
	}{
		{"legacy video", `{"kind":"video","prompt":"lake","resolution":"high"}`, `{"kind":"video","prompt":"lake","resolution":"high"}`},
		{"explicit silence", `{"kind":"video","prompt":"lake","resolution":"high","audio":false}`, `{"audio":false,"kind":"video","prompt":"lake","resolution":"high"}`},
		{"explicit sound", `{"kind":"video","prompt":"lake","resolution":"720p-portrait","audio":true}`, `{"audio":true,"kind":"video","prompt":"lake","resolution":"720p-portrait"}`},
		{"selected duration", `{"kind":"video","prompt":"lake","resolution":"720p-landscape","audio":false,"duration":5}`, `{"audio":false,"duration":5,"kind":"video","prompt":"lake","resolution":"720p-landscape"}`},
		{"image", `{"kind":"image","prompt":"lake","resolution":"1024"}`, `{"kind":"image","prompt":"lake","resolution":"1024"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p fluxChatPayload
			if err := json.Unmarshal([]byte(tc.payload), &p); err != nil {
				t.Fatal(err)
			}
			if got := string(p.wireBody()); got != tc.body {
				t.Fatalf("request digest changed: %s", got)
			}
		})
	}
}

func TestFluxChatRequiresRecognizedAudioCapabilities(t *testing.T) {
	oldClient := fluxRequests
	defer func() { fluxRequests = oldClient }()
	for _, tc := range []struct {
		name, kind, video string
		wantErr           bool
	}{
		{"default sound", "video", `"audio":true,"default_audio":true,`, false},
		{"default silence", "video", `"audio":true,"default_audio":false,`, false},
		{"silent only", "video", `"audio":false,"default_audio":false,`, false},
		{"legacy missing fields", "video", ``, true},
		{"missing default", "video", `"audio":true,`, true},
		{"contradictory default", "video", `"audio":false,"default_audio":true,`, true},
		{"invalid audio type", "video", `"audio":"true","default_audio":true,`, true},
		{"legacy image", "image", ``, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fluxRequests = &http.Client{Transport: fluxTransport(func(r *http.Request) (*http.Response, error) {
				body := `{"api_version":"v1","idempotency_ttl_seconds":604800,"kinds":{"image":{"resolutions":["1024"]},"video":{` + tc.video + `"resolutions":["low","high","720p-portrait"]}}}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			caps, err := fluxChatCapabilities(context.Background(), "https://niuflux.example.test/v1/", "fixture", tc.kind)
			if (err != nil) != tc.wantErr {
				t.Fatalf("capability classification: %+v, %v", caps, err)
			}
		})
	}
}

func TestFluxChatDurationCapabilityContract(t *testing.T) {
	oldClient := fluxRequests
	defer func() { fluxRequests = oldClient }()
	for _, tc := range []struct {
		name, fields string
		wantErr      bool
	}{
		{"legacy", ``, false},
		{"current", `,"durations":[4,5,6,7,8,9,10,11,12,13,14,15],"default_duration":10`, false},
		{"without service default", `,"durations":[4,5,15]`, false},
		{"empty", `,"durations":[]`, true},
		{"null", `,"durations":null`, true},
		{"fraction", `,"durations":[5.5]`, true},
		{"string", `,"durations":["5"]`, true},
		{"bool", `,"durations":[true]`, true},
		{"out of range", `,"durations":[3,5,16]`, true},
		{"default only", `,"default_duration":10`, true},
		{"default null", `,"durations":[5],"default_duration":null`, true},
		{"default missing from list", `,"durations":[5],"default_duration":10`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fluxRequests = &http.Client{Transport: fluxTransport(func(r *http.Request) (*http.Response, error) {
				body := `{"api_version":"v1","idempotency_ttl_seconds":604800,"kinds":{"video":{"resolutions":["720p-landscape"],"audio":true,"default_audio":true` + tc.fields + `}}}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			caps, err := fluxChatCapabilities(context.Background(), "https://niuflux.example.test/v1/", "fixture", "video")
			if (err != nil) != tc.wantErr {
				t.Fatalf("%+v: %v", caps, err)
			}
			if err == nil {
				values, err := niuflux.VideoDurations(caps)
				if err != nil || len(values) == 0 {
					t.Fatal("duration contract lost", values, err)
				}
			}
		})
	}
}
