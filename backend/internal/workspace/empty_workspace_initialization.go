package workspace

import (
	"context"
	"errors"
	"regexp"
	"time"
)

var workspaceInitializationAttempt = regexp.MustCompile(`^[a-f0-9]{32}$`)

var ErrWorkspaceInitializationHasData = errors.New("workspace initialization has business references")
var ErrWorkspaceInitializationIneligible = errors.New("workspace initialization is not eligible")

// These identities come from the verified browser session, never request JSON.
type WorkspaceInitializationIdentity struct {
	ResourceKey string
	Subject     string
	Username    string
}

type WorkspaceInitializationReceipt struct {
	AttemptID        string `json:"attemptId"`
	ConfirmedBy      string `json:"confirmedBy"`
	ConfirmedAt      string `json:"confirmedAt"`
	NoticeVersion    int    `json:"noticeVersion"`
	TargetPVCUID     string `json:"targetPvcUid"`
	InventoryDigest  string `json:"inventoryDigest,omitempty"`
	NavigationDigest string `json:"navigationDigest,omitempty"`
}

func (r *WorkspaceInitializationReceipt) valid() bool {
	if r == nil || !workspaceInitializationAttempt.MatchString(r.AttemptID) || r.ConfirmedBy == "" || r.TargetPVCUID == "" || r.NoticeVersion != 1 {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, r.ConfirmedAt); err != nil {
		return false
	}
	return r.InventoryDigest == "" && r.NavigationDigest == "" ||
		restoreDigestPattern.MatchString(r.InventoryDigest) && restoreDigestPattern.MatchString(r.NavigationDigest)
}

func (e RuntimeRestoreEvidence) InitializationComplete(attempt string) bool {
	if e.Version == 1 {
		return e.Initialization == nil
	}
	r := e.Initialization
	return e.Version == 2 && r.valid() && r.AttemptID == attempt && r.TargetPVCUID == e.TargetPVCUID &&
		e.Report != nil && r.NavigationDigest == e.Report.Digest && restoreDigestPattern.MatchString(r.InventoryDigest)
}

// Query only the caller's old navigation and business references. Counts in a
// migrated navigation export alone omit orphan rows, schedules and shared work.
func (s *Store) RequireEmptyWorkspaceReferences(ctx context.Context, who WorkspaceInitializationIdentity) error {
	if who.ResourceKey == "" || who.Subject == "" {
		return ErrWorkspaceInitializationIneligible
	}
	for _, table := range []string{"projects", "tasks", "archived_tasks", "task_objects", "personal_skills", "scheduled_tasks", "task_turn_queue", "integration_operations", "dingtalk_personal_task_bindings", "wecom_task_bindings"} {
		var found int
		if err := s.db.QueryRowContext(ctx, "SELECT CASE WHEN EXISTS(SELECT 1 FROM "+table+" WHERE owner IN (?,?,?)) THEN 1 ELSE 0 END", who.ResourceKey, who.Subject, who.Username).Scan(&found); err != nil {
			return err
		}
		if found != 0 {
			return ErrWorkspaceInitializationHasData
		}
	}
	var found int
	if err := s.db.QueryRowContext(ctx, `SELECT CASE WHEN EXISTS(SELECT 1 FROM shared_task_registry WHERE owner_resource_key=? OR owner_subject=? OR (owner_username=? AND owner_username<>'')) THEN 1 ELSE 0 END`, who.ResourceKey, who.Subject, who.Username).Scan(&found); err != nil {
		return err
	}
	if found != 0 {
		return ErrWorkspaceInitializationHasData
	}
	if err := s.db.QueryRowContext(ctx, `SELECT CASE WHEN EXISTS(SELECT 1 FROM active_task_runs WHERE actor_subject=? AND expires_at>?) THEN 1 ELSE 0 END`, who.Subject, time.Now().UTC().Format(time.RFC3339Nano)).Scan(&found); err != nil {
		return err
	}
	if found != 0 {
		return ErrWorkspaceInitializationHasData
	}
	// Do not treat membership in someone else's shared task as owned data.
	return nil
}

// Admit exactly the failed attempt shown in the confirmation, under the same
// engine lease as ordinary restore. No new attempt or target is substituted.
func (s *Store) BeginEmptyWorkspaceInitialization(ctx context.Context, name, attempt, holder string, who WorkspaceInitializationIdentity, now time.Time) error {
	life, err := s.RuntimeStorage(ctx, name)
	if err != nil {
		return err
	}
	if life.State != RuntimeStorageFailed || life.ErrorCode != "navigation_missing" || life.RestoreAttemptID != attempt {
		return ErrRestoreAttemptChanged
	}
	e, err := DecodeRuntimeRestoreEvidence(life.RestoreEvidence)
	if err != nil || e.Version != 1 || e.Initialization != nil || e.Report != nil || e.TargetPVCUID == "" ||
		e.TargetPVCUID != life.RestorePVCUID || e.ApprovedAt != "" || e.ApprovedDigest != "" || e.FilesDigest != "" {
		return ErrWorkspaceInitializationIneligible
	}
	if _, err = s.RuntimeRecoveryPoint(ctx, name); err != nil {
		return err
	}
	if err = s.RequireEmptyWorkspaceReferences(ctx, who); err != nil {
		return err
	}
	// Admission itself makes no initialization write. Persist the versioned
	// consent only after the running Runtime has passed capability/source checks.
	nowText := now.UTC().Format(time.RFC3339Nano)
	return requireRestoreWrite(s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET state='restoring',restore_started_at=?,error_code='',updated_at=? WHERE runtime_name=? AND state='restore_failed' AND error_code='navigation_missing' AND restore_attempt_id=? AND restore_evidence=?`+restoreLeaseClause(),
		nowText, nowText, name, attempt, life.RestoreEvidence, name+"/engine", holder, nowText))
}
