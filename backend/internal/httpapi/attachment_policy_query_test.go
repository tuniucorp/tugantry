package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

type policyNavigationAgent struct {
	*fakeAgent
	*workspace.Store
	blockedOwner string
	entered      chan struct{}
	release      chan struct{}
	migrations   atomic.Int32
	probes       atomic.Int32
	policyErr    error
	policyDelay  time.Duration
	resolveDelay time.Duration
	unreadyOwner string
	unreadyCalls atomic.Int32
	probedOwner  atomic.Value
	migrationErr error
}

func (a *policyNavigationAgent) MigrateNavigation(ctx context.Context, owner string, _ workspace.NavigationSnapshot) error {
	a.migrations.Add(1)
	if owner == a.blockedOwner {
		select {
		case a.entered <- struct{}{}:
		default:
		}
		select {
		case <-a.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return a.migrationErr
}

func TestNavigationInitializationFailureCanRecoverAndConcurrentCallsShareSuccess(t *testing.T) {
	a := &policyNavigationAgent{fakeAgent: &fakeAgent{}, migrationErr: errors.New("synthetic migration failure"), entered: make(chan struct{}, 1), release: make(chan struct{})}
	s := devServer(a)
	a.Store = s.workspace
	const owner = "retry-owner"
	if _, err := s.navigation(context.Background(), owner); err == nil || s.navigationSeedReady(owner) {
		t.Fatal("failed migration became Ready")
	}
	a.migrationErr, a.blockedOwner = nil, owner
	results := make(chan error, 2)
	go func() { _, err := s.navigation(context.Background(), owner); results <- err }()
	select {
	case <-a.entered:
	case <-time.After(time.Second):
		t.Fatal("recovery did not start")
	}
	go func() { _, err := s.navigation(context.Background(), owner); results <- err }()
	close(a.release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("concurrent initialization did not finish")
		}
	}
	if a.migrations.Load() != 2 || !s.navigationSeedReady(owner) {
		t.Fatalf("migrations=%d", a.migrations.Load())
	}
}

func (a *policyNavigationAgent) TaskAttachmentPolicy(ctx context.Context, owner string, _ runtime.TaskRef) (runtime.AttachmentPolicy, error) {
	a.probes.Add(1)
	a.probedOwner.Store(owner)
	if a.policyDelay > 0 {
		select {
		case <-time.After(a.policyDelay):
		case <-ctx.Done():
			return runtime.AttachmentPolicy{}, ctx.Err()
		}
	}
	return runtime.LegacyAttachmentPolicy("legacy"), a.policyErr
}

func (a *policyNavigationAgent) RuntimeStatus(ctx context.Context, owner string) (runtime.RuntimeStatus, error) {
	if owner == a.unreadyOwner {
		a.unreadyCalls.Add(1)
		return runtime.RuntimeStatus{State: "idle"}, nil
	}
	return a.fakeAgent.RuntimeStatus(ctx, owner)
}

func (a *policyNavigationAgent) ResolveTask(ctx context.Context, owner, id string) (workspace.Task, error) {
	if a.resolveDelay > 0 {
		select {
		case <-time.After(a.resolveDelay):
		case <-ctx.Done():
			return workspace.Task{}, ctx.Err()
		}
	}
	return a.Store.ResolveTask(ctx, owner, id)
}

func TestNavigationInitializationDoesNotBlockOtherEmployee(t *testing.T) {
	a := &policyNavigationAgent{fakeAgent: &fakeAgent{}, blockedOwner: "slow-owner", entered: make(chan struct{}, 1), release: make(chan struct{})}
	s := devServer(a)
	a.Store = s.workspace
	defer close(a.release)
	done := make(chan error, 1)
	go func() { _, err := s.navigation(context.Background(), a.blockedOwner); done <- err }()
	select {
	case <-a.entered:
	case <-time.After(time.Second):
		t.Fatal("migration did not start")
	}
	other := make(chan error, 1)
	go func() { _, err := s.navigation(context.Background(), "ready-owner"); other <- err }()
	select {
	case err := <-other:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("another employee waited for the blocked migration")
	}
}

func TestAttachmentPolicyTimeoutAndReadinessClassification(t *testing.T) {
	for _, c := range []struct {
		name                      string
		policyDelay, resolveDelay time.Duration
		policyErr                 error
		unready                   bool
		status                    int
		reason                    string
		probes                    int32
	}{
		{"probe timeout", 10 * time.Second, 0, nil, false, 200, "attachment_policy_timeout", 1},
		{"task access timeout", 0, 10 * time.Second, nil, false, 503, "attachment_policy_timeout", 0},
		{"probe unavailable", 0, 0, errors.New("upstream private detail"), false, 200, "attachment_policy_unavailable", 1},
		{"engine mismatch", 0, 0, runtime.ErrRuntimeEngineMismatch, false, 409, "runtime_engine_mismatch", 1},
		{"runtime asleep", 0, 0, nil, true, 503, "runtime_not_ready", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := &policyNavigationAgent{fakeAgent: &fakeAgent{}, policyDelay: c.policyDelay, resolveDelay: c.resolveDelay, policyErr: c.policyErr}
			s := devServer(a)
			a.Store = s.workspace
			cookie := loginCookie(t, s)
			owner := auth.ResourceKey("dev", "employee")
			projects, _ := s.workspace.List(context.Background(), owner)
			if c.unready {
				a.unreadyOwner = owner
			}
			r := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+projects[0].Tasks[0].ID+"/attachment-policy", nil)
			r.AddCookie(cookie)
			result := httptest.NewRecorder()
			started := time.Now()
			s.Handler().ServeHTTP(result, r)
			if result.Code != c.status || !strings.Contains(result.Body.String(), c.reason) || a.probes.Load() != c.probes {
				t.Fatalf("status=%d probes=%d body=%s", result.Code, a.probes.Load(), result.Body.String())
			}
			if strings.Contains(result.Body.String(), "private detail") {
				t.Fatal("raw failure leaked")
			}
			if elapsed := time.Since(started); elapsed > 3250*time.Millisecond {
				t.Fatalf("query exceeded full budget: %s", elapsed)
			}
		})
	}
}

func TestAttachmentPolicyUsesSharedOwnerAndHonorsRevocation(t *testing.T) {
	a := &policyNavigationAgent{fakeAgent: &fakeAgent{}}
	s := devServer(a)
	a.Store = s.workspace
	_ = loginCookieAs(t, s, "alice")
	cookie := loginCookieAs(t, s, "bob")
	owner := workspace.DirectoryUser{Subject: "alice", ResourceKey: auth.ResourceKey("dev", "alice"), Username: "alice"}
	member := workspace.DirectoryUser{Subject: "bob", ResourceKey: auth.ResourceKey("dev", "bob"), Username: "bob"}
	projects, err := s.workspace.List(context.Background(), owner.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	membership, err := s.workspace.ShareTask(context.Background(), owner, projects[0], task, member)
	if err != nil {
		t.Fatal(err)
	}
	a.unreadyOwner = member.ResourceKey
	request := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+task.ID+"/attachment-policy", nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	w := request()
	if w.Code != 200 || a.probedOwner.Load() != owner.ResourceKey || a.unreadyCalls.Load() != 0 {
		t.Fatalf("wrong shared readiness/owner: status=%d body=%s", w.Code, w.Body.String())
	}
	a.unreadyOwner = owner.ResourceKey
	w = request()
	if w.Code != 200 || !strings.Contains(w.Body.String(), "runtime_not_ready") || a.probes.Load() != 1 {
		t.Fatalf("cold owner status=%d body=%s", w.Code, w.Body.String())
	}
	a.unreadyOwner = ""
	if _, err := s.workspace.RemoveTaskMember(context.Background(), owner.Subject, task.ID, membership.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.navigation(context.Background(), member.ResourceKey); err != nil {
		t.Fatal(err)
	}
	w = request()
	if w.Code != 404 || a.probes.Load() != 1 {
		t.Fatalf("revoked member was probed: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestBlockedMigrationDoesNotBlockPolicyUploadOrStatus(t *testing.T) {
	a := &policyNavigationAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}}, blockedOwner: "blocked", entered: make(chan struct{}, 1), release: make(chan struct{})}
	s := devServer(a)
	a.Store = s.workspace
	cookie := loginCookie(t, s)
	owner := auth.ResourceKey("dev", "employee")
	projects, _ := s.workspace.List(context.Background(), owner)
	task := projects[0].Tasks[0]
	if _, err := s.navigation(context.Background(), owner); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = s.navigation(context.Background(), a.blockedOwner) }()
	defer func() { close(a.release); <-done }()
	select {
	case <-a.entered:
	case <-time.After(time.Second):
		t.Fatal("migration did not start")
	}
	var sheet strings.Builder
	sheet.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for row := 1; row <= 70; row++ {
		fmt.Fprintf(&sheet, `<row r="%d"><c r="A%d" t="inlineStr"><is><t>%s</t></is></c></row>`, row, row, strings.Repeat("a", 10000))
	}
	sheet.WriteString(`</sheetData></worksheet>`)
	var file bytes.Buffer
	z := zip.NewWriter(&file)
	entries := []struct{ name, body string }{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Synthetic" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
		{"xl/worksheets/sheet1.xml", sheet.String()},
	}
	for _, entry := range entries {
		w, err := z.CreateHeader(&zip.FileHeader{Name: entry.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(entry.body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	var multipartBody bytes.Buffer
	form := multipart.NewWriter(&multipartBody)
	part, _ := form.CreateFormFile("file", "synthetic.xlsx")
	_, _ = part.Write(file.Bytes())
	_ = form.Close()
	base := "http://tugantry.test/api/v1/tasks/" + task.ID
	for _, suffix := range []string{"/attachment-policy", "/attachments", "/active-run", "/queue"} {
		var r *http.Request
		want := 200
		if suffix == "/attachments" {
			r = httptest.NewRequest(http.MethodPost, base+suffix, &multipartBody)
			r.Header.Set("Content-Type", form.FormDataContentType())
			r.Header.Set("Origin", "http://tugantry.test")
			want = 201
		} else {
			r = httptest.NewRequest(http.MethodGet, base+suffix, nil)
		}
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		finished := make(chan struct{})
		go func() { defer close(finished); s.Handler().ServeHTTP(w, r) }()
		select {
		case <-finished:
		case <-time.After(time.Second):
			t.Fatalf("%s was blocked by another employee", suffix)
		}
		if w.Code != want {
			t.Fatalf("%s status=%d body=%s", suffix, w.Code, w.Body.String())
		}
		if suffix == "/attachments" {
			var meta runtime.Attachment
			if json.Unmarshal(w.Body.Bytes(), &meta) != nil || meta.Size != int64(file.Len()) {
				t.Fatal("upload metadata mismatch")
			}
			data, err := a.fakeAgent.TaskAttachment(context.Background(), owner, runtime.TaskRef{LegacyID: task.ID, ProjectKey: task.ProjectKey, Key: task.Key}, meta.ID, true)
			if err != nil || !bytes.Equal(data.Data, file.Bytes()) {
				t.Fatal("uploaded bytes changed")
			}
		}
	}
}

func TestAttachmentNavigationAcrossBackendsPostgres(t *testing.T) {
	url := os.Getenv("TUGANTRY_ATTACHMENT_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("isolated PostgreSQL not configured")
	}
	firstStore, err := workspace.Open(url)
	if err != nil {
		t.Fatal(err)
	}
	defer firstStore.Close()
	secondStore, err := workspace.Open(url)
	if err != nil {
		t.Fatal(err)
	}
	defer secondStore.Close()
	a := &policyNavigationAgent{fakeAgent: &fakeAgent{}, Store: firstStore, blockedOwner: "postgres-owner", entered: make(chan struct{}, 1), release: make(chan struct{})}
	b := &policyNavigationAgent{fakeAgent: &fakeAgent{}, Store: secondStore}
	first := devServer(a)
	first.workspace = firstStore
	second := devServer(b)
	second.workspace = secondStore
	done := make(chan error, 1)
	go func() { _, err := first.navigation(context.Background(), a.blockedOwner); done <- err }()
	released := false
	defer func() {
		if !released {
			close(a.release)
			<-done
		}
	}()
	select {
	case <-a.entered:
	case <-time.After(time.Second):
		t.Fatal("migration did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := second.navigation(ctx, a.blockedOwner); err == nil || b.migrations.Load() != 0 {
		t.Fatalf("cross-backend lease was bypassed: err=%v migrations=%d", err, b.migrations.Load())
	}
	if _, err := second.navigation(context.Background(), "postgres-other-owner"); err != nil {
		t.Fatal(err)
	}
	close(a.release)
	released = true
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := second.navigation(context.Background(), a.blockedOwner); err != nil {
		t.Fatal(err)
	}
	if a.migrations.Load() != 1 || b.migrations.Load() != 2 {
		t.Fatal("expected serialized idempotent migration on each Backend")
	}
}

func TestNavigationInitializationWaitHonorsCancellation(t *testing.T) {
	a := &policyNavigationAgent{fakeAgent: &fakeAgent{}, blockedOwner: "same-owner", entered: make(chan struct{}, 1), release: make(chan struct{})}
	s := devServer(a)
	a.Store = s.workspace
	defer close(a.release)
	go func() { _, _ = s.navigation(context.Background(), a.blockedOwner) }()
	select {
	case <-a.entered:
	case <-time.After(time.Second):
		t.Fatal("migration did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.navigation(ctx, a.blockedOwner); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled navigation succeeded")
		}
	case <-time.After(150 * time.Millisecond):
		t.Fatal("cancelled navigation still waits for a local mutex")
	}
}

func TestAttachmentPolicyReadDoesNotRunNavigationMigration(t *testing.T) {
	a := &policyNavigationAgent{fakeAgent: &fakeAgent{}}
	s := devServer(a)
	a.Store = s.workspace
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+task.ID+"/attachment-policy", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || a.probes.Load() != 1 {
		t.Fatalf("status=%d probes=%d body=%s", response.Code, a.probes.Load(), response.Body.String())
	}
	if a.migrations.Load() != 0 {
		t.Fatal("read-only policy query triggered navigation migration")
	}
}
