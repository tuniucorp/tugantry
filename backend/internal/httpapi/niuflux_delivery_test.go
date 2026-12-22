package httpapi

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/workspace"
)

type fluxTransport func(*http.Request) (*http.Response, error)

func (f fluxTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFluxDeliveryStartsWithoutVideoLibrary(t *testing.T) {
	t.Setenv("NIUFLUX_ENABLED", "true")
	t.Setenv("NIUFLUX_DELIVERY_TOKEN", strings.Repeat("d", 32))
	s := New(config.Config{
		Environment: "test", AuthMode: "dev", PublicURL: "http://tugantry.test",
		FrontendURL: "http://tugantry.test", SessionIdle: time.Hour, SessionAbsolute: time.Hour,
		DatabasePath:    filepath.Join(t.TempDir(), "tugantry.db"),
		VideoObjectMode: "local", VideoObjectRoot: t.TempDir(), NiuFluxURL: testNiuFluxURL,
	}, nil, &fakeAgent{})
	defer s.workspace.Close()
	if s.videoObjects == nil {
		t.Fatal("NiuFlux delivery storage was not initialized")
	}
	s.niuFluxDelegate = func(_ context.Context, _ auth.Principal, source *oauth2.Token) (*oauth2.Token, auth.DelegatedToken, error) {
		return source, auth.DelegatedToken{AccessToken: "delegated-fixture-only", Expiry: time.Now().Add(time.Minute)}, nil
	}
	if !s.fluxEnabled() {
		t.Fatal("NiuFlux failed to enable with delivery storage and delegate configured")
	}
	if s.videoAnalyzer != nil || s.imageAnalyzer != nil || s.videoSpeech != nil {
		t.Fatal("NiuFlux enabled video analysis components")
	}
}

func TestFluxDeliveryVerifiesBeforeAck(t *testing.T) {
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
	j := workspace.FluxJob{ID: "job", Owner: "owner", State: "running", Snapshot: []byte("{}")}
	if err = db.RegisterFlux(ctx, j); err != nil {
		t.Fatal(err)
	}
	valid := false
	acked := false
	client := fluxRequests
	defer func() { fluxRequests = client }()
	fluxRequests = &http.Client{Transport: fluxTransport(func(r *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"id":"job","state":"ready","kind":"image","result":{"sha256":"%x","bytes":3,"content_type":"image/png"}}`, sha256.Sum256([]byte("png")))
		h := make(http.Header)
		if strings.HasSuffix(r.URL.Path, "/result") {
			body = "bad"
			if valid {
				body = "png"
			}
			h.Set("Content-Type", "image/png")
		}
		if strings.HasSuffix(r.URL.Path, "/ack") {
			acked = true
		}
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if s.syncFlux(ctx, j) == nil || acked {
		t.Fatal("accepted corrupt result")
	}
	valid = true
	if err = s.syncFlux(ctx, j); err != nil || acked {
		t.Fatalf("archive: %v", err)
	}
	if err = s.syncFlux(ctx, j); err != nil || !acked {
		t.Fatalf("ack: %v", err)
	}
	saved, err := db.FluxJob(ctx, j.Owner, j.ID)
	if err != nil || saved.State != "delivered" {
		t.Fatal(saved, err)
	}
	if _, err = db.FluxJob(ctx, "other", j.ID); err == nil {
		t.Fatal("cross-owner result")
	}
}

func TestFluxAdmissionReplayAtLimit(t *testing.T) {
	db, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for i := 0; i < 24; i++ {
		if ok, err := db.BeginFluxIntent(ctx, "alice", fmt.Sprint(i), "original"); err != nil || !ok {
			t.Fatalf("admission %d: %v", i, err)
		}
	}
	if _, err := db.BeginFluxIntent(ctx, "alice", "extra", "another"); err != workspace.ErrCapabilityDailyLimit {
		t.Fatalf("unexpected limit: %v", err)
	}
	if ok, err := db.BeginFluxIntent(ctx, "alice", "0", "original"); !ok || err != nil {
		t.Fatal("replay", err)
	}
	if ok, err := db.BeginFluxIntent(ctx, "alice", "0", "changed"); ok || err != nil {
		t.Fatal("conflicting replay", err)
	}
	if ok, err := db.BeginFluxIntent(ctx, "bob", "0", "original"); !ok || err != nil {
		t.Fatal("isolated quota", err)
	}
}

func TestFluxSyncUpdatesProgressWithoutRedundantWrites(t *testing.T) {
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
	initial := `{"id":"job-1","state":"queued","kind":"video","updated":100,"progress":{"phase":"queued","queue_ahead":2,"updated_at":100}}`
	j := workspace.FluxJob{ID: "job-1", Owner: "owner", State: "queued", Snapshot: []byte(initial)}
	if err = db.RegisterFlux(ctx, j); err != nil {
		t.Fatal(err)
	}
	var upstream string
	client := fluxRequests
	defer func() { fluxRequests = client }()
	fluxRequests = &http.Client{Transport: fluxTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(upstream))}, nil
	})}
	// Same state + same progress (only outer updated changed) must not rewrite snapshot.
	upstream = `{"id":"job-1","state":"queued","kind":"video","updated":105,"progress":{"queue_ahead":2,"phase":"queued","updated_at":100}}`
	if err = s.syncFlux(ctx, j); err != nil {
		t.Fatalf("no-op sync: %v", err)
	}
	saved, err := db.FluxJob(ctx, "owner", "job-1")
	if err != nil || string(saved.Snapshot) != initial {
		t.Fatalf("unexpected rewrite on unchanged progress: %s (%v)", string(saved.Snapshot), err)
	}
	// Same state (queued) with changed queue_ahead must persist updated snapshot.
	upstream = `{"id":"job-1","state":"queued","kind":"video","updated":110,"progress":{"phase":"queued","queue_ahead":1,"updated_at":110}}`
	if err = s.syncFlux(ctx, j); err != nil {
		t.Fatalf("queue progress sync: %v", err)
	}
	saved, err = db.FluxJob(ctx, "owner", "job-1")
	if err != nil || !strings.Contains(string(saved.Snapshot), `"queue_ahead":1`) {
		t.Fatalf("queue progress not saved: %s (%v)", string(saved.Snapshot), err)
	}
	// Transition to running, then advance sampling step within running.
	upstream = `{"id":"job-1","state":"running","kind":"video","updated":120,"progress":{"phase":"sampling","step":3,"total_steps":20,"percent":18,"updated_at":120}}`
	if err = s.syncFlux(ctx, j); err != nil {
		t.Fatalf("running sync: %v", err)
	}
	upstream = `{"id":"job-1","state":"running","kind":"video","updated":180,"progress":{"phase":"sampling","step":4,"total_steps":20,"percent":22,"updated_at":180}}`
	if err = s.syncFlux(ctx, j); err != nil {
		t.Fatalf("step advance sync: %v", err)
	}
	saved, err = db.FluxJob(ctx, "owner", "job-1")
	if err != nil || !strings.Contains(string(saved.Snapshot), `"step":4`) {
		t.Fatalf("running step progress not saved: %s (%v)", string(saved.Snapshot), err)
	}
}

func TestFluxChatStatusForwardsProgressAndServerTime(t *testing.T) {
	db, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	objects, err := videoobjects.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Server{workspace: db, videoObjects: objects}
	ctx := context.Background()
	taskID := strings.Repeat("a", 32)
	op, err := db.CreateIntegrationOperation(ctx, workspace.IntegrationOperation{
		Owner: "owner", ActorUsername: "alice", TaskID: taskID, ProjectID: "proj", PreparedRunID: "run-1",
		Provider: "niuflux", Operation: "video.generate", Risk: "write", InputDigest: "digest",
		PayloadJSON: "{}", SanitizedPreview: "preview", CredentialVersion: "1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.UpdateIntegrationOperation(ctx, op, "accepted", "remote-job-1", "", ""); err != nil {
		t.Fatal(err)
	}
	snapshot := `{"id":"remote-job-1","state":"running","kind":"video","progress":{"phase":"sampling","phase_label":"视频采样","percent":56,"step":12,"total_steps":20,"started_at":1000,"estimated_ready_at":2690}}`
	if err = db.RegisterFlux(ctx, workspace.FluxJob{ID: "remote-job-1", Owner: "owner", State: "running", Snapshot: []byte(snapshot)}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID+"/generations/"+op.ID, nil)
	s.writeFluxChatStatus(rec, req, "owner", taskID, op.ID, false)
	if rec.Code != 200 || rec.Header().Get("X-Server-Time") == "" {
		t.Fatalf("chat status code=%d header=%q body=%s", rec.Code, rec.Header().Get("X-Server-Time"), rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"state":"running"`) || !strings.Contains(body, `"step":12`) || !strings.Contains(body, `"percent":56`) {
		t.Fatalf("chat status did not forward progress: %s", body)
	}
}
