package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/workspace"
)

func TestFluxDeliveryRetainsDurationAfterUpstreamAckClearsParameters(t *testing.T) {
	db, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	objects, err := videoobjects.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Server{cfg: config.Config{NiuFluxURL: testNiuFluxURL}, workspace: db, videoObjects: objects}
	ctx := context.Background()
	j := workspace.FluxJob{ID: "duration-job", Owner: "owner", State: "running", Snapshot: []byte(`{"parameters":{"duration":5}}`)}
	if err := db.RegisterFlux(ctx, j); err != nil {
		t.Fatal(err)
	}
	original := fluxRequests
	defer func() { fluxRequests = original }()
	acked := false
	fluxRequests = &http.Client{Transport: fluxTransport(func(r *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"id":"duration-job","state":"ready","kind":"video","parameters":{"prompt":"山谷","resolution":"720p-portrait","duration":5},"result":{"sha256":"%x","bytes":3,"content_type":"video/mp4"}}`, sha256.Sum256([]byte("mp4")))
		header := make(http.Header)
		if strings.HasSuffix(r.URL.Path, "/result") {
			body = "mp4"
			header.Set("Content-Type", "video/mp4")
		} else if strings.HasSuffix(r.URL.Path, "/ack") || acked {
			acked = true
			body = `{"id":"duration-job","kind":"video","state":"delivered","parameters":{}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for range 2 {
		if err := s.syncFlux(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := db.FluxJob(ctx, j.Owner, j.ID)
	if err != nil || saved.State != "delivered" || !acked {
		t.Fatal("delivery incomplete", saved.State, err)
	}
	var snapshot struct {
		Parameters struct{ Duration int }
	}
	if err := json.Unmarshal(saved.Snapshot, &snapshot); err != nil || snapshot.Parameters.Duration != 5 {
		t.Fatal("duration lost after ack", string(saved.Snapshot), err)
	}
}
