package workspace

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEmptyWorkspaceReferencesAreOwnerScopedAndIncludeLegacyIdentities(t *testing.T) {
	for _, owner := range []string{"resource", "subject", "username", "someone-else"} {
		t.Run(owner, func(t *testing.T) {
			s, ctx, _ := restoreFixture(t)
			who := WorkspaceInitializationIdentity{"resource", "subject", "username"}
			if err := s.RequireEmptyWorkspaceReferences(ctx, who); err != nil {
				t.Fatal(err)
			}
			if _, err := s.CreateProject(ctx, owner, "历史项目"); err != nil {
				t.Fatal(err)
			}
			err := s.RequireEmptyWorkspaceReferences(ctx, who)
			if owner == "someone-else" && err != nil || owner != "someone-else" && !errors.Is(err, ErrWorkspaceInitializationHasData) {
				t.Fatal(err)
			}
		})
	}
}

func TestEmptyWorkspaceReferencesRejectWithoutLegacyProjects(t *testing.T) {
	statements := map[string]string{
		"orphan-object": `INSERT INTO task_objects VALUES('resource','old-task','order','synthetic')`,
		"skill":         `INSERT INTO personal_skills VALUES('resource','skill','skill','description','relative','digest',1,0,'now','now')`,
		"schedule":      `INSERT INTO scheduled_tasks(id,owner,actor_username,project_id,task_id,name,prompt,cron_expression,timezone,status,next_run_at,created_at,updated_at) VALUES('schedule','resource','username','project','task','name','synthetic','* * * * *','UTC','paused','now','now','now')`,
		"queue":         `INSERT INTO task_turn_queue(id,task_id,owner,actor_resource,actor_subject,execution_profile,source,message,status,queued_at,updated_at) VALUES('queue','task','resource','resource','subject','owner','browser','synthetic','succeeded','now','now')`,
		"shared":        `INSERT INTO shared_task_registry(task_id,owner_subject,owner_resource_key,owner_username,owner_display_name,project_id,project_key,project_name,task_key,task_name,engine,model_id,task_created_at,updated_at) VALUES('task','subject','resource','username','name','project','abcd','project','abcd','task','pi','deepseek-flash','now','now')`,
	}
	for name, query := range statements {
		t.Run(name, func(t *testing.T) {
			s, ctx, _ := restoreFixture(t)
			if _, err := s.db.ExecContext(ctx, query); err != nil {
				t.Fatal(err)
			}
			if err := s.RequireEmptyWorkspaceReferences(ctx, WorkspaceInitializationIdentity{"resource", "subject", "username"}); !errors.Is(err, ErrWorkspaceInitializationHasData) {
				t.Fatal(err)
			}
		})
	}
}

func TestEmptyWorkspaceAdmissionIsAttemptBoundAndLeaseFenced(t *testing.T) {
	s, ctx, now := restoreFixture(t)
	life, _, _ := s.PrepareRuntimeRestore(ctx, "pi-test", now)
	holder, _ := s.AcquireControlLease(ctx, "pi-test/engine", time.Minute)
	e := validRestoreEvidence(life.RestoreAttemptID)
	e.Report = nil
	if err := s.SaveRuntimeRestoreEvidence(ctx, "pi-test", life.RestoreAttemptID, holder, e, now); err != nil {
		t.Fatal(err)
	}
	if err := s.FailVerifiedRuntimeRestore(ctx, "pi-test", life.RestoreAttemptID, holder, "navigation_missing", now); err != nil {
		t.Fatal(err)
	}
	who := WorkspaceInitializationIdentity{"resource", "subject", "username"}
	for _, pair := range [][2]string{{strings.Repeat("b", 32), holder}, {life.RestoreAttemptID, "wrong-holder"}} {
		if err := s.BeginEmptyWorkspaceInitialization(ctx, "pi-test", pair[0], pair[1], who, now); !errors.Is(err, ErrRestoreAttemptChanged) {
			t.Fatal(err)
		}
	}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.BeginEmptyWorkspaceInitialization(ctx, "pi-test", life.RestoreAttemptID, holder, who, now) == nil {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("accepted %d confirmations", accepted.Load())
	}
	joined, _, err := s.PrepareRuntimeRestore(ctx, "pi-test", now)
	if err != nil || joined.RestoreAttemptID != life.RestoreAttemptID {
		t.Fatalf("ordinary warm changed admitted attempt: %+v %v", joined, err)
	}
	// Before a compatible Runtime is reached, evidence remains readable by old
	// Backends; an unsupported Runtime has not consumed initialization consent.
	decoded, _ := DecodeRuntimeRestoreEvidence(joined.RestoreEvidence)
	if decoded.Version != 1 || decoded.Initialization != nil {
		t.Fatal("premature versioned consent")
	}
}

func TestInitializationReceiptCannotBeLostOrUsedToBypassOrdinaryGate(t *testing.T) {
	s, ctx, now := restoreFixture(t)
	life, _, _ := s.PrepareRuntimeRestore(ctx, "pi-test", now)
	holder, _ := s.AcquireControlLease(ctx, "pi-test/engine", time.Minute)
	e := validRestoreEvidence(life.RestoreAttemptID)
	e.Version = 2
	e.Initialization = &WorkspaceInitializationReceipt{AttemptID: life.RestoreAttemptID, ConfirmedBy: "subject", ConfirmedAt: now.Format(time.RFC3339Nano), NoticeVersion: 1, TargetPVCUID: e.TargetPVCUID}
	if err := s.SaveRuntimeRestoreEvidence(ctx, "pi-test", life.RestoreAttemptID, holder, e, now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRuntimeRestore(ctx, "pi-test", life.RestoreAttemptID, holder, now); err == nil {
		t.Fatal("incomplete initialization activated")
	}
	e.Initialization.InventoryDigest = strings.Repeat("c", 64)
	e.Initialization.NavigationDigest = e.Report.Digest
	if err := s.SaveRuntimeRestoreEvidence(ctx, "pi-test", life.RestoreAttemptID, holder, e, now); err != nil {
		t.Fatal(err)
	}
	current, _ := s.RuntimeStorage(ctx, "pi-test")
	decoded, err := DecodeRuntimeRestoreEvidence(current.RestoreEvidence)
	if err != nil || !decoded.InitializationComplete(life.RestoreAttemptID) {
		t.Fatalf("receipt lost: %+v %v", decoded, err)
	}
	// The former decoder explicitly rejected every evidence version except 1.
	var old struct {
		Version int `json:"version"`
	}
	if json.Unmarshal([]byte(current.RestoreEvidence), &old) != nil || old.Version == 1 {
		t.Fatal("old Backend would accept and discard consent")
	}
	for range 2 {
		if err := s.FinishRuntimeRestore(ctx, "pi-test", life.RestoreAttemptID, holder, now); err != nil {
			t.Fatal(err)
		}
	}
	current, _ = s.RuntimeStorage(ctx, "pi-test")
	if current.MountGeneration != 2 {
		t.Fatal("generation advanced more than once")
	}
	e.Version = 1
	if _, err := json.Marshal(e); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(e)
	if _, err := DecodeRuntimeRestoreEvidence(string(data)); err == nil {
		t.Fatal("version 1 cannot carry initialization consent")
	}
}
