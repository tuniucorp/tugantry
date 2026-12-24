package workspace

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"tugantry/backend/internal/modelcatalog"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

var ErrProjectArchived = errors.New("project archived")
var ErrTaskRunActive = errors.New("task run already active")
var supportedModelIDs = func() map[string]bool {
	m := map[string]bool{"gpt-5.6-sol": true}
	for _, id := range modelcatalog.IDs() {
		m[id] = true
	}
	return m
}()
var supportedEngines = map[string]bool{"pi": true, "codex": true}

var DefaultModelID = modelcatalog.Default()

const OpenAICodexModelID = "gpt-6.2-astra"
const DefaultReasoningEffort = "high"

func ValidModelID(modelID string) bool { return supportedModelIDs[modelID] || IsOpenAIModel(modelID) }
func ValidAgentModel(engine, modelID string) bool {
	return ValidModelID(modelID) && (!IsOpenAIModel(modelID) || engine == "codex")
}
func ValidEngine(engine string) bool { return supportedEngines[engine] }
func ValidReasoningEffort(effort string) bool {
	return effort == "low" || effort == "medium" || effort == "high" || effort == "xhigh" || effort == "max"
}
func ValidReasoningEffortForEngine(engine, effort string) bool {
	return supportedEngines[engine] && effort == DefaultReasoningEffort
}
func reasoningEffortForModel(modelID string) string {
	if IsOpenAIModel(modelID) {
		return "medium"
	}
	if model, ok := modelcatalog.Lookup(modelID); ok {
		return model.DefaultEffort
	}
	return DefaultReasoningEffort
}
func defaultReasoningEffort(modelID, effort string) string {
	if ValidModelReasoning(modelID, effort) {
		return effort
	}
	return reasoningEffortForModel(modelID)
}

type Project struct {
	ID                 string `json:"id"`
	Key                string `json:"-"`
	Name               string `json:"name"`
	HasBBT2Repository  bool   `json:"hasBBT2Repository"`
	RepositoryProvider string `json:"repositoryProvider,omitempty"`
	Tasks              []Task `json:"tasks"`
}

type Task struct {
	ObjectType      string `json:"objectType,omitempty"`
	ObjectID        string `json:"objectId,omitempty"`
	ID              string `json:"id"`
	Key             string `json:"-"`
	ProjectID       string `json:"projectId"`
	ProjectKey      string `json:"-"`
	Name            string `json:"name"`
	Engine          string `json:"engine"`
	ModelID         string `json:"modelId"`
	ReasoningEffort string `json:"reasoningEffort"`
	CreatedAt       string `json:"createdAt"`
	Shared          bool   `json:"shared,omitempty"`
	DingTalkBound   bool   `json:"dingTalkBound,omitempty"`
	WeComBound      bool   `json:"weComBound,omitempty"`
}

type DirectoryUser struct {
	Subject     string `json:"-"`
	ResourceKey string `json:"-"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email,omitempty"`
}

type TaskMember struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	SharedAt    string `json:"sharedAt"`
}

type SharedTask struct {
	Task
	OwnerSubject     string `json:"-"`
	OwnerResourceKey string `json:"-"`
	OwnerUsername    string `json:"ownerUsername"`
	OwnerDisplayName string `json:"ownerDisplayName"`
	ProjectName      string `json:"projectName"`
	SharedAt         string `json:"sharedAt"`
	MembershipID     string `json:"-"`
}

type SharedTaskUpdate struct {
	TaskID          string `json:"taskId"`
	Version         int64  `json:"version"`
	Engine          string `json:"engine"`
	ModelID         string `json:"modelId"`
	ReasoningEffort string `json:"reasoningEffort"`
}

type ActiveTaskRun struct {
	TaskID       string `json:"-"`
	RunID        string `json:"runId"`
	ActorSubject string `json:"-"`
	StartedAt    string `json:"startedAt"`
}

type ScheduledTask struct {
	ID                  string `json:"id"`
	Owner               string `json:"-"`
	ActorUsername       string `json:"-"`
	ProjectID           string `json:"projectId"`
	TaskID              string `json:"taskId"`
	ProjectNameSnapshot string `json:"-"`
	TaskNameSnapshot    string `json:"-"`
	Name                string `json:"name"`
	Prompt              string `json:"prompt"`
	ScheduleType        string `json:"scheduleType"`
	Cron                string `json:"cron"`
	RunAt               string `json:"runAt,omitempty"`
	Timezone            string `json:"timezone"`
	Status              string `json:"status"`
	OverlapPolicy       string `json:"overlapPolicy"`
	NextRunAt           string `json:"nextRunAt,omitempty"`
	CreatedAt           string `json:"createdAt"`
	UpdatedAt           string `json:"updatedAt"`
	LeaseOwner          string `json:"-"`
}

type ScheduledTaskRun struct {
	ID           string `json:"id"`
	ScheduleID   string `json:"scheduleId"`
	ScheduledFor string `json:"scheduledFor"`
	Status       string `json:"status"`
	ErrorCode    string `json:"errorCode,omitempty"`
	StartedAt    string `json:"startedAt,omitempty"`
	FinishedAt   string `json:"finishedAt,omitempty"`
}

// RuntimeStorageLifecycle is the durable source of truth for an employee
// workspace volume. Kubernetes objects are reconciled from this state; they
// must never be treated as proof that an archived workspace is empty.
type RuntimeStorageLifecycle struct {
	RestoreAttemptID  string
	RestoreStartedAt  string
	RestorePVCUID     string
	RestoreEvidence   string
	RuntimeName       string
	State             string
	Engine            string
	MountGeneration   int64
	MountedAt         string
	DetachedAt        string
	LastSnapshotCheck string
	ArchiveSnapshotID string
	PVCUID            string
	PVName            string
	StorageClass      string
	VolumeSizeBytes   int64
	ArchivedAt        string
	RestoredAt        string
	ErrorCode         string
	UpdatedAt         string
}

type RuntimeVolumeSnapshot struct {
	ID              string
	RuntimeName     string
	MountGeneration int64
	Kind            string
	SnapshotName    string
	SourcePVCUID    string
	ReadyAt         string
	RestoreSize     int64
	RetentionUntil  string
	Pinned          bool
	State           string
	ErrorCode       string
	CreatedAt       string
	UpdatedAt       string
}

type ScheduledTaskOverview struct {
	ScheduledTask
	ProjectName   string `json:"projectName"`
	TaskName      string `json:"taskName"`
	LastRunStatus string `json:"lastRunStatus,omitempty"`
	LastRunAt     string `json:"lastRunAt,omitempty"`
	LastErrorCode string `json:"lastErrorCode,omitempty"`
}

type TaskTurnQueueItem struct {
	ID               string   `json:"id"`
	TaskID           string   `json:"taskId"`
	Owner            string   `json:"-"`
	ActorResource    string   `json:"-"`
	ActorSubject     string   `json:"-"`
	ActorUsername    string   `json:"actorUsername,omitempty"`
	ExecutionProfile string   `json:"-"`
	Source           string   `json:"source"`
	ScheduleRunID    string   `json:"-"`
	Message          string   `json:"text"`
	AttachmentIDs    []string `json:"attachmentIds,omitempty"`
	Status           string   `json:"status"`
	ErrorCode        string   `json:"errorCode,omitempty"`
	QueuedAt         string   `json:"queuedAt"`
	StartedAt        string   `json:"startedAt,omitempty"`
	FinishedAt       string   `json:"finishedAt,omitempty"`
	LeaseOwner       string   `json:"-"`
	SortKey          string   `json:"-"`
}

type TaskWakeupTimer struct {
	ID            string `json:"id"`
	TaskID        string `json:"taskId"`
	Owner         string `json:"-"`
	ActorUsername string `json:"actorUsername,omitempty"`
	Prompt        string `json:"prompt"`
	CancelOnEvent string `json:"cancelOnEvent"`
	FireAt        string `json:"fireAt"`
	Status        string `json:"status"`
	ErrorCode     string `json:"errorCode,omitempty"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
	FiredAt       string `json:"firedAt,omitempty"`
	LeaseOwner    string `json:"-"`
}

type DingTalkTaskBinding struct {
	TaskID             string `json:"taskId"`
	OpenConversationID string `json:"openConversationId"`
	ConversationTitle  string `json:"conversationTitle"`
	CreatedAt          string `json:"createdAt"`
}

type WeComIdentity struct {
	Owner          string `json:"-"`
	CorpID         string `json:"-"`
	UserLookup     string `json:"-"`
	UserCiphertext string `json:"-"`
	ChatCiphertext string `json:"-"`
	DisplayName    string `json:"displayName,omitempty"`
	VerifiedAt     string `json:"verifiedAt"`
}

type WeComTaskBinding struct {
	Owner     string `json:"-"`
	TaskID    string `json:"taskId"`
	TaskName  string `json:"taskName"`
	CreatedAt string `json:"createdAt"`
}

type WeComPairingCode struct {
	CodeHash  string
	Owner     string
	SessionID string
	ExpiresAt string
}

type DingTalkIdentity struct {
	Owner           string `json:"-"`
	CorpID          string `json:"-"`
	StaffLookup     string `json:"-"`
	StaffCiphertext string `json:"-"`
	DisplayName     string `json:"displayName,omitempty"`
	VerifiedAt      string `json:"verifiedAt"`
}

type DingTalkPersonalTaskBinding struct {
	Owner     string `json:"-"`
	TaskID    string `json:"taskId"`
	TaskName  string `json:"taskName"`
	CreatedAt string `json:"createdAt"`
}

type DingTalkPairingCode struct {
	CodeHash  string
	Owner     string
	SessionID string
	ExpiresAt string
}

type ArchivedTask struct {
	Task
	ProjectName     string `json:"projectName"`
	ArchivedAt      string `json:"archivedAt"`
	ProjectArchived bool   `json:"projectArchived"`
}

type ArchivedProject struct {
	Project
	ArchivedAt string `json:"archivedAt"`
}

type NavigationTask struct {
	ObjectType      string `json:"objectType,omitempty"`
	ObjectID        string `json:"objectId,omitempty"`
	ID              string `json:"id"`
	Key             string `json:"key"`
	ProjectID       string `json:"projectId"`
	ProjectKey      string `json:"projectKey,omitempty"`
	Name            string `json:"name"`
	Engine          string `json:"engine,omitempty"`
	ModelID         string `json:"modelId,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	CreatedAt       string `json:"createdAt"`
	ArchivedAt      string `json:"archivedAt,omitempty"`
}

type NavigationProject struct {
	ID        string           `json:"id"`
	Key       string           `json:"key"`
	Name      string           `json:"name"`
	CreatedAt string           `json:"createdAt"`
	Tasks     []NavigationTask `json:"tasks"`
}

type NavigationSnapshot struct {
	Version       int                 `json:"version"`
	Projects      []NavigationProject `json:"projects"`
	ArchivedTasks []NavigationTask    `json:"archivedTasks"`
}

type Navigator interface {
	List(context.Context, string) ([]Project, error)
	CreateProject(context.Context, string, string) (Project, error)
	CreateTask(context.Context, string, string, string) (Task, error)
	RenameProject(context.Context, string, string, string) (Project, error)
	RenameTask(context.Context, string, string, string) (Task, error)
	ResolveProject(context.Context, string, string) (Project, error)
	ResolveTask(context.Context, string, string) (Task, error)
	ListArchived(context.Context, string) ([]ArchivedTask, error)
	ListArchivedProjects(context.Context, string) ([]ArchivedProject, error)
	ResolveArchivedProject(context.Context, string, string) (ArchivedProject, error)
	ResolveArchivedTask(context.Context, string, string) (ArchivedTask, error)
	ArchiveNavigationProject(context.Context, string, string) (ArchivedProject, error)
	RestoreNavigationProject(context.Context, string, string) (Project, error)
	DeleteArchivedProject(context.Context, string, string) error
	ArchiveNavigationTask(context.Context, string, string) (ArchivedTask, error)
	RestoreNavigationTask(context.Context, string, string) (Task, error)
	DeleteArchivedTask(context.Context, string, string) error
}

type EngineTaskCreator interface {
	CreateTaskWithEngine(context.Context, string, string, string, string) (Task, error)
}

type EngineProjectCreator interface {
	CreateProjectWithEngine(context.Context, string, string, string) (Project, error)
}

type RuntimeTaskCreator interface {
	CreateTaskWithRuntime(context.Context, string, string, string, string, string) (Task, error)
}

type RuntimeProjectCreator interface {
	CreateProjectWithRuntime(context.Context, string, string, string, string) (Project, error)
}

type TaskModelUpdater interface {
	SetTaskModel(context.Context, string, string, string) (Task, error)
}

type TaskReasoningUpdater interface {
	SetTaskReasoning(context.Context, string, string, string) (Task, error)
}

type NavigationMigrator interface {
	MigrateNavigation(context.Context, string, NavigationSnapshot) error
}

const postgresMaxOpenConnections = 20

type Store struct {
	modelsMu            sync.RWMutex
	companyDefaultModel string
	configuredModels    map[string]bool
	attachmentMu        sync.Mutex
	attachmentSlots     chan struct{}
	db                  *portableDB
	queueEvents         *taskTurnQueueEventHub
	sharedCancelEvents  *taskTurnQueueEventHub
	queueListenerStop   context.CancelFunc
	queueListenerDone   chan struct{}
	queueListenerDSN    string
	closeOnce           sync.Once
}

func Open(dataSource string) (*Store, error) {
	if strings.HasPrefix(dataSource, "postgres://") || strings.HasPrefix(dataSource, "postgresql://") {
		return openPostgres(dataSource)
	}
	return openSQLite(dataSource)
}

func openSQLite(path string) (*Store, error) {
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db := &portableDB{DB: raw, dialect: dialectSQLite}
	db.SetMaxOpenConns(1)
	for _, statement := range schemaStatements(dialectSQLite) {
		if _, err = db.Exec(statement); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err = migrateDetachedTaskTurnQueueSQLite(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate detached task turn queue: %w", err)
	}
	if err = migrateDetachedScheduledTasksSQLite(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate detached scheduled tasks: %w", err)
	}
	if err = ensureColumn(db, "scheduled_tasks", "project_name", `ALTER TABLE scheduled_tasks ADD COLUMN project_name TEXT NOT NULL DEFAULT ''`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "scheduled_tasks", "task_name", `ALTER TABLE scheduled_tasks ADD COLUMN task_name TEXT NOT NULL DEFAULT ''`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "scheduled_tasks", "schedule_type", `ALTER TABLE scheduled_tasks ADD COLUMN schedule_type TEXT NOT NULL DEFAULT 'cron'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "scheduled_tasks", "run_at", `ALTER TABLE scheduled_tasks ADD COLUMN run_at TEXT NOT NULL DEFAULT ''`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec(`UPDATE scheduled_tasks SET project_name=COALESCE((SELECT p.name FROM projects p WHERE p.id=scheduled_tasks.project_id AND p.owner=scheduled_tasks.owner),'') WHERE project_name=''`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec(`UPDATE scheduled_tasks SET task_name=COALESCE((SELECT t.name FROM tasks t WHERE t.id=scheduled_tasks.task_id AND t.owner=scheduled_tasks.owner),'') WHERE task_name=''`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "task_turn_queue", "sort_key", `ALTER TABLE task_turn_queue ADD COLUMN sort_key TEXT NOT NULL DEFAULT ''`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "automation_tokens", "scopes_json", `ALTER TABLE automation_tokens ADD COLUMN scopes_json TEXT NOT NULL DEFAULT '["runtime:read","runtime:warm","workspace:read","workspace:write","turn:execute","artifact:read","attachment:write","confirmation:read","confirmation:decide","collaboration:read"]'`); err != nil {
		db.Close()
		return nil, err
	}
	for _, column := range []string{"restore_attempt_id", "restore_started_at", "restore_pvc_uid", "restore_evidence"} {
		if err = ensureColumn(db, "runtime_storage_lifecycle", column, "ALTER TABLE runtime_storage_lifecycle ADD COLUMN "+column+" TEXT NOT NULL DEFAULT ''"); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err = ensureColumn(db, "projects", "archived_at", `ALTER TABLE projects ADD COLUMN archived_at TEXT`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "archived_tasks", "archived_by_project", `ALTER TABLE archived_tasks ADD COLUMN archived_by_project INTEGER NOT NULL DEFAULT 0`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "tasks", "engine", `ALTER TABLE tasks ADD COLUMN engine TEXT NOT NULL DEFAULT 'pi'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "archived_tasks", "engine", `ALTER TABLE archived_tasks ADD COLUMN engine TEXT NOT NULL DEFAULT 'pi'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "tasks", "model_id", `ALTER TABLE tasks ADD COLUMN model_id TEXT NOT NULL DEFAULT 'deepseek-flash'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "archived_tasks", "model_id", `ALTER TABLE archived_tasks ADD COLUMN model_id TEXT NOT NULL DEFAULT 'deepseek-flash'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "tasks", "reasoning_effort", `ALTER TABLE tasks ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT 'high'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "archived_tasks", "reasoning_effort", `ALTER TABLE archived_tasks ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT 'high'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "user_settings", "default_model_id", `ALTER TABLE user_settings ADD COLUMN default_model_id TEXT NOT NULL DEFAULT 'deepseek-flash'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "user_settings", "default_reasoning_effort", `ALTER TABLE user_settings ADD COLUMN default_reasoning_effort TEXT NOT NULL DEFAULT 'medium'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "shared_task_registry", "turn_version", `ALTER TABLE shared_task_registry ADD COLUMN turn_version INTEGER NOT NULL DEFAULT 0`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "shared_task_registry", "reasoning_effort", `ALTER TABLE shared_task_registry ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT 'high'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = migrateFixedReasoningEffort(db); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "task_members", "invitation_source", `ALTER TABLE task_members ADD COLUMN invitation_source TEXT NOT NULL DEFAULT 'manual'`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "task_members", "source_key", `ALTER TABLE task_members ADD COLUMN source_key TEXT NOT NULL DEFAULT ''`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "integration_operations", "prepared_run_id", `ALTER TABLE integration_operations ADD COLUMN prepared_run_id TEXT NOT NULL DEFAULT ''`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "wecom_identities", "chat_ciphertext", `ALTER TABLE wecom_identities ADD COLUMN chat_ciphertext TEXT NOT NULL DEFAULT ''`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureColumn(db, "connectors", "heartbeat_at", `ALTER TABLE connectors ADD COLUMN heartbeat_at TEXT`); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureProjectKeys(db); err != nil {
		db.Close()
		return nil, err
	}
	if err = ensureTaskKeys(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, queueEvents: newTaskTurnQueueEventHub(), sharedCancelEvents: newTaskTurnQueueEventHub()}, nil
}

func openPostgres(dataSource string) (*Store, error) {
	raw, err := sql.Open("pgx", dataSource)
	if err != nil {
		return nil, err
	}
	db := &portableDB{DB: raw, dialect: dialectPostgres}
	db.SetMaxOpenConns(postgresMaxOpenConnections)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect PostgreSQL: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		db.Close()
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(718296105)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("lock PostgreSQL schema migration: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workspace_schema_migrations (id TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, applied_at TEXT NOT NULL)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("prepare PostgreSQL schema migration table: %w", err)
	}
	wantFingerprint := postgresSchemaFingerprint()
	var currentFingerprint string
	fingerprintErr := tx.QueryRowContext(ctx, `SELECT fingerprint FROM workspace_schema_migrations WHERE id='main'`).Scan(&currentFingerprint)
	if fingerprintErr != nil && !errors.Is(fingerprintErr, sql.ErrNoRows) {
		db.Close()
		return nil, fmt.Errorf("read PostgreSQL schema migration state: %w", fingerprintErr)
	}
	if currentFingerprint != wantFingerprint {
		for _, statement := range schemaStatements(dialectPostgres) {
			if _, err = tx.ExecContext(ctx, statement); err != nil {
				db.Close()
				return nil, fmt.Errorf("migrate PostgreSQL schema: %w", err)
			}
		}
		for _, statement := range taskTurnQueueNotificationSchema() {
			if _, err = tx.ExecContext(ctx, statement); err != nil {
				db.Close()
				return nil, fmt.Errorf("migrate task queue notifications: %w", err)
			}
		}
		for _, statement := range sharedRunCancelNotificationSchema() {
			if _, err = tx.ExecContext(ctx, statement); err != nil {
				db.Close()
				return nil, fmt.Errorf("migrate shared run cancel notifications: %w", err)
			}
		}
		if _, err = tx.ExecContext(ctx, `ALTER TABLE task_turn_queue DROP CONSTRAINT IF EXISTS task_turn_queue_task_id_fkey`); err != nil {
			db.Close()
			return nil, fmt.Errorf("detach task turn queue from legacy navigation: %w", err)
		}
		if _, err = tx.ExecContext(ctx, `ALTER TABLE scheduled_tasks DROP CONSTRAINT IF EXISTS scheduled_tasks_task_id_fkey`); err != nil {
			db.Close()
			return nil, fmt.Errorf("detach scheduled tasks from legacy navigation: %w", err)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE scheduled_tasks s SET project_name=p.name FROM projects p WHERE s.project_name='' AND p.id=s.project_id AND p.owner=s.owner`); err != nil {
			db.Close()
			return nil, fmt.Errorf("backfill scheduled task project names: %w", err)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE scheduled_tasks s SET task_name=t.name FROM tasks t WHERE s.task_name='' AND t.id=s.task_id AND t.owner=s.owner`); err != nil {
			db.Close()
			return nil, fmt.Errorf("backfill scheduled task names: %w", err)
		}
		if err = migrateFixedReasoningEffort(tx); err != nil {
			db.Close()
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO workspace_schema_migrations(id,fingerprint,applied_at) VALUES('main',$1,$2)
			ON CONFLICT(id) DO UPDATE SET fingerprint=excluded.fingerprint,applied_at=excluded.applied_at`, wantFingerprint, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			db.Close()
			return nil, fmt.Errorf("record PostgreSQL schema migration state: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		db.Close()
		return nil, err
	}
	listenerCtx, stopListener := context.WithCancel(context.Background())
	listener, err := connectTaskTurnQueueListener(listenerCtx, dataSource)
	if err != nil {
		stopListener()
		db.Close()
		return nil, fmt.Errorf("connect task queue event listener: %w", err)
	}
	store := &Store{
		attachmentSlots:    make(chan struct{}, postgresMaxOpenConnections/2),
		db:                 db,
		queueEvents:        newTaskTurnQueueEventHub(),
		sharedCancelEvents: newTaskTurnQueueEventHub(),
		queueListenerStop:  stopListener,
		queueListenerDone:  make(chan struct{}),
		queueListenerDSN:   dataSource,
	}
	go store.listenTaskTurnQueueEvents(listenerCtx, listener)
	return store, nil
}

type sqlExecer interface {
	Exec(string, ...any) (sql.Result, error)
}

func sqlQuotedIdentifiers(values []string) string {
	seen := make(map[string]struct{}, len(values))
	sorted := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		sorted = append(sorted, value)
	}
	sort.Strings(sorted)
	quoted := make([]string, 0, len(sorted))
	for _, value := range sorted {
		quoted = append(quoted, "'"+strings.ReplaceAll(value, "'", "''")+"'")
	}
	return strings.Join(quoted, ",")
}

func openAIModelSQLList() string {
	ids := make([]string, 0, len(OpenAIModels))
	for id := range OpenAIModels {
		ids = append(ids, id)
	}
	return sqlQuotedIdentifiers(ids)
}

func allowedModelSQLList() string {
	ids := make([]string, 0, len(OpenAIModels)+len(modelcatalog.IDs())+1)
	ids = append(ids, DefaultModelID)
	ids = append(ids, modelcatalog.IDs()...)
	for id := range OpenAIModels {
		ids = append(ids, id)
	}
	return sqlQuotedIdentifiers(ids)
}

func allowedOpenAIReasoningSQLList() string {
	efforts := []string{}
	for _, allowed := range OpenAIModels {
		efforts = append(efforts, allowed...)
	}
	return sqlQuotedIdentifiers(efforts)
}

func fixedReasoningMigrationStatements() []string {
	openAI := openAIModelSQLList()
	openAIEfforts := allowedOpenAIReasoningSQLList()
	defaultEffort := "'" + strings.ReplaceAll(DefaultReasoningEffort, "'", "''") + "'"
	return []string{
		fmt.Sprintf("UPDATE tasks SET reasoning_effort='medium' WHERE model_id IN (%s) AND reasoning_effort NOT IN (%s)", openAI, openAIEfforts),
		fmt.Sprintf("UPDATE tasks SET reasoning_effort=%s WHERE model_id NOT IN (%s) AND reasoning_effort<>%s", defaultEffort, openAI, defaultEffort),
		fmt.Sprintf("UPDATE archived_tasks SET reasoning_effort='medium' WHERE model_id IN (%s) AND reasoning_effort NOT IN (%s)", openAI, openAIEfforts),
		fmt.Sprintf("UPDATE archived_tasks SET reasoning_effort=%s WHERE model_id NOT IN (%s) AND reasoning_effort<>%s", defaultEffort, openAI, defaultEffort),
		fmt.Sprintf("UPDATE shared_task_registry SET reasoning_effort='medium' WHERE model_id IN (%s) AND reasoning_effort NOT IN (%s)", openAI, openAIEfforts),
		fmt.Sprintf("UPDATE shared_task_registry SET reasoning_effort=%s WHERE model_id NOT IN (%s) AND reasoning_effort<>%s", defaultEffort, openAI, defaultEffort),
	}
}

func postgresSchemaFingerprint() string {
	h := sha256.New()
	write := func(items ...string) {
		for _, item := range items {
			_, _ = h.Write([]byte(item))
			_, _ = h.Write([]byte{'\x00'})
		}
	}
	write(schemaStatements(dialectPostgres)...)
	write(taskTurnQueueNotificationSchema()...)
	write(sharedRunCancelNotificationSchema()...)
	write(fixedReasoningMigrationStatements()...)
	return hex.EncodeToString(h.Sum(nil))
}

func migrateFixedReasoningEffort(db sqlExecer) error {
	for _, statement := range fixedReasoningMigrationStatements() {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("migrate fixed reasoning effort: %w", err)
		}
	}
	return nil
}

func schemaStatements(dialect databaseDialect) []string {
	directoryUsers := `CREATE TABLE IF NOT EXISTS directory_users (subject TEXT PRIMARY KEY, resource_key TEXT NOT NULL UNIQUE, username TEXT NOT NULL COLLATE NOCASE UNIQUE, display_name TEXT NOT NULL, email TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL)`
	resultBodyType := "BLOB"
	prefix := []string{`PRAGMA journal_mode=WAL`, `PRAGMA foreign_keys=ON`}
	if dialect == dialectPostgres {
		directoryUsers = `CREATE TABLE IF NOT EXISTS directory_users (subject TEXT PRIMARY KEY, resource_key TEXT NOT NULL UNIQUE, username TEXT NOT NULL, display_name TEXT NOT NULL, email TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL)`
		resultBodyType = "BYTEA"
		prefix = nil
	}
	statements := []string{
		`CREATE TABLE IF NOT EXISTS capability_daily_usage (owner TEXT NOT NULL, capability TEXT NOT NULL, usage_day TEXT NOT NULL, used INTEGER NOT NULL CHECK(used >= 0), updated_at TEXT NOT NULL, PRIMARY KEY(owner,capability,usage_day))`,
		`CREATE TABLE IF NOT EXISTS qichacha_usage (id TEXT PRIMARY KEY, owner TEXT NOT NULL, service TEXT NOT NULL, tool TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN ('unknown','succeeded','failed','rejected')), unit_milli_cny BIGINT, pricing_version TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS qichacha_usage_owner_created_idx ON qichacha_usage(owner,created_at)`,
		`CREATE TABLE IF NOT EXISTS projects (id TEXT PRIMARY KEY, project_key TEXT NOT NULL, owner TEXT NOT NULL, name TEXT NOT NULL, created_at TEXT NOT NULL, archived_at TEXT)`,
		`CREATE INDEX IF NOT EXISTS projects_owner_idx ON projects(owner, created_at)`,
		`CREATE TABLE IF NOT EXISTS tasks (id TEXT PRIMARY KEY, task_key TEXT NOT NULL, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, owner TEXT NOT NULL, name TEXT NOT NULL, engine TEXT NOT NULL DEFAULT 'pi', model_id TEXT NOT NULL DEFAULT 'deepseek-flash', reasoning_effort TEXT NOT NULL DEFAULT 'high', created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS tasks_owner_project_idx ON tasks(owner, project_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS archived_tasks (id TEXT PRIMARY KEY, task_key TEXT NOT NULL, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, owner TEXT NOT NULL, name TEXT NOT NULL, engine TEXT NOT NULL DEFAULT 'pi', model_id TEXT NOT NULL DEFAULT 'deepseek-flash', reasoning_effort TEXT NOT NULL DEFAULT 'high', created_at TEXT NOT NULL, archived_at TEXT NOT NULL, archived_by_project INTEGER NOT NULL DEFAULT 0)`,
		`CREATE INDEX IF NOT EXISTS archived_tasks_owner_idx ON archived_tasks(owner, archived_at)`,
		`CREATE TABLE IF NOT EXISTS user_settings (owner TEXT PRIMARY KEY, agent_engine TEXT NOT NULL DEFAULT 'pi' CHECK(agent_engine IN ('pi','codex')), default_model_id TEXT NOT NULL DEFAULT 'deepseek-flash', default_reasoning_effort TEXT NOT NULL DEFAULT 'medium', updated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS user_skill_settings (owner TEXT NOT NULL, skill_id TEXT NOT NULL, enabled INTEGER NOT NULL CHECK(enabled IN (0,1)), updated_at TEXT NOT NULL, PRIMARY KEY(owner,skill_id))`,
		`CREATE TABLE IF NOT EXISTS task_objects (owner TEXT NOT NULL, task_id TEXT NOT NULL, object_type TEXT NOT NULL, object_id TEXT NOT NULL, PRIMARY KEY(owner,task_id))`,
		`CREATE TABLE IF NOT EXISTS personal_skills (owner TEXT NOT NULL, skill_id TEXT NOT NULL, name TEXT NOT NULL, description TEXT NOT NULL, relative_path TEXT NOT NULL, content_hash TEXT NOT NULL, revision INTEGER NOT NULL, present INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY(owner,skill_id))`,
		`CREATE TABLE IF NOT EXISTS automation_tokens (id TEXT PRIMARY KEY, token_hash TEXT NOT NULL UNIQUE, subject TEXT NOT NULL, resource_key TEXT NOT NULL, username TEXT NOT NULL, display_name TEXT NOT NULL, email TEXT NOT NULL DEFAULT '', issuer TEXT NOT NULL DEFAULT '', roles_json TEXT NOT NULL DEFAULT '[]', scopes_json TEXT NOT NULL DEFAULT '["runtime:read","runtime:warm","workspace:read","workspace:write","turn:execute","artifact:read","attachment:write","confirmation:read","confirmation:decide","collaboration:read"]', name TEXT NOT NULL, created_at TEXT NOT NULL, expires_at TEXT NOT NULL, last_used_at TEXT, revoked_at TEXT)`,
		`CREATE INDEX IF NOT EXISTS automation_tokens_subject_idx ON automation_tokens(subject,revoked_at,created_at)`,
		`CREATE TABLE IF NOT EXISTS automation_api_audit (id TEXT PRIMARY KEY, token_id TEXT NOT NULL, subject TEXT NOT NULL, method TEXT NOT NULL, route TEXT NOT NULL, status INTEGER NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS automation_api_audit_subject_created_idx ON automation_api_audit(subject,created_at)`,
		`CREATE TABLE IF NOT EXISTS automation_idempotency (subject TEXT NOT NULL, route TEXT NOT NULL, idempotency_key TEXT NOT NULL, request_hash TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN ('pending','completed')), response_status INTEGER NOT NULL DEFAULT 0, response_content_type TEXT NOT NULL DEFAULT '', response_body TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, expires_at TEXT NOT NULL, PRIMARY KEY(subject,route,idempotency_key))`,
		`CREATE INDEX IF NOT EXISTS automation_idempotency_expires_idx ON automation_idempotency(expires_at)`,
		directoryUsers,
		`CREATE UNIQUE INDEX IF NOT EXISTS directory_users_username_ci_idx ON directory_users(LOWER(username))`,
		`CREATE TABLE IF NOT EXISTS builtin_users (username TEXT PRIMARY KEY, display_name TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '', role TEXT NOT NULL DEFAULT 'member' CHECK(role IN ('admin','member')), password_hash TEXT NOT NULL, disabled INTEGER NOT NULL DEFAULT 0 CHECK(disabled IN (0,1)), created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS shared_task_registry (task_id TEXT PRIMARY KEY, owner_subject TEXT NOT NULL, owner_resource_key TEXT NOT NULL, owner_username TEXT NOT NULL, owner_display_name TEXT NOT NULL, project_id TEXT NOT NULL, project_key TEXT NOT NULL, project_name TEXT NOT NULL, task_key TEXT NOT NULL, task_name TEXT NOT NULL, engine TEXT NOT NULL, model_id TEXT NOT NULL, reasoning_effort TEXT NOT NULL DEFAULT 'high', task_created_at TEXT NOT NULL, turn_version INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS shared_task_registry_owner_idx ON shared_task_registry(owner_subject, updated_at)`,
		`CREATE TABLE IF NOT EXISTS task_members (id TEXT PRIMARY KEY, task_id TEXT NOT NULL REFERENCES shared_task_registry(task_id) ON DELETE CASCADE, member_subject TEXT NOT NULL, invited_by_subject TEXT NOT NULL, created_at TEXT NOT NULL, revoked_at TEXT, invitation_source TEXT NOT NULL DEFAULT 'manual', source_key TEXT NOT NULL DEFAULT '')`,
		`CREATE UNIQUE INDEX IF NOT EXISTS task_members_active_idx ON task_members(task_id, member_subject) WHERE revoked_at IS NULL`,
		`CREATE INDEX IF NOT EXISTS task_members_member_idx ON task_members(member_subject, revoked_at, created_at)`,
		`CREATE TABLE IF NOT EXISTS dingtalk_task_bindings (task_id TEXT PRIMARY KEY REFERENCES shared_task_registry(task_id) ON DELETE CASCADE, open_conversation_id TEXT NOT NULL UNIQUE, conversation_title TEXT NOT NULL DEFAULT '', bound_by_subject TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS dingtalk_message_receipts (message_id TEXT PRIMARY KEY, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS dingtalk_binding_audit (id TEXT PRIMARY KEY, task_id TEXT NOT NULL, owner_subject TEXT NOT NULL, action TEXT NOT NULL, open_conversation_id TEXT NOT NULL DEFAULT '', conversation_title TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS dingtalk_binding_audit_task_idx ON dingtalk_binding_audit(task_id,created_at)`,
		`CREATE TABLE IF NOT EXISTS dingtalk_pairing_codes (code_hash TEXT PRIMARY KEY, owner TEXT NOT NULL UNIQUE, session_id TEXT NOT NULL, expires_at TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS dingtalk_pairing_codes_expiry_idx ON dingtalk_pairing_codes(expires_at)`,
		`CREATE TABLE IF NOT EXISTS dingtalk_pairing_attempts (sender_lookup TEXT PRIMARY KEY, window_started_at TEXT NOT NULL, attempt_count INTEGER NOT NULL, blocked_until TEXT NOT NULL DEFAULT '')`,
		`CREATE INDEX IF NOT EXISTS dingtalk_pairing_attempts_blocked_idx ON dingtalk_pairing_attempts(blocked_until)`,
		`CREATE TABLE IF NOT EXISTS dingtalk_identities (owner TEXT PRIMARY KEY, corp_id TEXT NOT NULL, staff_lookup TEXT NOT NULL UNIQUE, staff_ciphertext TEXT NOT NULL, display_name TEXT NOT NULL DEFAULT '', verified_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS dingtalk_personal_task_bindings (owner TEXT PRIMARY KEY REFERENCES dingtalk_identities(owner) ON DELETE CASCADE, task_id TEXT NOT NULL UNIQUE REFERENCES shared_task_registry(task_id) ON DELETE CASCADE, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS dingtalk_personal_binding_audit (id TEXT PRIMARY KEY, owner TEXT NOT NULL, task_id TEXT NOT NULL DEFAULT '', action TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS wecom_pairing_codes (code_hash TEXT PRIMARY KEY, owner TEXT NOT NULL UNIQUE, session_id TEXT NOT NULL, expires_at TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS wecom_pairing_codes_expiry_idx ON wecom_pairing_codes(expires_at)`,
		`CREATE TABLE IF NOT EXISTS wecom_pairing_attempts (sender_lookup TEXT PRIMARY KEY, window_started_at TEXT NOT NULL, attempt_count INTEGER NOT NULL, blocked_until TEXT NOT NULL DEFAULT '')`,
		`CREATE INDEX IF NOT EXISTS wecom_pairing_attempts_blocked_idx ON wecom_pairing_attempts(blocked_until)`,
		`CREATE TABLE IF NOT EXISTS wecom_identities (owner TEXT PRIMARY KEY, corp_id TEXT NOT NULL, user_lookup TEXT NOT NULL UNIQUE, user_ciphertext TEXT NOT NULL, chat_ciphertext TEXT NOT NULL DEFAULT '', display_name TEXT NOT NULL DEFAULT '', verified_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS wecom_task_bindings (owner TEXT PRIMARY KEY REFERENCES wecom_identities(owner) ON DELETE CASCADE, task_id TEXT NOT NULL UNIQUE REFERENCES shared_task_registry(task_id) ON DELETE CASCADE, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS wecom_message_receipts (message_id TEXT PRIMARY KEY, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS wecom_binding_audit (id TEXT PRIMARY KEY, owner TEXT NOT NULL, task_id TEXT NOT NULL DEFAULT '', action TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS dreamina_requests (id TEXT PRIMARY KEY, owner TEXT NOT NULL, idempotency_key TEXT NOT NULL, action TEXT NOT NULL, payload_hash TEXT NOT NULL, summary TEXT NOT NULL, status TEXT NOT NULL, result_body ` + resultBodyType + `, submit_id TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, confirmed_at TEXT)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS dreamina_requests_owner_idempotency_idx ON dreamina_requests(owner, idempotency_key)`,
		`CREATE INDEX IF NOT EXISTS dreamina_requests_owner_status_idx ON dreamina_requests(owner, status, created_at)`,
		`CREATE TABLE IF NOT EXISTS dreamina_audit (id TEXT PRIMARY KEY, request_id TEXT NOT NULL, owner TEXT NOT NULL, event TEXT NOT NULL, detail TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS dreamina_audit_owner_created_idx ON dreamina_audit(owner, created_at)`,
		`CREATE TABLE IF NOT EXISTS skill_usage (run_key TEXT NOT NULL, skill_id TEXT NOT NULL, used_at TEXT NOT NULL, PRIMARY KEY(run_key,skill_id))`,
		`CREATE INDEX IF NOT EXISTS skill_usage_recent_idx ON skill_usage(used_at,skill_id)`,
		`CREATE TABLE IF NOT EXISTS integration_authorizations (owner TEXT NOT NULL, provider TEXT NOT NULL, external_identity TEXT NOT NULL, secret_reference TEXT NOT NULL, credential_version TEXT NOT NULL, status TEXT NOT NULL, verified_at TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY(owner,provider))`,
		`CREATE TABLE IF NOT EXISTS integration_operations (id TEXT PRIMARY KEY, owner TEXT NOT NULL, actor_username TEXT NOT NULL, task_id TEXT NOT NULL, project_id TEXT NOT NULL, prepared_run_id TEXT NOT NULL, provider TEXT NOT NULL, operation TEXT NOT NULL, risk TEXT NOT NULL, input_digest TEXT NOT NULL, payload_json TEXT NOT NULL, sanitized_preview TEXT NOT NULL, credential_version TEXT NOT NULL, confirmation_key TEXT NOT NULL, status TEXT NOT NULL, remote_handle TEXT NOT NULL DEFAULT '', result_json TEXT NOT NULL DEFAULT '', error_code TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL, expires_at TEXT NOT NULL, confirmed_at TEXT)`,
		`CREATE INDEX IF NOT EXISTS integration_operations_owner_task_idx ON integration_operations(owner,task_id,created_at)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS integration_operations_confirmation_idx ON integration_operations(confirmation_key)`,
		`CREATE TABLE IF NOT EXISTS integration_audit (id TEXT PRIMARY KEY, operation_id TEXT NOT NULL, owner TEXT NOT NULL, actor_username TEXT NOT NULL, provider TEXT NOT NULL, operation TEXT NOT NULL, event TEXT NOT NULL, detail TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS integration_audit_operation_idx ON integration_audit(operation_id,created_at)`,
		`CREATE TABLE IF NOT EXISTS connector_device_authorizations (id TEXT PRIMARY KEY, connector_id TEXT NOT NULL UNIQUE, device_code_hash TEXT NOT NULL UNIQUE, user_code_hash TEXT NOT NULL UNIQUE, device_name TEXT NOT NULL, platform TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN ('pending','approved','consumed')), owner TEXT NOT NULL DEFAULT '', employee_display_name TEXT NOT NULL DEFAULT '', expires_at TEXT NOT NULL, approved_at TEXT NOT NULL DEFAULT '', consumed_at TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS connector_device_authorizations_expiry_idx ON connector_device_authorizations(status,expires_at)`,
		`CREATE TABLE IF NOT EXISTS connectors (id TEXT PRIMARY KEY, owner TEXT NOT NULL, employee_display_name TEXT NOT NULL, device_name TEXT NOT NULL, platform TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, created_at TEXT NOT NULL, last_seen_at TEXT NOT NULL, heartbeat_at TEXT, revoked_at TEXT)`,
		`CREATE INDEX IF NOT EXISTS connectors_owner_idx ON connectors(owner,revoked_at,created_at)`,
		`CREATE TABLE IF NOT EXISTS connector_endpoints (connector_id TEXT NOT NULL REFERENCES connectors(id) ON DELETE CASCADE, capability_id TEXT NOT NULL, proxy_name TEXT NOT NULL UNIQUE, remote_port INTEGER NOT NULL UNIQUE, created_at TEXT NOT NULL, PRIMARY KEY(connector_id,capability_id))`,
		`CREATE TABLE IF NOT EXISTS connector_leases (id TEXT PRIMARY KEY, connector_id TEXT NOT NULL REFERENCES connectors(id) ON DELETE CASCADE, token_hash TEXT NOT NULL UNIQUE, expires_at TEXT NOT NULL, revoked_at TEXT, created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS connector_leases_active_idx ON connector_leases(connector_id,revoked_at,expires_at)`,
		`CREATE TABLE IF NOT EXISTS connector_audit (id TEXT PRIMARY KEY, owner TEXT NOT NULL, connector_id TEXT NOT NULL, event TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS connector_audit_owner_idx ON connector_audit(owner,created_at)`,
		`CREATE TABLE IF NOT EXISTS control_migrations (id TEXT PRIMARY KEY, source_sha256 TEXT NOT NULL, row_counts_json TEXT NOT NULL, migrated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS runtime_activity (runtime_name TEXT PRIMARY KEY, last_activity TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS runtime_activity_leases (id TEXT PRIMARY KEY, runtime_name TEXT NOT NULL, expires_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS runtime_activity_leases_runtime_idx ON runtime_activity_leases(runtime_name,expires_at)`,
		`CREATE TABLE IF NOT EXISTS control_operation_leases (lock_name TEXT PRIMARY KEY, holder TEXT NOT NULL, expires_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS runtime_storage_lifecycle (runtime_name TEXT PRIMARY KEY, state TEXT NOT NULL, engine TEXT NOT NULL DEFAULT 'pi', mount_generation INTEGER NOT NULL DEFAULT 0, mounted_at TEXT NOT NULL DEFAULT '', detached_at TEXT NOT NULL DEFAULT '', last_snapshot_check_at TEXT NOT NULL DEFAULT '', archive_snapshot_id TEXT NOT NULL DEFAULT '', pvc_uid TEXT NOT NULL DEFAULT '', pv_name TEXT NOT NULL DEFAULT '', storage_class TEXT NOT NULL DEFAULT '', volume_size_bytes BIGINT NOT NULL DEFAULT 0, archived_at TEXT NOT NULL DEFAULT '', restored_at TEXT NOT NULL DEFAULT '', error_code TEXT NOT NULL DEFAULT '', restore_attempt_id TEXT NOT NULL DEFAULT '', restore_started_at TEXT NOT NULL DEFAULT '', restore_pvc_uid TEXT NOT NULL DEFAULT '', restore_evidence TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS runtime_storage_lifecycle_state_idx ON runtime_storage_lifecycle(state,detached_at)`,
		`CREATE TABLE IF NOT EXISTS runtime_volume_snapshots (id TEXT PRIMARY KEY, runtime_name TEXT NOT NULL, mount_generation INTEGER NOT NULL, kind TEXT NOT NULL, snapshot_name TEXT NOT NULL UNIQUE, source_pvc_uid TEXT NOT NULL, ready_at TEXT NOT NULL DEFAULT '', restore_size_bytes BIGINT NOT NULL DEFAULT 0, retention_until TEXT NOT NULL DEFAULT '', pinned INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL, error_code TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS runtime_volume_snapshots_runtime_idx ON runtime_volume_snapshots(runtime_name,mount_generation,state,created_at)`,
		`CREATE INDEX IF NOT EXISTS runtime_volume_snapshots_retention_idx ON runtime_volume_snapshots(pinned,retention_until,state)`,
		`CREATE TABLE IF NOT EXISTS shared_run_cancellations (run_key TEXT PRIMARY KEY, generation TEXT NOT NULL, cancel_requested INTEGER NOT NULL DEFAULT 0, expires_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS active_task_runs (task_id TEXT PRIMARY KEY, run_id TEXT NOT NULL, actor_subject TEXT NOT NULL, started_at TEXT NOT NULL, expires_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS active_task_runs_expiry_idx ON active_task_runs(expires_at)`,
		`CREATE TABLE IF NOT EXISTS task_turn_queue (id TEXT PRIMARY KEY, task_id TEXT NOT NULL, owner TEXT NOT NULL, actor_resource TEXT NOT NULL, actor_subject TEXT NOT NULL, actor_username TEXT NOT NULL DEFAULT '', execution_profile TEXT NOT NULL, source TEXT NOT NULL, schedule_run_id TEXT NOT NULL DEFAULT '', message TEXT NOT NULL, attachment_ids_json TEXT NOT NULL DEFAULT '[]', status TEXT NOT NULL, error_code TEXT NOT NULL DEFAULT '', lease_owner TEXT NOT NULL DEFAULT '', lease_expires_at TEXT, queued_at TEXT NOT NULL, sort_key TEXT NOT NULL DEFAULT '', started_at TEXT, finished_at TEXT, updated_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS task_turn_queue_claim_idx ON task_turn_queue(status,lease_expires_at,queued_at)`,
		`CREATE INDEX IF NOT EXISTS task_turn_queue_task_idx ON task_turn_queue(task_id,status,queued_at)`,
		`CREATE INDEX IF NOT EXISTS task_turn_queue_finished_idx ON task_turn_queue(task_id,finished_at)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS task_turn_queue_schedule_run_idx ON task_turn_queue(schedule_run_id) WHERE schedule_run_id<>''`,
		`CREATE TABLE IF NOT EXISTS scheduled_tasks (id TEXT PRIMARY KEY, owner TEXT NOT NULL, actor_username TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL, project_name TEXT NOT NULL DEFAULT '', task_name TEXT NOT NULL DEFAULT '', name TEXT NOT NULL, prompt TEXT NOT NULL, schedule_type TEXT NOT NULL DEFAULT 'cron', cron_expression TEXT NOT NULL, run_at TEXT NOT NULL DEFAULT '', timezone TEXT NOT NULL, status TEXT NOT NULL, overlap_policy TEXT NOT NULL DEFAULT 'coalesce', next_run_at TEXT NOT NULL, lease_owner TEXT NOT NULL DEFAULT '', lease_expires_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS scheduled_tasks_due_idx ON scheduled_tasks(status,next_run_at,lease_expires_at)`,
		`CREATE INDEX IF NOT EXISTS scheduled_tasks_owner_task_idx ON scheduled_tasks(owner,task_id,created_at)`,
		`CREATE TABLE IF NOT EXISTS scheduled_task_runs (id TEXT PRIMARY KEY, schedule_id TEXT NOT NULL REFERENCES scheduled_tasks(id) ON DELETE CASCADE, scheduled_for TEXT NOT NULL, status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, error_code TEXT NOT NULL DEFAULT '', started_at TEXT, finished_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(schedule_id,scheduled_for))`,
		`CREATE INDEX IF NOT EXISTS scheduled_task_runs_schedule_idx ON scheduled_task_runs(schedule_id,scheduled_for)`,
		`CREATE TABLE IF NOT EXISTS task_wakeup_timers (id TEXT PRIMARY KEY, task_id TEXT NOT NULL, owner TEXT NOT NULL, actor_username TEXT NOT NULL DEFAULT '', prompt TEXT NOT NULL, cancel_on_event TEXT NOT NULL DEFAULT 'never', fire_at TEXT NOT NULL, status TEXT NOT NULL, error_code TEXT NOT NULL DEFAULT '', lease_owner TEXT NOT NULL DEFAULT '', lease_expires_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, fired_at TEXT)`,
		`CREATE INDEX IF NOT EXISTS task_wakeup_timers_due_idx ON task_wakeup_timers(status,fire_at,lease_expires_at)`,
		`CREATE INDEX IF NOT EXISTS task_wakeup_timers_owner_task_idx ON task_wakeup_timers(owner,task_id,status,fire_at)`,
		`CREATE TABLE IF NOT EXISTS task_wakeup_chains (task_id TEXT PRIMARY KEY, owner TEXT NOT NULL, consecutive_auto_wakeups INTEGER NOT NULL DEFAULT 0, background_active_until TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS video_assets (id TEXT PRIMARY KEY, owner TEXT NOT NULL, filename TEXT NOT NULL, mime_type TEXT NOT NULL, size_bytes INTEGER NOT NULL, sha256 TEXT NOT NULL, object_key TEXT NOT NULL UNIQUE, duration_ms INTEGER NOT NULL DEFAULT 0, width INTEGER NOT NULL DEFAULT 0, height INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL, pipeline_version TEXT NOT NULL, error_code TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS video_assets_owner_digest_idx ON video_assets(owner,sha256,pipeline_version)`,
		`CREATE INDEX IF NOT EXISTS video_assets_owner_created_idx ON video_assets(owner,created_at)`,
		`CREATE TABLE IF NOT EXISTS video_jobs (id TEXT PRIMARY KEY, asset_id TEXT NOT NULL REFERENCES video_assets(id) ON DELETE CASCADE, owner TEXT NOT NULL, status TEXT NOT NULL, stage TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, lease_owner TEXT NOT NULL DEFAULT '', lease_expires_at TEXT, error_code TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS video_jobs_asset_idx ON video_jobs(asset_id)`,
		`CREATE INDEX IF NOT EXISTS video_jobs_claim_idx ON video_jobs(status,lease_expires_at,created_at)`,
		`CREATE TABLE IF NOT EXISTS video_segments (id TEXT PRIMARY KEY, asset_id TEXT NOT NULL REFERENCES video_assets(id) ON DELETE CASCADE, owner TEXT NOT NULL, ordinal INTEGER NOT NULL, start_ms INTEGER NOT NULL, end_ms INTEGER NOT NULL, title TEXT NOT NULL, summary TEXT NOT NULL, transcript TEXT NOT NULL DEFAULT '', ocr_text TEXT NOT NULL DEFAULT '', labels_json TEXT NOT NULL DEFAULT '[]', visual_embedding_json TEXT NOT NULL DEFAULT '[]', text_embedding_json TEXT NOT NULL DEFAULT '[]', confidence REAL NOT NULL DEFAULT 0, semantic_group TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS video_segments_asset_ordinal_idx ON video_segments(asset_id,ordinal)`,
		`CREATE INDEX IF NOT EXISTS video_segments_owner_asset_idx ON video_segments(owner,asset_id,ordinal)`,
		`CREATE INDEX IF NOT EXISTS niuflux_chat_receipt_idx ON integration_operations(owner,remote_handle) WHERE provider='niuflux' AND remote_handle<>''`,
		`CREATE TABLE IF NOT EXISTS niuflux_chat_requests (id TEXT PRIMARY KEY, owner TEXT NOT NULL, task_id TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 0, digest TEXT NOT NULL DEFAULT '', operation_id TEXT NOT NULL DEFAULT '', original_spec TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, next_attempt BIGINT NOT NULL DEFAULT 0, created_at TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_niuflux_chat_operation ON niuflux_chat_requests(operation_id)`,
		`CREATE TABLE IF NOT EXISTS niuflux_intents (owner TEXT NOT NULL, idem TEXT NOT NULL, request_hash TEXT NOT NULL, created_at TEXT NOT NULL, PRIMARY KEY(owner,idem))`,
		`CREATE TABLE IF NOT EXISTS niuflux_jobs (id TEXT PRIMARY KEY, proof TEXT NOT NULL, owner TEXT NOT NULL, snapshot TEXT NOT NULL, state TEXT NOT NULL, object_key TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS image_assets (id TEXT PRIMARY KEY, owner TEXT NOT NULL, filename TEXT NOT NULL, mime_type TEXT NOT NULL, size_bytes INTEGER NOT NULL, sha256 TEXT NOT NULL, object_key TEXT NOT NULL UNIQUE, width INTEGER NOT NULL DEFAULT 0, height INTEGER NOT NULL DEFAULT 0, title TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL DEFAULT '', ocr_text TEXT NOT NULL DEFAULT '', labels_json TEXT NOT NULL DEFAULT '[]', visual_embedding_json TEXT NOT NULL DEFAULT '[]', text_embedding_json TEXT NOT NULL DEFAULT '[]', confidence REAL NOT NULL DEFAULT 0, semantic_group TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, pipeline_version TEXT NOT NULL, error_code TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS image_assets_owner_digest_idx ON image_assets(owner,sha256,pipeline_version)`,
		`CREATE INDEX IF NOT EXISTS image_assets_owner_created_idx ON image_assets(owner,created_at)`,
		`CREATE TABLE IF NOT EXISTS image_jobs (id TEXT PRIMARY KEY, asset_id TEXT NOT NULL REFERENCES image_assets(id) ON DELETE CASCADE, owner TEXT NOT NULL, status TEXT NOT NULL, stage TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, lease_owner TEXT NOT NULL DEFAULT '', lease_expires_at TEXT, error_code TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS image_jobs_asset_idx ON image_jobs(asset_id)`,
		`CREATE INDEX IF NOT EXISTS image_jobs_claim_idx ON image_jobs(status,lease_expires_at,created_at)`,
		`CREATE TABLE IF NOT EXISTS system_llm_settings(
			id TEXT PRIMARY KEY,
			provider TEXT NOT NULL,
			base_url TEXT NOT NULL DEFAULT '',
			model_id TEXT NOT NULL DEFAULT '',
			models_json TEXT NOT NULL DEFAULT '[]',
			api_key_ciphertext TEXT NOT NULL DEFAULT '',
			api_key_hint TEXT NOT NULL DEFAULT '',
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS integration_credentials(
			provider TEXT NOT NULL,
			scope TEXT NOT NULL,
			ciphertext TEXT NOT NULL,
			hint TEXT NOT NULL DEFAULT '',
			fingerprint TEXT NOT NULL DEFAULT '',
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL,
			PRIMARY KEY(provider, scope)
		)`,
		`CREATE TABLE IF NOT EXISTS task_artifacts(
			id TEXT PRIMARY KEY,
			owner TEXT NOT NULL,
			task_id TEXT NOT NULL,
			filename TEXT NOT NULL,
			content_type TEXT NOT NULL,
			size_bytes BIGINT NOT NULL CHECK(size_bytes >= 0),
			sha256 TEXT NOT NULL DEFAULT '',
			storage_key TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS task_artifacts_owner_task_idx ON task_artifacts(owner, task_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS model_proxy_daily_usage(
			scope_kind TEXT NOT NULL,
			scope_id TEXT NOT NULL,
			usage_day TEXT NOT NULL,
			tokens_used BIGINT NOT NULL DEFAULT 0 CHECK(tokens_used >= 0),
			requests_count BIGINT NOT NULL DEFAULT 0 CHECK(requests_count >= 0),
			updated_at TEXT NOT NULL,
			PRIMARY KEY(scope_kind, scope_id, usage_day)
		)`,
		`UPDATE projects SET name='项目 1' WHERE name='我的工作台'`,
		`DROP TABLE IF EXISTS turns`,
	}
	if dialect == dialectPostgres {
		statements = append(statements,
			`ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS default_reasoning_effort TEXT NOT NULL DEFAULT 'medium'`,
			`ALTER TABLE automation_tokens ADD COLUMN IF NOT EXISTS scopes_json TEXT NOT NULL DEFAULT '["runtime:read","runtime:warm","workspace:read","workspace:write","turn:execute","artifact:read","attachment:write","confirmation:read","confirmation:decide","collaboration:read"]'`,
			`ALTER TABLE tasks ADD COLUMN IF NOT EXISTS reasoning_effort TEXT NOT NULL DEFAULT 'high'`,
			`ALTER TABLE archived_tasks ADD COLUMN IF NOT EXISTS reasoning_effort TEXT NOT NULL DEFAULT 'high'`,
			`ALTER TABLE shared_task_registry ADD COLUMN IF NOT EXISTS reasoning_effort TEXT NOT NULL DEFAULT 'high'`,
			`ALTER TABLE integration_operations ADD COLUMN IF NOT EXISTS prepared_run_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE task_turn_queue ADD COLUMN IF NOT EXISTS sort_key TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE scheduled_tasks ADD COLUMN IF NOT EXISTS project_name TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE scheduled_tasks ADD COLUMN IF NOT EXISTS task_name TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE scheduled_tasks ADD COLUMN IF NOT EXISTS schedule_type TEXT NOT NULL DEFAULT 'cron'`,
			`ALTER TABLE scheduled_tasks ADD COLUMN IF NOT EXISTS run_at TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE wecom_identities ADD COLUMN IF NOT EXISTS chat_ciphertext TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE connectors ADD COLUMN IF NOT EXISTS heartbeat_at TEXT`,
			`ALTER TABLE runtime_storage_lifecycle ADD COLUMN IF NOT EXISTS restore_attempt_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE runtime_storage_lifecycle ADD COLUMN IF NOT EXISTS restore_started_at TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE runtime_storage_lifecycle ADD COLUMN IF NOT EXISTS restore_pvc_uid TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE runtime_storage_lifecycle ADD COLUMN IF NOT EXISTS restore_evidence TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE runtime_storage_lifecycle ALTER COLUMN volume_size_bytes TYPE BIGINT`,
			`ALTER TABLE runtime_volume_snapshots ALTER COLUMN restore_size_bytes TYPE BIGINT`,
		)
	}
	return append(prefix, statements...)
}

func (s *Store) UpsertDirectoryUser(ctx context.Context, user DirectoryUser) error {
	user.Username = strings.ToLower(strings.TrimSpace(user.Username))
	user.DisplayName = strings.TrimSpace(user.DisplayName)
	if user.Subject == "" || user.ResourceKey == "" || user.Username == "" || user.DisplayName == "" {
		return errors.New("invalid directory user")
	}
	if !strings.HasPrefix(user.Subject, "builtin:") {
		if _, err := s.db.ExecContext(ctx, `UPDATE directory_users SET username=username || '-' || resource_key
			WHERE LOWER(username)=? AND subject LIKE 'builtin:%' AND subject<>?`,
			user.Username, user.Subject); err != nil {
			return err
		}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO directory_users(subject,resource_key,username,display_name,email,updated_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(subject) DO UPDATE SET resource_key=excluded.resource_key,username=excluded.username,display_name=excluded.display_name,email=excluded.email,updated_at=excluded.updated_at
		WHERE directory_users.resource_key<>excluded.resource_key
		   OR directory_users.username<>excluded.username
		   OR directory_users.display_name<>excluded.display_name
		   OR directory_users.email<>excluded.email`,
		user.Subject, user.ResourceKey, user.Username, user.DisplayName, user.Email, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Store) DirectoryUserByUsername(ctx context.Context, username string) (DirectoryUser, error) {
	var user DirectoryUser
	err := s.db.QueryRowContext(ctx, `SELECT subject,resource_key,username,display_name,email FROM directory_users WHERE LOWER(username)=?`, strings.ToLower(strings.TrimSpace(username))).
		Scan(&user.Subject, &user.ResourceKey, &user.Username, &user.DisplayName, &user.Email)
	return user, err
}

func (s *Store) DirectoryUserByEmail(ctx context.Context, email string) (DirectoryUser, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return DirectoryUser{}, sql.ErrNoRows
	}
	rows, err := s.db.QueryContext(ctx, `SELECT subject,resource_key,username,display_name,email FROM directory_users WHERE LOWER(TRIM(email))=? LIMIT 2`, normalized)
	if err != nil {
		return DirectoryUser{}, err
	}
	defer rows.Close()
	var user DirectoryUser
	count := 0
	for rows.Next() {
		if err = rows.Scan(&user.Subject, &user.ResourceKey, &user.Username, &user.DisplayName, &user.Email); err != nil {
			return DirectoryUser{}, err
		}
		count++
	}
	if err = rows.Err(); err != nil {
		return DirectoryUser{}, err
	}
	if count != 1 {
		return DirectoryUser{}, sql.ErrNoRows
	}
	return user, nil
}

func (s *Store) DirectoryUserBySubject(ctx context.Context, subject string) (DirectoryUser, error) {
	var user DirectoryUser
	err := s.db.QueryRowContext(ctx, `SELECT subject,resource_key,username,display_name,email FROM directory_users WHERE subject=?`, strings.TrimSpace(subject)).
		Scan(&user.Subject, &user.ResourceKey, &user.Username, &user.DisplayName, &user.Email)
	return user, err
}

func (s *Store) DirectoryUserByResourceKey(ctx context.Context, resourceKey string) (DirectoryUser, error) {
	var user DirectoryUser
	err := s.db.QueryRowContext(ctx, `SELECT subject,resource_key,username,display_name,email FROM directory_users WHERE resource_key=?`, strings.TrimSpace(resourceKey)).
		Scan(&user.Subject, &user.ResourceKey, &user.Username, &user.DisplayName, &user.Email)
	return user, err
}

func (s *Store) RegisterSharedTask(ctx context.Context, owner DirectoryUser, project Project, task Task) error {
	if owner.Subject == "" || owner.ResourceKey == "" || project.ID == "" || task.ID == "" ||
		task.ProjectID != project.ID || task.ProjectKey != project.Key {
		return errors.New("invalid shared task")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx, `INSERT INTO shared_task_registry(task_id,owner_subject,owner_resource_key,owner_username,owner_display_name,project_id,project_key,project_name,task_key,task_name,engine,model_id,reasoning_effort,task_created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(task_id) DO UPDATE SET owner_username=excluded.owner_username,owner_display_name=excluded.owner_display_name,project_id=excluded.project_id,project_key=excluded.project_key,project_name=excluded.project_name,task_key=excluded.task_key,task_name=excluded.task_name,engine=excluded.engine,model_id=excluded.model_id,reasoning_effort=excluded.reasoning_effort,updated_at=excluded.updated_at
		WHERE shared_task_registry.owner_subject=excluded.owner_subject AND shared_task_registry.owner_resource_key=excluded.owner_resource_key`,
		task.ID, owner.Subject, owner.ResourceKey, owner.Username, owner.DisplayName, project.ID, project.Key, project.Name, task.Key, task.Name, task.Engine, task.ModelID, defaultReasoningEffort(task.ModelID, task.ReasoningEffort), task.CreatedAt, now)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return sql.ErrNoRows
	}
	if task.ObjectType != "" {
		o, err := ValidateTaskObject(task.ObjectType, task.ObjectID)
		if err != nil {
			return err
		}
		_, err = s.db.ExecContext(ctx, `INSERT INTO task_objects(owner,task_id,object_type,object_id) VALUES(?,?,?,?) ON CONFLICT(owner,task_id) DO UPDATE SET object_type=excluded.object_type,object_id=excluded.object_id`, owner.ResourceKey, task.ID, o.Type, o.ID)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ShareTask(ctx context.Context, owner DirectoryUser, project Project, task Task, member DirectoryUser) (TaskMember, error) {
	if owner.Subject == "" || owner.Subject == member.Subject {
		return TaskMember{}, errors.New("invalid task member")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskMember{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO shared_task_registry(task_id,owner_subject,owner_resource_key,owner_username,owner_display_name,project_id,project_key,project_name,task_key,task_name,engine,model_id,reasoning_effort,task_created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(task_id) DO UPDATE SET owner_subject=excluded.owner_subject,owner_resource_key=excluded.owner_resource_key,owner_username=excluded.owner_username,owner_display_name=excluded.owner_display_name,project_id=excluded.project_id,project_key=excluded.project_key,project_name=excluded.project_name,task_key=excluded.task_key,task_name=excluded.task_name,engine=excluded.engine,model_id=excluded.model_id,reasoning_effort=excluded.reasoning_effort,updated_at=excluded.updated_at`,
		task.ID, owner.Subject, owner.ResourceKey, owner.Username, owner.DisplayName, project.ID, project.Key, project.Name, task.Key, task.Name, task.Engine, task.ModelID, defaultReasoningEffort(task.ModelID, task.ReasoningEffort), task.CreatedAt, now); err != nil {
		return TaskMember{}, err
	}
	var existing TaskMember
	err = tx.QueryRowContext(ctx, `SELECT m.id,u.username,u.display_name,m.created_at FROM task_members m JOIN directory_users u ON u.subject=m.member_subject WHERE m.task_id=? AND m.member_subject=? AND m.revoked_at IS NULL`, task.ID, member.Subject).
		Scan(&existing.ID, &existing.Username, &existing.DisplayName, &existing.SharedAt)
	if err == nil {
		if _, err = tx.ExecContext(ctx, `UPDATE task_members SET invitation_source='manual',source_key='' WHERE id=? AND revoked_at IS NULL`, existing.ID); err != nil {
			return TaskMember{}, err
		}
		if err = tx.Commit(); err != nil {
			return TaskMember{}, err
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return TaskMember{}, err
	}
	result := TaskMember{ID: randomID(), Username: member.Username, DisplayName: member.DisplayName, SharedAt: now}
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_members(id,task_id,member_subject,invited_by_subject,created_at) VALUES(?,?,?,?,?)`, result.ID, task.ID, member.Subject, owner.Subject, now); err != nil {
		return TaskMember{}, err
	}
	if err = tx.Commit(); err != nil {
		return TaskMember{}, err
	}
	return result, nil
}

func (s *Store) TaskMembers(ctx context.Context, ownerSubject, taskID string) ([]TaskMember, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.id,u.username,u.display_name,m.created_at FROM task_members m
		JOIN shared_task_registry r ON r.task_id=m.task_id JOIN directory_users u ON u.subject=m.member_subject
		WHERE m.task_id=? AND r.owner_subject=? AND m.revoked_at IS NULL ORDER BY m.created_at,m.id`, taskID, ownerSubject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []TaskMember{}
	for rows.Next() {
		var member TaskMember
		if err = rows.Scan(&member.ID, &member.Username, &member.DisplayName, &member.SharedAt); err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, rows.Err()
}

func (s *Store) RemoveTaskMember(ctx context.Context, ownerSubject, taskID, membershipID string) (string, error) {
	var memberSubject string
	err := s.db.QueryRowContext(ctx, `SELECT m.member_subject FROM task_members m JOIN shared_task_registry r ON r.task_id=m.task_id
		WHERE m.id=? AND m.task_id=? AND r.owner_subject=? AND m.revoked_at IS NULL`, membershipID, taskID, ownerSubject).Scan(&memberSubject)
	if err != nil {
		return "", err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE task_members SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, time.Now().UTC().Format(time.RFC3339Nano), membershipID)
	if err != nil {
		return "", err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return "", sql.ErrNoRows
	}
	return memberSubject, nil
}

func (s *Store) TaskShared(ctx context.Context, ownerSubject, taskID string) (bool, error) {
	var shared bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM shared_task_registry r
		WHERE r.task_id=? AND r.owner_subject=? AND (
			EXISTS(
				SELECT 1 FROM task_members m
				WHERE m.task_id=r.task_id AND m.revoked_at IS NULL
			) OR EXISTS(
				SELECT 1 FROM dingtalk_task_bindings b
				WHERE b.task_id=r.task_id
			)
		)
	)`, taskID, ownerSubject).Scan(&shared)
	return shared, err
}

// TaskLocalComputerRestricted is intentionally broader than the user-visible
// shared flag. Personal DingTalk and WeCom bindings also create remote message
// entry points, so those tasks must never be able to drive the owner's local
// computer even though they do not add a collaborator to the task ACL.
func (s *Store) TaskLocalComputerRestricted(ctx context.Context, ownerSubject, taskID string) (bool, error) {
	var restricted bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM shared_task_registry r
		WHERE r.task_id=? AND r.owner_subject=? AND (
			EXISTS(SELECT 1 FROM task_members m WHERE m.task_id=r.task_id AND m.revoked_at IS NULL)
			OR EXISTS(SELECT 1 FROM dingtalk_task_bindings b WHERE b.task_id=r.task_id)
			OR EXISTS(SELECT 1 FROM dingtalk_personal_task_bindings b WHERE b.task_id=r.task_id)
			OR EXISTS(SELECT 1 FROM wecom_task_bindings b WHERE b.task_id=r.task_id)
		)
	)`, taskID, ownerSubject).Scan(&restricted)
	return restricted, err
}

func (s *Store) DingTalkTaskBinding(ctx context.Context, ownerSubject, taskID string) (DingTalkTaskBinding, error) {
	var binding DingTalkTaskBinding
	err := s.db.QueryRowContext(ctx, `SELECT b.task_id,b.open_conversation_id,b.conversation_title,b.created_at
		FROM dingtalk_task_bindings b JOIN shared_task_registry r ON r.task_id=b.task_id
		WHERE b.task_id=? AND r.owner_subject=?`, taskID, ownerSubject).
		Scan(&binding.TaskID, &binding.OpenConversationID, &binding.ConversationTitle, &binding.CreatedAt)
	return binding, err
}

func (s *Store) BindDingTalkTask(ctx context.Context, ownerSubject, taskID, conversationID, title string) (DingTalkTaskBinding, error) {
	conversationID, title = strings.TrimSpace(conversationID), strings.TrimSpace(title)
	if conversationID == "" || len(conversationID) > 256 || len(title) > 200 {
		return DingTalkTaskBinding{}, errors.New("invalid dingtalk binding")
	}
	var registered int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM shared_task_registry
		WHERE task_id=? AND owner_subject=?`, taskID, ownerSubject).Scan(&registered); err != nil {
		return DingTalkTaskBinding{}, err
	}
	if registered != 1 {
		return DingTalkTaskBinding{}, errors.New("task not shared")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `INSERT INTO dingtalk_task_bindings(task_id,open_conversation_id,conversation_title,bound_by_subject,created_at,updated_at)
		VALUES(?,?,?,?,?,?) ON CONFLICT(task_id) DO UPDATE SET open_conversation_id=excluded.open_conversation_id,conversation_title=excluded.conversation_title,bound_by_subject=excluded.bound_by_subject,updated_at=excluded.updated_at`,
		taskID, conversationID, title, ownerSubject, now, now)
	if err != nil {
		return DingTalkTaskBinding{}, err
	}
	return s.DingTalkTaskBinding(ctx, ownerSubject, taskID)
}

func (s *Store) UnbindDingTalkTaskAndMembers(ctx context.Context, ownerSubject, taskID string) (DingTalkTaskBinding, []string, error) {
	return s.unbindDingTalkTaskAndMembers(ctx, ownerSubject, taskID, false)
}

func (s *Store) BindDingTalkTaskFromRuntime(ctx context.Context, ownerResourceKey, taskID, conversationID, title string) (DingTalkTaskBinding, error) {
	owner, err := s.DirectoryUserByResourceKey(ctx, ownerResourceKey)
	if err != nil {
		return DingTalkTaskBinding{}, err
	}
	conversationID, title = strings.TrimSpace(conversationID), strings.TrimSpace(title)
	if conversationID == "" || len(conversationID) > 256 || len(title) > 200 {
		return DingTalkTaskBinding{}, errors.New("invalid dingtalk binding")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DingTalkTaskBinding{}, err
	}
	defer tx.Rollback()
	var owned int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM shared_task_registry WHERE task_id=? AND owner_subject=? AND owner_resource_key=?`,
		taskID, owner.Subject, ownerResourceKey).Scan(&owned); err != nil {
		return DingTalkTaskBinding{}, err
	}
	if owned != 1 {
		return DingTalkTaskBinding{}, sql.ErrNoRows
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_task_bindings(task_id,open_conversation_id,conversation_title,bound_by_subject,created_at,updated_at)
		VALUES(?,?,?,?,?,?) ON CONFLICT(task_id) DO UPDATE SET open_conversation_id=excluded.open_conversation_id,conversation_title=excluded.conversation_title,bound_by_subject=excluded.bound_by_subject,updated_at=excluded.updated_at`,
		taskID, conversationID, title, owner.Subject, now, now); err != nil {
		return DingTalkTaskBinding{}, err
	}
	var binding DingTalkTaskBinding
	if err = tx.QueryRowContext(ctx, `SELECT task_id,open_conversation_id,conversation_title,created_at FROM dingtalk_task_bindings WHERE task_id=?`,
		taskID).Scan(&binding.TaskID, &binding.OpenConversationID, &binding.ConversationTitle, &binding.CreatedAt); err != nil {
		return DingTalkTaskBinding{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_binding_audit(id,task_id,owner_subject,action,open_conversation_id,conversation_title,created_at) VALUES(?,?,?,?,?,?,?)`,
		randomID(), taskID, owner.Subject, "bind", binding.OpenConversationID, binding.ConversationTitle, now); err != nil {
		return DingTalkTaskBinding{}, err
	}
	if err = tx.Commit(); err != nil {
		return DingTalkTaskBinding{}, err
	}
	return binding, nil
}

func (s *Store) UnbindDingTalkTaskFromRuntime(ctx context.Context, ownerResourceKey, taskID string) (DingTalkTaskBinding, []string, error) {
	owner, err := s.DirectoryUserByResourceKey(ctx, ownerResourceKey)
	if err != nil {
		return DingTalkTaskBinding{}, nil, err
	}
	return s.unbindDingTalkTaskAndMembers(ctx, owner.Subject, taskID, true)
}

func (s *Store) unbindDingTalkTaskAndMembers(ctx context.Context, ownerSubject, taskID string, audit bool) (DingTalkTaskBinding, []string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DingTalkTaskBinding{}, nil, err
	}
	defer tx.Rollback()
	var binding DingTalkTaskBinding
	if err = tx.QueryRowContext(ctx, `SELECT b.task_id,b.open_conversation_id,b.conversation_title,b.created_at
		FROM dingtalk_task_bindings b JOIN shared_task_registry r ON r.task_id=b.task_id
		WHERE b.task_id=? AND r.owner_subject=?`, taskID, ownerSubject).
		Scan(&binding.TaskID, &binding.OpenConversationID, &binding.ConversationTitle, &binding.CreatedAt); err != nil {
		return DingTalkTaskBinding{}, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT member_subject FROM task_members
		WHERE task_id=? AND revoked_at IS NULL AND invitation_source='dingtalk_group' AND source_key=?`, taskID, binding.OpenConversationID)
	if err != nil {
		return DingTalkTaskBinding{}, nil, err
	}
	revokedSubjects := []string{}
	for rows.Next() {
		var subject string
		if err = rows.Scan(&subject); err != nil {
			rows.Close()
			return DingTalkTaskBinding{}, nil, err
		}
		revokedSubjects = append(revokedSubjects, subject)
	}
	if err = rows.Close(); err != nil {
		return DingTalkTaskBinding{}, nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE task_members SET revoked_at=? WHERE task_id=? AND revoked_at IS NULL
		AND invitation_source='dingtalk_group' AND source_key=?`, time.Now().UTC().Format(time.RFC3339Nano), taskID, binding.OpenConversationID); err != nil {
		return DingTalkTaskBinding{}, nil, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM dingtalk_task_bindings WHERE task_id=? AND EXISTS(
		SELECT 1 FROM shared_task_registry r WHERE r.task_id=? AND r.owner_subject=?)`, taskID, taskID, ownerSubject)
	if err != nil {
		return DingTalkTaskBinding{}, nil, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return DingTalkTaskBinding{}, nil, sql.ErrNoRows
	}
	if audit {
		if _, err = tx.ExecContext(ctx, `INSERT INTO dingtalk_binding_audit(id,task_id,owner_subject,action,open_conversation_id,conversation_title,created_at) VALUES(?,?,?,?,?,?,?)`,
			randomID(), taskID, ownerSubject, "unbind", binding.OpenConversationID, binding.ConversationTitle, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return DingTalkTaskBinding{}, nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return DingTalkTaskBinding{}, nil, err
	}
	return binding, revokedSubjects, nil
}

func (s *Store) ResolveDingTalkTask(ctx context.Context, conversationID, subject string) (SharedTask, error) {
	var task SharedTask
	err := s.db.QueryRowContext(ctx, `SELECT r.task_id,r.task_key,r.project_id,r.project_key,r.task_name,r.engine,r.model_id,r.reasoning_effort,r.task_created_at,COALESCE((SELECT object_type FROM task_objects o WHERE o.task_id=r.task_id AND o.owner=r.owner_resource_key),''),COALESCE((SELECT object_id FROM task_objects o WHERE o.task_id=r.task_id AND o.owner=r.owner_resource_key),''),
		r.owner_subject,r.owner_resource_key,r.owner_username,r.owner_display_name,r.project_name,
		COALESCE(m.created_at,r.updated_at),COALESCE(m.id,'')
		FROM dingtalk_task_bindings b JOIN shared_task_registry r ON r.task_id=b.task_id
		LEFT JOIN task_members m ON m.task_id=r.task_id AND m.member_subject=? AND m.revoked_at IS NULL
		WHERE b.open_conversation_id=? AND (r.owner_subject=? OR m.id IS NOT NULL)`,
		subject, conversationID, subject).
		Scan(&task.ID, &task.Key, &task.ProjectID, &task.ProjectKey, &task.Name, &task.Engine, &task.ModelID, &task.ReasoningEffort, &task.CreatedAt, &task.ObjectType, &task.ObjectID,
			&task.OwnerSubject, &task.OwnerResourceKey, &task.OwnerUsername, &task.OwnerDisplayName, &task.ProjectName, &task.SharedAt, &task.MembershipID)
	return task, err
}

func (s *Store) DingTalkTaskByConversation(ctx context.Context, conversationID string) (SharedTask, error) {
	var task SharedTask
	err := s.db.QueryRowContext(ctx, `SELECT r.task_id,r.task_key,r.project_id,r.project_key,r.task_name,r.engine,r.model_id,r.reasoning_effort,r.task_created_at,COALESCE((SELECT object_type FROM task_objects o WHERE o.task_id=r.task_id AND o.owner=r.owner_resource_key),''),COALESCE((SELECT object_id FROM task_objects o WHERE o.task_id=r.task_id AND o.owner=r.owner_resource_key),''),
		r.owner_subject,r.owner_resource_key,r.owner_username,r.owner_display_name,r.project_name,r.updated_at,''
		FROM dingtalk_task_bindings b JOIN shared_task_registry r ON r.task_id=b.task_id
		WHERE b.open_conversation_id=?`, strings.TrimSpace(conversationID)).
		Scan(&task.ID, &task.Key, &task.ProjectID, &task.ProjectKey, &task.Name, &task.Engine, &task.ModelID, &task.ReasoningEffort, &task.CreatedAt, &task.ObjectType, &task.ObjectID,
			&task.OwnerSubject, &task.OwnerResourceKey, &task.OwnerUsername, &task.OwnerDisplayName, &task.ProjectName, &task.SharedAt, &task.MembershipID)
	return task, err
}

func (s *Store) GrantDingTalkTaskMember(ctx context.Context, conversationID, memberSubject string) (bool, error) {
	conversationID, memberSubject = strings.TrimSpace(conversationID), strings.TrimSpace(memberSubject)
	if conversationID == "" || memberSubject == "" {
		return false, errors.New("invalid dingtalk task member")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var taskID, ownerSubject string
	if err = tx.QueryRowContext(ctx, `SELECT r.task_id,r.owner_subject
		FROM dingtalk_task_bindings b JOIN shared_task_registry r ON r.task_id=b.task_id
		WHERE b.open_conversation_id=?`, conversationID).Scan(&taskID, &ownerSubject); err != nil {
		return false, err
	}
	if memberSubject == ownerSubject {
		return false, tx.Commit()
	}
	var directoryMember int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM directory_users WHERE subject=?`, memberSubject).Scan(&directoryMember); err != nil {
		return false, err
	}
	if directoryMember != 1 {
		return false, sql.ErrNoRows
	}
	var active int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM task_members WHERE task_id=? AND member_subject=? AND revoked_at IS NULL`,
		taskID, memberSubject).Scan(&active); err != nil {
		return false, err
	}
	if active > 0 {
		return false, tx.Commit()
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_members(id,task_id,member_subject,invited_by_subject,created_at,invitation_source,source_key)
		VALUES(?,?,?,?,?,?,?)`, randomID(), taskID, memberSubject, ownerSubject, time.Now().UTC().Format(time.RFC3339Nano),
		"dingtalk_group", conversationID); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) ClaimDingTalkMessage(ctx context.Context, messageID string) (bool, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" || len(messageID) > 256 {
		return false, errors.New("invalid dingtalk message id")
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO dingtalk_message_receipts(message_id,created_at) VALUES(?,?) ON CONFLICT(message_id) DO NOTHING`,
		messageID, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) ListSharedTasks(ctx context.Context, memberSubject string) ([]SharedTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.task_id,r.task_key,r.project_id,r.project_key,r.task_name,r.engine,r.model_id,r.reasoning_effort,r.task_created_at,COALESCE((SELECT object_type FROM task_objects o WHERE o.task_id=r.task_id AND o.owner=r.owner_resource_key),''),COALESCE((SELECT object_id FROM task_objects o WHERE o.task_id=r.task_id AND o.owner=r.owner_resource_key),''),
		r.owner_subject,r.owner_resource_key,r.owner_username,r.owner_display_name,r.project_name,m.created_at,m.id
		FROM task_members m JOIN shared_task_registry r ON r.task_id=m.task_id
		WHERE m.member_subject=? AND m.revoked_at IS NULL ORDER BY m.created_at DESC,m.id`, memberSubject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []SharedTask{}
	for rows.Next() {
		var task SharedTask
		if err = rows.Scan(&task.ID, &task.Key, &task.ProjectID, &task.ProjectKey, &task.Name, &task.Engine, &task.ModelID, &task.ReasoningEffort, &task.CreatedAt, &task.ObjectType, &task.ObjectID,
			&task.OwnerSubject, &task.OwnerResourceKey, &task.OwnerUsername, &task.OwnerDisplayName, &task.ProjectName, &task.SharedAt, &task.MembershipID); err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *Store) ResolveSharedTask(ctx context.Context, memberSubject, taskID string) (SharedTask, error) {
	var task SharedTask
	err := s.db.QueryRowContext(ctx, `SELECT r.task_id,r.task_key,r.project_id,r.project_key,r.task_name,r.engine,r.model_id,r.reasoning_effort,r.task_created_at,COALESCE((SELECT object_type FROM task_objects o WHERE o.task_id=r.task_id AND o.owner=r.owner_resource_key),''),COALESCE((SELECT object_id FROM task_objects o WHERE o.task_id=r.task_id AND o.owner=r.owner_resource_key),''),
		r.owner_subject,r.owner_resource_key,r.owner_username,r.owner_display_name,r.project_name,m.created_at,m.id
		FROM task_members m JOIN shared_task_registry r ON r.task_id=m.task_id
		WHERE r.task_id=? AND m.member_subject=? AND m.revoked_at IS NULL`, taskID, memberSubject).
		Scan(&task.ID, &task.Key, &task.ProjectID, &task.ProjectKey, &task.Name, &task.Engine, &task.ModelID, &task.ReasoningEffort, &task.CreatedAt, &task.ObjectType, &task.ObjectID,
			&task.OwnerSubject, &task.OwnerResourceKey, &task.OwnerUsername, &task.OwnerDisplayName, &task.ProjectName, &task.SharedAt, &task.MembershipID)
	return task, err
}

func (s *Store) ListSharedTaskUpdates(ctx context.Context, subject string) ([]SharedTaskUpdate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.task_id,r.turn_version,r.engine,r.model_id,r.reasoning_effort
		FROM shared_task_registry r
		WHERE (r.owner_subject=? AND (
			EXISTS(
				SELECT 1 FROM task_members owner_members
				WHERE owner_members.task_id=r.task_id AND owner_members.revoked_at IS NULL
			) OR EXISTS(
				SELECT 1 FROM dingtalk_task_bindings owner_binding
				WHERE owner_binding.task_id=r.task_id
			)
		)) OR EXISTS(
			SELECT 1 FROM task_members member_access
			WHERE member_access.task_id=r.task_id AND member_access.member_subject=? AND member_access.revoked_at IS NULL
		)
		ORDER BY r.task_id`, subject, subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	updates := []SharedTaskUpdate{}
	for rows.Next() {
		var update SharedTaskUpdate
		if err = rows.Scan(&update.TaskID, &update.Version, &update.Engine, &update.ModelID, &update.ReasoningEffort); err != nil {
			return nil, err
		}
		updates = append(updates, update)
	}
	return updates, rows.Err()
}

func (s *Store) TouchSharedTask(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE shared_task_registry
		SET turn_version=turn_version+1,updated_at=? WHERE task_id=?`,
		time.Now().UTC().Format(time.RFC3339Nano), taskID)
	return err
}

func (s *Store) UpdateSharedTask(ctx context.Context, ownerSubject string, task Task) error {
	_, err := s.db.ExecContext(ctx, `UPDATE shared_task_registry SET task_name=?,engine=?,model_id=?,reasoning_effort=?,updated_at=? WHERE task_id=? AND owner_subject=?`,
		task.Name, task.Engine, task.ModelID, defaultReasoningEffort(task.ModelID, task.ReasoningEffort), time.Now().UTC().Format(time.RFC3339Nano), task.ID, ownerSubject)
	return err
}

func (s *Store) UpdateSharedProject(ctx context.Context, ownerSubject string, project Project) error {
	_, err := s.db.ExecContext(ctx, `UPDATE shared_task_registry SET project_name=?,updated_at=? WHERE project_id=? AND owner_subject=?`,
		project.Name, time.Now().UTC().Format(time.RFC3339Nano), project.ID, ownerSubject)
	return err
}

func ensureColumn(db *portableDB, table, column, alter string) error {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid int
		var name, kind string
		var notNull, primaryKey int
		var defaultValue any
		if err = rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			return err
		}
		found = found || name == column
	}
	if err = rows.Close(); err != nil || found {
		return err
	}
	_, err = db.Exec(alter)
	return err
}

func (s *Store) Close() error {
	var err error
	s.closeOnce.Do(func() {
		if s.queueListenerStop != nil {
			s.queueListenerStop()
		}
		if s.queueListenerDone != nil {
			<-s.queueListenerDone
		}
		s.queueEvents.close()
		if s.sharedCancelEvents != nil {
			s.sharedCancelEvents.close()
		}
		err = s.db.Close()
	})
	return err
}

func (s *Store) DatabaseHealth(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) AgentSettings(ctx context.Context, owner string) (string, string, error) {
	var engine, modelID string
	err := s.db.QueryRowContext(ctx, `SELECT agent_engine,default_model_id FROM user_settings WHERE owner=?`, owner).Scan(&engine, &modelID)
	if errors.Is(err, sql.ErrNoRows) {
		return "pi", s.CompanyDefaultModel(), nil
	}
	return engine, modelID, err
}

func (s *Store) SetAgentSettings(ctx context.Context, owner, engine, modelID string, efforts ...string) error {
	effort := s.reasoningEffortFor(modelID)
	if len(efforts) > 0 {
		effort = efforts[0]
	}
	if !s.ValidModelReasoning(modelID, effort) {
		return errors.New("invalid reasoning effort")
	}
	if !supportedEngines[engine] {
		return errors.New("invalid runtime engine")
	}
	if !s.ValidAgentModel(engine, modelID) {
		return errors.New("invalid model id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO user_settings(owner,agent_engine,default_model_id,default_reasoning_effort,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(owner) DO UPDATE SET agent_engine=excluded.agent_engine,default_model_id=excluded.default_model_id,default_reasoning_effort=excluded.default_reasoning_effort,updated_at=excluded.updated_at`, owner, engine, modelID, effort, time.Now().UTC().Format(time.RFC3339Nano))

	if err != nil {
		return err
	}
	if IsOpenAIModel(modelID) {
		for _, table := range []string{"tasks", "archived_tasks", "shared_task_registry"} {
			ownerColumn := "owner"
			if table == "shared_task_registry" {
				ownerColumn = "owner_resource_key"
			}
			for oldModel := range OpenAIModels {
				if _, err = tx.ExecContext(ctx, "UPDATE "+table+" SET model_id=?,reasoning_effort=? WHERE "+ownerColumn+"=? AND engine='codex' AND model_id=?", modelID, effort, owner, oldModel); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}

var hiddenNonToggleableSkills = map[string]bool{
	"scheduled-task":    true,
	"background-task":   true,
	"readonly-subagent": true,
}

func (s *Store) DisabledSkills(ctx context.Context, owner string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT skill_id FROM user_skill_settings WHERE owner=? AND enabled=0 ORDER BY skill_id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	seen := map[string]bool{}
	for rows.Next() {
		var skillID string
		if err = rows.Scan(&skillID); err != nil {
			return nil, err
		}
		if hiddenNonToggleableSkills[skillID] {
			continue
		}
		if !seen[skillID] {
			seen[skillID] = true
			result = append(result, skillID)
		}
	}
	slices.Sort(result)
	return result, rows.Err()
}

func (s *Store) SetSkillEnabled(ctx context.Context, owner, skillID string, enabled bool) error {
	value := 0
	if enabled {
		value = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO user_skill_settings(owner,skill_id,enabled,updated_at) VALUES(?,?,?,?) ON CONFLICT(owner,skill_id) DO UPDATE SET enabled=excluded.enabled,updated_at=excluded.updated_at`, owner, skillID, value, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Store) BackupIfMissing(ctx context.Context, path string) error {
	if s.db.dialect != dialectSQLite {
		return nil
	}
	if path == "" {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return verifySQLite(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return err
	}
	return verifySQLite(path)
}

func verifySQLite(path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err = db.QueryRow(`PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("SQLite backup integrity check failed")
	}
	return nil
}

func (s *Store) ExportNavigation(ctx context.Context, owner string) (NavigationSnapshot, error) {
	snapshot := NavigationSnapshot{Version: 3, Projects: []NavigationProject{}, ArchivedTasks: []NavigationTask{}}
	rows, err := s.db.QueryContext(ctx, `SELECT id,project_key,name,created_at FROM projects WHERE owner=? ORDER BY created_at,id`, owner)
	if err != nil {
		return snapshot, err
	}
	for rows.Next() {
		var project NavigationProject
		if err = rows.Scan(&project.ID, &project.Key, &project.Name, &project.CreatedAt); err != nil {
			rows.Close()
			return snapshot, err
		}
		project.Tasks = []NavigationTask{}
		snapshot.Projects = append(snapshot.Projects, project)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return snapshot, err
	}
	if err = rows.Close(); err != nil {
		return snapshot, err
	}
	projectIndex := make(map[string]int, len(snapshot.Projects))
	for index := range snapshot.Projects {
		projectIndex[snapshot.Projects[index].ID] = index
	}
	if len(snapshot.Projects) > 0 {
		taskRows, taskErr := s.db.QueryContext(ctx, `SELECT t.id,t.task_key,t.project_id,t.name,t.engine,t.model_id,t.reasoning_effort,t.created_at,COALESCE(o.object_type,''),COALESCE(o.object_id,'')
			FROM tasks t
			LEFT JOIN task_objects o ON o.task_id=t.id AND o.owner=t.owner
			WHERE t.owner=?
			ORDER BY t.created_at,t.id`, owner)
		if taskErr != nil {
			return snapshot, taskErr
		}
		for taskRows.Next() {
			var task NavigationTask
			if taskErr = taskRows.Scan(&task.ID, &task.Key, &task.ProjectID, &task.Name, &task.Engine, &task.ModelID, &task.ReasoningEffort, &task.CreatedAt, &task.ObjectType, &task.ObjectID); taskErr != nil {
				taskRows.Close()
				return snapshot, taskErr
			}
			if idx, ok := projectIndex[task.ProjectID]; ok {
				task.ProjectKey = snapshot.Projects[idx].Key
				snapshot.Projects[idx].Tasks = append(snapshot.Projects[idx].Tasks, task)
			}
		}
		if taskErr = taskRows.Err(); taskErr != nil {
			taskRows.Close()
			return snapshot, taskErr
		}
		if taskErr = taskRows.Close(); taskErr != nil {
			return snapshot, taskErr
		}
	}
	archived, err := s.db.QueryContext(ctx, `SELECT t.id,t.task_key,t.project_id,p.project_key,t.name,t.engine,t.model_id,t.created_at,COALESCE(o.object_type,''),COALESCE(o.object_id,''),t.archived_at
		FROM archived_tasks t
		JOIN projects p ON p.id=t.project_id
		LEFT JOIN task_objects o ON o.task_id=t.id AND o.owner=t.owner
		WHERE t.owner=?
		ORDER BY t.archived_at,t.id`, owner)
	if err != nil {
		return snapshot, err
	}
	defer archived.Close()
	for archived.Next() {
		var task NavigationTask
		if err = archived.Scan(&task.ID, &task.Key, &task.ProjectID, &task.ProjectKey, &task.Name, &task.Engine, &task.ModelID, &task.CreatedAt, &task.ObjectType, &task.ObjectID, &task.ArchivedAt); err != nil {
			return snapshot, err
		}
		snapshot.ArchivedTasks = append(snapshot.ArchivedTasks, task)
	}
	return snapshot, archived.Err()
}

func (s *Store) ResolveProject(ctx context.Context, owner, projectID string) (Project, error) {
	var project Project
	err := s.db.QueryRowContext(ctx, `SELECT id, project_key, name FROM projects WHERE id=? AND owner=? AND archived_at IS NULL`, projectID, owner).Scan(&project.ID, &project.Key, &project.Name)
	if err == nil {
		project.Tasks, err = s.tasks(ctx, owner, projectID)
	}
	return project, err
}

func (s *Store) List(ctx context.Context, owner string) ([]Project, error) {
	if err := s.ensureDefault(ctx, owner); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, project_key, name FROM projects WHERE owner=? AND archived_at IS NULL ORDER BY created_at, id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var projects []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Key, &p.Name); err != nil {
			return nil, err
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(projects) == 0 {
		return projects, nil
	}
	projectIndex := make(map[string]int, len(projects))
	for i := range projects {
		projectIndex[projects[i].ID] = i
	}
	taskRows, err := s.db.QueryContext(ctx, `SELECT t.id, t.task_key, t.project_id, t.name, t.engine, t.model_id, t.reasoning_effort, t.created_at, COALESCE(o.object_type, ''), COALESCE(o.object_id, '')
		FROM tasks t
		LEFT JOIN task_objects o ON o.task_id=t.id AND o.owner=t.owner
		WHERE t.owner=?
		ORDER BY t.created_at, t.id`, owner)
	if err != nil {
		return nil, err
	}
	defer taskRows.Close()
	for taskRows.Next() {
		var t Task
		if err := taskRows.Scan(&t.ID, &t.Key, &t.ProjectID, &t.Name, &t.Engine, &t.ModelID, &t.ReasoningEffort, &t.CreatedAt, &t.ObjectType, &t.ObjectID); err != nil {
			return nil, err
		}
		if idx, ok := projectIndex[t.ProjectID]; ok {
			t.ProjectKey = projects[idx].Key
			projects[idx].Tasks = append(projects[idx].Tasks, t)
		}
	}
	return projects, taskRows.Err()
}

func (s *Store) CreateTask(ctx context.Context, owner, projectID, name string) (Task, error) {
	return s.CreateTaskWithRuntime(ctx, owner, projectID, name, "pi", s.CompanyDefaultModel())
}

func (s *Store) CreateTaskWithEngine(ctx context.Context, owner, projectID, name, engine string) (Task, error) {
	return s.CreateTaskWithRuntime(ctx, owner, projectID, name, engine, s.CompanyDefaultModel())
}

func (s *Store) CreateTaskWithRuntime(ctx context.Context, owner, projectID, name, engine, modelID string) (Task, error) {
	o := CreationTaskObject(ctx)
	var objectErr error
	if o, objectErr = ValidateTaskObject(o.Type, o.ID); objectErr != nil {
		return Task{}, objectErr
	}
	if o.Type != "" {
		name = o.Name()
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 80 {
		return Task{}, errors.New("invalid task name")
	}
	if !supportedEngines[engine] {
		return Task{}, errors.New("invalid runtime engine")
	}
	if !s.ValidAgentModel(engine, modelID) {
		return Task{}, errors.New("invalid model id")
	}
	var projectKey string
	if err := s.db.QueryRowContext(ctx, `SELECT project_key FROM projects WHERE id=? AND owner=? AND archived_at IS NULL`, projectID, owner).Scan(&projectKey); err != nil {
		return Task{}, err
	}
	taskKey, err := newTaskKey(ctx, s.db, owner)
	if err != nil {
		return Task{}, err
	}
	t := Task{ID: randomID(), Key: taskKey, ProjectID: projectID, ProjectKey: projectKey, Name: name, Engine: engine, ModelID: modelID, ReasoningEffort: CreationReasoning(ctx, modelID), CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	t.ObjectType, t.ObjectID = o.Type, o.ID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO tasks(id, task_key, project_id, owner, name, engine, model_id, reasoning_effort, created_at) VALUES(?,?,?,?,?,?,?,?,?)`, t.ID, t.Key, t.ProjectID, owner, t.Name, t.Engine, t.ModelID, t.ReasoningEffort, t.CreatedAt); err != nil {
		return Task{}, err
	}
	if o.Type != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO task_objects(owner,task_id,object_type,object_id) VALUES(?,?,?,?)`, owner, t.ID, o.Type, o.ID); err != nil {
			return Task{}, err
		}
	}
	return t, tx.Commit()
}

func (s *Store) CreateProject(ctx context.Context, owner, name string) (Project, error) {
	return s.CreateProjectWithRuntime(ctx, owner, name, "pi", s.CompanyDefaultModel())
}

func (s *Store) CreateProjectWithEngine(ctx context.Context, owner, name, engine string) (Project, error) {
	return s.CreateProjectWithRuntime(ctx, owner, name, engine, s.CompanyDefaultModel())
}

func (s *Store) CreateProjectWithRuntime(ctx context.Context, owner, name, engine, modelID string) (Project, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 80 {
		return Project{}, errors.New("invalid project name")
	}
	if !supportedEngines[engine] {
		return Project{}, errors.New("invalid runtime engine")
	}
	if !s.ValidAgentModel(engine, modelID) {
		return Project{}, errors.New("invalid model id")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	projectKey, err := newProjectKey(ctx, tx, owner)
	if err != nil {
		return Project{}, err
	}
	taskKey, err := newTaskKey(ctx, tx, owner)
	if err != nil {
		return Project{}, err
	}
	project := Project{ID: randomID(), Key: projectKey, Name: name}
	task := Task{ID: randomID(), Key: taskKey, ProjectID: project.ID, ProjectKey: project.Key, Name: "任务 1", Engine: engine, ModelID: modelID, ReasoningEffort: CreationReasoning(ctx, modelID), CreatedAt: now}
	if _, err = tx.ExecContext(ctx, `INSERT INTO projects(id, project_key, owner, name, created_at) VALUES(?,?,?,?,?)`, project.ID, project.Key, owner, project.Name, now); err != nil {
		return Project{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO tasks(id, task_key, project_id, owner, name, engine, model_id, reasoning_effort, created_at) VALUES(?,?,?,?,?,?,?,?,?)`, task.ID, task.Key, task.ProjectID, owner, task.Name, task.Engine, task.ModelID, task.ReasoningEffort, task.CreatedAt); err != nil {
		return Project{}, err
	}
	if err := tx.Commit(); err != nil {
		return Project{}, err
	}
	project.Tasks = []Task{task}
	return project, nil
}

func (s *Store) RenameProject(ctx context.Context, owner, projectID, name string) (Project, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 80 {
		return Project{}, errors.New("invalid project name")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE projects SET name=? WHERE id=? AND owner=? AND archived_at IS NULL`, name, projectID, owner)
	if err != nil {
		return Project{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return Project{}, sql.ErrNoRows
	}
	var project Project
	err = s.db.QueryRowContext(ctx, `SELECT id, project_key, name FROM projects WHERE id=? AND owner=? AND archived_at IS NULL`, projectID, owner).Scan(&project.ID, &project.Key, &project.Name)
	if err != nil {
		return Project{}, err
	}
	project.Tasks, err = s.tasks(ctx, owner, projectID)
	return project, err
}

func (s *Store) RenameTask(ctx context.Context, owner, taskID, name string) (Task, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 80 {
		return Task{}, errors.New("invalid task name")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE tasks SET name=? WHERE id=? AND owner=?`, name, taskID, owner)
	if err != nil {
		return Task{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return Task{}, sql.ErrNoRows
	}
	return s.ResolveTask(ctx, owner, taskID)
}

func (s *Store) SetTaskModel(ctx context.Context, owner, taskID, modelID string) (Task, error) {
	task, err := s.ResolveTask(ctx, owner, taskID)
	if err != nil {
		return Task{}, err
	}
	if !s.ValidAgentModel(task.Engine, modelID) {
		return Task{}, errors.New("invalid model id")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE tasks SET model_id=?,reasoning_effort=? WHERE id=? AND owner=?`, modelID, s.reasoningEffortFor(modelID), taskID, owner)
	if err != nil {
		return Task{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return Task{}, sql.ErrNoRows
	}
	return s.ResolveTask(ctx, owner, taskID)
}

func (s *Store) SetTaskReasoning(ctx context.Context, owner, taskID, reasoningEffort string) (Task, error) {
	task, err := s.ResolveTask(ctx, owner, taskID)
	if err != nil {
		return Task{}, err
	}
	if !ValidReasoningEffortForEngine(task.Engine, reasoningEffort) {
		return Task{}, errors.New("invalid reasoning effort")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE tasks SET reasoning_effort=? WHERE id=? AND owner=?`, reasoningEffort, taskID, owner)
	if err != nil {
		return Task{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return Task{}, sql.ErrNoRows
	}
	return s.ResolveTask(ctx, owner, taskID)
}

func (s *Store) ResolveTask(ctx context.Context, owner, taskID string) (Task, error) {
	var task Task
	err := s.db.QueryRowContext(ctx, `SELECT t.id, t.task_key, t.project_id, p.project_key, t.name, t.engine, t.model_id, t.reasoning_effort, t.created_at,COALESCE((SELECT object_type FROM task_objects o WHERE o.task_id=t.id AND o.owner=t.owner),''),COALESCE((SELECT object_id FROM task_objects o WHERE o.task_id=t.id AND o.owner=t.owner),'') FROM tasks t JOIN projects p ON p.id=t.project_id WHERE t.id=? AND t.owner=? AND p.archived_at IS NULL`, taskID, owner).
		Scan(&task.ID, &task.Key, &task.ProjectID, &task.ProjectKey, &task.Name, &task.Engine, &task.ModelID, &task.ReasoningEffort, &task.CreatedAt, &task.ObjectType, &task.ObjectID)
	return task, err
}

func (s *Store) ListArchived(ctx context.Context, owner string) ([]ArchivedTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.task_key, t.project_id, p.project_key, t.name, t.engine, t.model_id, t.created_at,COALESCE((SELECT object_type FROM task_objects o WHERE o.task_id=t.id AND o.owner=t.owner),''),COALESCE((SELECT object_id FROM task_objects o WHERE o.task_id=t.id AND o.owner=t.owner),''), p.name, t.archived_at, p.archived_at IS NOT NULL FROM archived_tasks t JOIN projects p ON p.id=t.project_id WHERE t.owner=? AND t.archived_by_project=0 ORDER BY t.archived_at DESC, t.id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []ArchivedTask
	for rows.Next() {
		var task ArchivedTask
		if err := rows.Scan(&task.ID, &task.Key, &task.ProjectID, &task.ProjectKey, &task.Name, &task.Engine, &task.ModelID, &task.CreatedAt, &task.ObjectType, &task.ObjectID, &task.ProjectName, &task.ArchivedAt, &task.ProjectArchived); err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *Store) ResolveArchivedTask(ctx context.Context, owner, taskID string) (ArchivedTask, error) {
	var task ArchivedTask
	err := s.db.QueryRowContext(ctx, `SELECT t.id, t.task_key, t.project_id, p.project_key, t.name, t.engine, t.model_id, t.created_at,COALESCE((SELECT object_type FROM task_objects o WHERE o.task_id=t.id AND o.owner=t.owner),''),COALESCE((SELECT object_id FROM task_objects o WHERE o.task_id=t.id AND o.owner=t.owner),''), p.name, t.archived_at, p.archived_at IS NOT NULL FROM archived_tasks t JOIN projects p ON p.id=t.project_id WHERE t.id=? AND t.owner=? AND t.archived_by_project=0`, taskID, owner).
		Scan(&task.ID, &task.Key, &task.ProjectID, &task.ProjectKey, &task.Name, &task.Engine, &task.ModelID, &task.CreatedAt, &task.ObjectType, &task.ObjectID, &task.ProjectName, &task.ArchivedAt, &task.ProjectArchived)
	return task, err
}

func (s *Store) ListArchivedProjects(ctx context.Context, owner string) ([]ArchivedProject, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,project_key,name,archived_at FROM projects WHERE owner=? AND archived_at IS NOT NULL ORDER BY archived_at DESC,id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var projects []ArchivedProject
	for rows.Next() {
		var project ArchivedProject
		if err = rows.Scan(&project.ID, &project.Key, &project.Name, &project.ArchivedAt); err != nil {
			return nil, err
		}
		projects = append(projects, project)
	}
	return projects, rows.Err()
}

func (s *Store) ResolveArchivedProject(ctx context.Context, owner, projectID string) (ArchivedProject, error) {
	var project ArchivedProject
	err := s.db.QueryRowContext(ctx, `SELECT id,project_key,name,archived_at FROM projects WHERE id=? AND owner=? AND archived_at IS NOT NULL`, projectID, owner).
		Scan(&project.ID, &project.Key, &project.Name, &project.ArchivedAt)
	if err != nil {
		return project, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.task_key,t.project_id,p.project_key,t.name,t.engine,t.model_id,t.created_at,COALESCE((SELECT object_type FROM task_objects o WHERE o.task_id=t.id AND o.owner=t.owner),''),COALESCE((SELECT object_id FROM task_objects o WHERE o.task_id=t.id AND o.owner=t.owner),'') FROM archived_tasks t JOIN projects p ON p.id=t.project_id WHERE t.project_id=? AND t.owner=? AND t.archived_by_project=1 ORDER BY t.created_at,t.id`, projectID, owner)
	if err != nil {
		return project, err
	}
	defer rows.Close()
	for rows.Next() {
		var task Task
		if err = rows.Scan(&task.ID, &task.Key, &task.ProjectID, &task.ProjectKey, &task.Name, &task.Engine, &task.ModelID, &task.CreatedAt, &task.ObjectType, &task.ObjectID); err != nil {
			return project, err
		}
		project.Tasks = append(project.Tasks, task)
	}
	return project, rows.Err()
}

func (s *Store) ArchiveNavigationProject(ctx context.Context, owner, projectID string) (ArchivedProject, error) {
	if _, err := s.ResolveProject(ctx, owner, projectID); err != nil {
		return ArchivedProject{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ArchivedProject{}, err
	}
	defer tx.Rollback()
	archivedAt := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = tx.ExecContext(ctx, `INSERT INTO archived_tasks(id,task_key,project_id,owner,name,engine,model_id,reasoning_effort,created_at,archived_at,archived_by_project) SELECT id,task_key,project_id,owner,name,engine,model_id,reasoning_effort,created_at,?,1 FROM tasks WHERE project_id=? AND owner=?`, archivedAt, projectID, owner); err != nil {
		return ArchivedProject{}, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM tasks WHERE project_id=? AND owner=?`, projectID, owner); err != nil {
		return ArchivedProject{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE projects SET archived_at=? WHERE id=? AND owner=? AND archived_at IS NULL`, archivedAt, projectID, owner)
	if err != nil {
		return ArchivedProject{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ArchivedProject{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return ArchivedProject{}, err
	}
	return s.ResolveArchivedProject(ctx, owner, projectID)
}

func (s *Store) RestoreNavigationProject(ctx context.Context, owner, projectID string) (Project, error) {
	if _, err := s.ResolveArchivedProject(ctx, owner, projectID); err != nil {
		return Project{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO tasks(id,task_key,project_id,owner,name,engine,model_id,reasoning_effort,created_at) SELECT id,task_key,project_id,owner,name,engine,model_id,reasoning_effort,created_at FROM archived_tasks WHERE project_id=? AND owner=? AND archived_by_project=1`, projectID, owner); err != nil {
		return Project{}, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM archived_tasks WHERE project_id=? AND owner=? AND archived_by_project=1`, projectID, owner); err != nil {
		return Project{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE projects SET archived_at=NULL WHERE id=? AND owner=? AND archived_at IS NOT NULL`, projectID, owner)
	if err != nil {
		return Project{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return Project{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return Project{}, err
	}
	project, err := s.ResolveProject(ctx, owner, projectID)
	if err == nil {
		project.Tasks, err = s.tasks(ctx, owner, projectID)
	}
	return project, err
}

func (s *Store) DeleteArchivedProject(ctx context.Context, owner, projectID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM task_objects WHERE owner=? AND task_id IN (SELECT a.id FROM archived_tasks a JOIN projects p ON p.id=a.project_id WHERE p.id=? AND p.owner=? AND p.archived_at IS NOT NULL)`, owner, projectID, owner); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE id=? AND owner=? AND archived_at IS NOT NULL`, projectID, owner)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

func (s *Store) ArchiveTask(ctx context.Context, owner, taskID string) (ArchivedTask, error) {
	task, err := s.ResolveTask(ctx, owner, taskID)
	if err != nil {
		return ArchivedTask{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ArchivedTask{}, err
	}
	defer tx.Rollback()
	archivedAt := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = tx.ExecContext(ctx, `INSERT INTO archived_tasks(id, task_key, project_id, owner, name, engine, model_id, reasoning_effort, created_at, archived_at) SELECT id, task_key, project_id, owner, name, engine, model_id, reasoning_effort, created_at, ? FROM tasks WHERE id=? AND owner=?`, archivedAt, taskID, owner); err != nil {
		return ArchivedTask{}, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM tasks WHERE id=? AND owner=?`, taskID, owner)
	if err != nil {
		return ArchivedTask{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ArchivedTask{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return ArchivedTask{}, err
	}
	return s.ResolveArchivedTask(ctx, owner, task.ID)
}

func (s *Store) RestoreTask(ctx context.Context, owner, taskID string) (Task, error) {
	archived, err := s.ResolveArchivedTask(ctx, owner, taskID)
	if err != nil {
		return Task{}, err
	}
	if archived.ProjectArchived {
		return Task{}, ErrProjectArchived
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO tasks(id, task_key, project_id, owner, name,engine,model_id,reasoning_effort,created_at) SELECT id,task_key,project_id,owner,name,engine,model_id,reasoning_effort,created_at FROM archived_tasks WHERE id=? AND owner=?`, taskID, owner); err != nil {
		return Task{}, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM archived_tasks WHERE id=? AND owner=?`, taskID, owner)
	if err != nil {
		return Task{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return Task{}, sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return Task{}, err
	}
	return s.ResolveTask(ctx, owner, archived.ID)
}

func (s *Store) ArchiveNavigationTask(ctx context.Context, owner, taskID string) (ArchivedTask, error) {
	return s.ArchiveTask(ctx, owner, taskID)
}

func (s *Store) RestoreNavigationTask(ctx context.Context, owner, taskID string) (Task, error) {
	return s.RestoreTask(ctx, owner, taskID)
}

func (s *Store) DeleteArchivedTask(ctx context.Context, owner, taskID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM archived_tasks WHERE id=? AND owner=? AND archived_by_project=0`, taskID, owner)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM task_objects WHERE owner=? AND task_id=?`, owner, taskID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ensureDefault(ctx context.Context, owner string) error {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE owner=?`, owner).Scan(&count); err != nil || count > 0 {
		return err
	}
	engine, modelID, err := s.AgentSettings(ctx, owner)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	projectID, taskID := randomID(), randomID()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	projectKey, err := newProjectKey(ctx, tx, owner)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO projects(id, project_key, owner, name, created_at) VALUES(?,?,?,?,?)`, projectID, projectKey, owner, "项目 1", now); err != nil {
		return err
	}
	taskKey, err := newTaskKey(ctx, tx, owner)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO tasks(id, task_key, project_id, owner, name, engine, model_id, created_at) VALUES(?,?,?,?,?,?,?,?)`, taskID, taskKey, projectID, owner, "当前任务", engine, modelID, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) tasks(ctx context.Context, owner, projectID string) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.task_key, t.project_id, p.project_key, t.name, t.engine, t.model_id, t.reasoning_effort, t.created_at, COALESCE(o.object_type, ''), COALESCE(o.object_id, '')
		FROM tasks t
		JOIN projects p ON p.id=t.project_id
		LEFT JOIN task_objects o ON o.task_id=t.id AND o.owner=t.owner
		WHERE t.owner=? AND t.project_id=?
		ORDER BY t.created_at, t.id`, owner, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []Task
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.Key, &t.ProjectID, &t.ProjectKey, &t.Name, &t.Engine, &t.ModelID, &t.ReasoningEffort, &t.CreatedAt, &t.ObjectType, &t.ObjectID); err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func newProjectKey(ctx context.Context, q rowQuerier, owner string) (string, error) {
	for attempts := 0; attempts < 256; attempts++ {
		key := randomHex(2)
		var count int
		if err := q.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE owner=? AND project_key=?`, owner, key).Scan(&count); err != nil {
			return "", err
		}
		if count == 0 {
			return key, nil
		}
	}
	return "", errors.New("project key space exhausted")
}

func ensureProjectKeys(db *portableDB) error {
	hasProjectKey, err := hasColumn(db, "projects", "project_key")
	if err != nil {
		return err
	}
	if !hasProjectKey {
		if _, err := db.Exec(`ALTER TABLE projects ADD COLUMN project_key TEXT`); err != nil {
			return err
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, owner FROM projects WHERE project_key IS NULL OR length(project_key) != 4`)
	if err != nil {
		return err
	}
	type legacyProject struct{ id, owner string }
	var legacy []legacyProject
	for rows.Next() {
		var project legacyProject
		if err := rows.Scan(&project.id, &project.owner); err != nil {
			rows.Close()
			return err
		}
		legacy = append(legacy, project)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, project := range legacy {
		key, err := newProjectKey(context.Background(), tx, project.owner)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE projects SET project_key=? WHERE id=?`, key, project.id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS projects_owner_key_idx ON projects(owner, project_key)`); err != nil {
		return err
	}
	return tx.Commit()
}

func hasColumn(db *portableDB, table, column string) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func newTaskKey(ctx context.Context, q rowQuerier, owner string) (string, error) {
	for attempts := 0; attempts < 256; attempts++ {
		key := randomHex(2)
		var count int
		if err := q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM tasks WHERE owner=? AND task_key=?) + (SELECT count(*) FROM archived_tasks WHERE owner=? AND task_key=?)`, owner, key, owner, key).Scan(&count); err != nil {
			return "", err
		}
		if count == 0 {
			return key, nil
		}
	}
	return "", errors.New("task key space exhausted")
}

func ensureTaskKeys(db *portableDB) error {
	hasTaskKey, err := hasColumn(db, "tasks", "task_key")
	if err != nil {
		return err
	}
	if !hasTaskKey {
		if _, err := db.Exec(`ALTER TABLE tasks ADD COLUMN task_key TEXT`); err != nil {
			return err
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	missing, err := tx.Query(`SELECT id, owner FROM tasks WHERE task_key IS NULL OR length(task_key) != 4`)
	if err != nil {
		return err
	}
	type legacyTask struct{ id, owner string }
	var legacy []legacyTask
	for missing.Next() {
		var task legacyTask
		if err := missing.Scan(&task.id, &task.owner); err != nil {
			missing.Close()
			return err
		}
		legacy = append(legacy, task)
	}
	if err := missing.Close(); err != nil {
		return err
	}
	for _, task := range legacy {
		key, err := newTaskKey(context.Background(), tx, task.owner)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE tasks SET task_key=? WHERE id=?`, key, task.id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS tasks_owner_key_idx ON tasks(owner, task_key)`); err != nil {
		return err
	}
	return tx.Commit()
}

func randomID() string {
	return randomHex(16)
}

func randomHex(bytes int) string {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// ListDingTalkBoundTaskIDs exposes only binding presence for authorized tasks.
func (s *Store) ListDingTalkBoundTaskIDs(ctx context.Context, subject, owner string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT b.task_id FROM dingtalk_task_bindings b JOIN shared_task_registry r ON r.task_id=b.task_id WHERE r.owner_subject=? OR EXISTS (SELECT 1 FROM task_members m WHERE m.task_id=b.task_id AND m.member_subject=? AND m.revoked_at IS NULL) UNION SELECT task_id FROM dingtalk_personal_task_bindings WHERE owner=?`, subject, subject, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = true
	}
	return result, rows.Err()
}
