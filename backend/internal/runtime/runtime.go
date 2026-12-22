package runtime

import (
	"context"
	"errors"
	"net/url"
	"time"
)

import (
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/xhsworker"
)

type readyRuntimeContextKey struct{}

// MarkRuntimeReady records that the trusted HTTP runtime gate verified the
// employee Pod immediately before dispatching the business handler.
func MarkRuntimeReady(ctx context.Context, principal string) context.Context {
	return context.WithValue(ctx, readyRuntimeContextKey{}, principal)
}

// RuntimeReady reports whether this request already passed the trusted runtime
// gate for the same employee. It must not be derived from browser input.
func RuntimeReady(ctx context.Context, principal string) bool {
	readyPrincipal, _ := ctx.Value(readyRuntimeContextKey{}).(string)
	return readyPrincipal != "" && readyPrincipal == principal
}

type Event struct {
	Sequence int64  `json:"seq,omitempty"`
	Type     string `json:"type"`
	Data     any    `json:"data,omitempty"`
}
type ModelSettings struct {
	Configured bool   `json:"configured"`
	Provider   string `json:"provider,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
}
type ModelConfig struct{ Provider, ModelID, APIKey string }
type SystemLLMConfig struct {
	Provider string   `json:"provider"`
	BaseURL  string   `json:"baseUrl"`
	ModelID  string   `json:"modelId"`
	Models   []string `json:"models"`
	APIKey   string   `json:"apiKey"`
}
type SystemLLMConfigurer interface {
	ConfigureSystemLLM(context.Context, SystemLLMConfig) error
}
type HistoryTurn struct {
	ID            string           `json:"id"`
	Kind          string           `json:"kind,omitempty"`
	Message       string           `json:"message"`
	Attachments   []Attachment     `json:"attachments,omitempty"`
	Events        []Event          `json:"events"`
	CreatedAt     string           `json:"createdAt"`
	Engine        string           `json:"engine,omitempty"`
	ActorUsername string           `json:"actorUsername,omitempty"`
	InputDigest   string           `json:"inputDigest,omitempty"`
	DetailCursor  string           `json:"detailCursor,omitempty"`
	ContentCursor string           `json:"contentCursor,omitempty"`
	InputCursor   string           `json:"inputCursor,omitempty"`
	ReadCursor    string           `json:"readCursor,omitempty"`
	Fragment      *HistoryFragment `json:"fragment,omitempty"`
}
type HistoryFragment struct {
	Position int `json:"position"`
}
type ContextUsage struct {
	UsedTokens       *int   `json:"usedTokens"`
	ContextWindow    int    `json:"contextWindow"`
	AutoCompactLimit *int   `json:"autoCompactLimit,omitempty"`
	SystemTokens     *int   `json:"systemTokens,omitempty"`
	Estimated        bool   `json:"estimated,omitempty"`
	Percent          *int   `json:"percent"`
	State            string `json:"state"`
	UpdatedAt        string `json:"updatedAt,omitempty"`
}

type HistoryPage struct {
	Turns         []HistoryTurn `json:"turns"`
	NextCursor    string        `json:"nextCursor,omitempty"`
	HasMore       bool          `json:"hasMore"`
	Pagination    string        `json:"pagination,omitempty"`
	FormatVersion int           `json:"formatVersion,omitempty"`
	State         string        `json:"state,omitempty"`
	Snapshot      string        `json:"snapshot,omitempty"`
	ContextUsage  *ContextUsage `json:"contextUsage,omitempty"`
}

// MaxTaskAttachmentBytes bounds composer uploads and their binary readback.
// Provider-specific image/OCR limits remain independent of task file storage.
const MaxTaskAttachmentBytes = 15 * 1024 * 1024

type Attachment struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	MIMEType      string `json:"mimeType"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	Size          int64  `json:"size"`
	URL           string `json:"url,omitempty"`
	ActualFormat  string `json:"actualFormat,omitempty"`
	TextEncoding  string `json:"textEncoding,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	FormatVersion int    `json:"formatVersion,omitempty"`
}
type AttachmentContent struct {
	Attachment
	Data []byte `json:"-"`
}
type TaskRef struct {
	ProjectKey          string
	Key                 string
	LegacyID            string
	Engine              string
	ModelID             string
	OwnerUsername       string
	Actor               string
	ActorUsername       string
	ExecutionProfile    string
	DisabledSkills      []string
	Attachments         []Attachment
	HistoryBefore       string
	HistoryPaginated    bool
	HistoryFormat       int
	HistoryDetail       bool
	HistoryPreferV3     bool
	HistorySection      string
	HistoryLegacyStrict bool
	TraceID             string
	RunID               string
	AfterSequence       int64
}
type DingTalkAuthSettings struct {
	State           string `json:"state"`
	VerificationURI string `json:"verificationUri,omitempty"`
	UserCode        string `json:"userCode,omitempty"`
	ExpiresAt       string `json:"expiresAt,omitempty"`
	CorpName        string `json:"corpName,omitempty"`
	UserName        string `json:"userName,omitempty"`
	Error           string `json:"error,omitempty"`
}
type OpenAIAuthSettings struct {
	State           string `json:"state"`
	VerificationURI string `json:"verificationUri,omitempty"`
	UserCode        string `json:"userCode,omitempty"`
	LoginID         string `json:"loginId,omitempty"`
	Email           string `json:"email,omitempty"`
	PlanType        string `json:"planType,omitempty"`
}
type XiaohongshuAuthSettings struct {
	SMSDispatch     *xhsworker.SMSDispatch `json:"smsDispatch,omitempty"`
	AuthorizationID string                 `json:"authorizationId,omitempty"`
	State           string                 `json:"state"`
	QRImage         string                 `json:"qrImage,omitempty"`
	ExpiresAt       string                 `json:"expiresAt,omitempty"`
	Error           string                 `json:"error,omitempty"`
	Stage           string                 `json:"stage,omitempty"`
}
type GiteaAuthSettings struct {
	State    string `json:"state"`
	Username string `json:"username,omitempty"`
}
type SCMProjectSettings struct {
	Connected              bool            `json:"connected"`
	RepositoryURL          string          `json:"repositoryUrl,omitempty"`
	Branch                 string          `json:"branch,omitempty"`
	ProjectBranch          string          `json:"projectBranch,omitempty"`
	Revision               string          `json:"revision,omitempty"`
	WorktreeState          string          `json:"worktreeState,omitempty"`
	Committed              bool            `json:"committed,omitempty"`
	ChangeKey              string          `json:"changeKey,omitempty"`
	SourceBranch           string          `json:"sourceBranch,omitempty"`
	TargetBranch           string          `json:"targetBranch,omitempty"`
	PullRequestTitle       string          `json:"pullRequestTitle,omitempty"`
	PullRequestDescription string          `json:"pullRequestDescription,omitempty"`
	PullRequest            *SCMPullRequest `json:"pullRequest,omitempty"`
}
type SCMPullRequestConfirmation struct {
	ChangeKey   string `json:"changeKey"`
	Title       string `json:"title"`
	Description string `json:"description"`
}
type SCMPullRequest struct {
	ID           int    `json:"id"`
	Title        string `json:"title"`
	State        string `json:"state"`
	SourceBranch string `json:"sourceBranch"`
	TargetBranch string `json:"targetBranch"`
	URL          string `json:"url"`
}
type RuntimeStatus struct {
	AttemptID string `json:"attemptId,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
	Message   string `json:"message,omitempty"`
	State     string `json:"state"`
	Progress  int    `json:"progress"`
}
type WorkspaceProjectUsage struct {
	ID       string `json:"id,omitempty"`
	Key      string `json:"key"`
	Name     string `json:"name"`
	Archived bool   `json:"archived"`
	Bytes    int64  `json:"bytes"`
}
type WorkspaceStorageSummary struct {
	Available       bool    `json:"available"`
	State           string  `json:"state,omitempty"`
	UsedBytes       int64   `json:"usedBytes"`
	AvailableBytes  int64   `json:"availableBytes"`
	TotalBytes      int64   `json:"totalBytes"`
	MinFreeBytes    int64   `json:"minFreeBytes,omitempty"`
	UsageRatio      float64 `json:"usageRatio"`
	Level           string  `json:"level,omitempty"`
	AuthoritativeFS bool    `json:"authoritativeFs,omitempty"`
}
type WorkspaceUsage struct {
	UsedBytes             int64                   `json:"usedBytes"`
	DevelopmentCacheBytes int64                   `json:"developmentCacheBytes"`
	TotalBytes            int64                   `json:"totalBytes"`
	AvailableBytes        *int64                  `json:"availableBytes,omitempty"`
	MinFreeBytes          int64                   `json:"minFreeBytes,omitempty"`
	UsageRatio            float64                 `json:"usageRatio,omitempty"`
	Level                 string                  `json:"level,omitempty"`
	SkillsBytes           int64                   `json:"skillsBytes,omitempty"`
	OtherBytes            int64                   `json:"otherBytes,omitempty"`
	ScanTruncated         bool                    `json:"scanTruncated,omitempty"`
	Projects              []WorkspaceProjectUsage `json:"projects,omitempty"`
}
type Skill struct {
	RecentUses    int    `json:"recentUses"`
	Origin        string `json:"origin,omitempty"`
	RelativePath  string `json:"relativePath,omitempty"`
	ContentHash   string `json:"contentHash,omitempty"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	CLI           string `json:"cli"`
	Version       string `json:"version"`
	VersionSource string `json:"versionSource"`
	Description   string `json:"description"`
	Availability  string `json:"availability"`
	Available     bool   `json:"available"`
	UserEnabled   bool   `json:"userEnabled"`
	Enabled       bool   `json:"enabled"`
}
type BrowserRequest struct {
	Session        string   `json:"session"`
	Argv           []string `json:"argv"`
	Artifact       bool     `json:"artifact,omitempty"`
	DocumentBase64 string   `json:"documentBase64,omitempty"`
}
type BrowserResult struct {
	ExitCode          int    `json:"exitCode"`
	Stdout            string `json:"stdout,omitempty"`
	Stderr            string `json:"stderr,omitempty"`
	Truncated         bool   `json:"truncated,omitempty"`
	ArtifactBase64    string `json:"artifactBase64,omitempty"`
	ArtifactMediaType string `json:"artifactMediaType,omitempty"`
}

type TaskHistorian interface {
	TaskHistory(context.Context, string, TaskRef) (HistoryPage, error)
}
type TaskMemberMessenger interface {
	AppendTaskMemberMessage(context.Context, string, TaskRef, string, string) (HistoryTurn, error)
}
type TaskPrompter interface {
	PromptTask(context.Context, string, TaskRef, string, func(Event) error) error
}
type TaskReplacer interface {
	ReplaceLatestTask(context.Context, string, TaskRef, string, func(Event) error) error
}
type TaskAborter interface {
	AbortTask(context.Context, string, TaskRef) error
}
type TaskSteerer interface {
	SteerTask(context.Context, string, TaskRef, string, string) error
}
type TaskRunObserver interface {
	ObserveTaskRun(context.Context, string, TaskRef, func(Event) error) error
}
type TaskRunSubscriber interface {
	ResumeTask(context.Context, string, TaskRef, func(Event) error) error
}
type RuntimeActivityExtender interface {
	ExtendRuntimeActivity(context.Context, string, time.Duration) error
}
type TaskAttachmentStore interface {
	CreateTaskAttachment(context.Context, string, TaskRef, Attachment, []byte) (Attachment, error)
	TaskAttachment(context.Context, string, TaskRef, string, bool) (AttachmentContent, error)
	DeleteTaskAttachment(context.Context, string, TaskRef, string) error
}
type TaskArchiver interface {
	ArchiveTask(context.Context, string, TaskRef) error
	RestoreTask(context.Context, string, TaskRef) error
}
type DingTalkAuthorizer interface {
	DingTalkAuthorization(context.Context, string) (DingTalkAuthSettings, error)
	StartDingTalkAuthorization(context.Context, string) (DingTalkAuthSettings, error)
}
type OpenAIAuthorizer interface {
	OpenAIAuthorization(context.Context, string) (OpenAIAuthSettings, error)
	StartOpenAIAuthorization(context.Context, string) (OpenAIAuthSettings, error)
	RemoveOpenAIAuthorization(context.Context, string) error
}
type DingTalkStaffDirectory interface {
	DingTalkStaffEmail(context.Context, string, string) (string, error)
}
type XiaohongshuAuthorizer interface {
	XiaohongshuAuthorization(context.Context, string) (XiaohongshuAuthSettings, error)
	StartXiaohongshuAuthorization(context.Context, string) (XiaohongshuAuthSettings, error)
}
type XiaohongshuObserver interface {
	XiaohongshuAuthorizationObservation(context.Context, string, string) (xhsworker.AuthObservation, error)
}
type XiaohongshuSMSVerifier interface {
	SubmitXiaohongshuSMS(context.Context, string, xhsworker.SMSSubmissionRequest) (xhsworker.SMSSubmission, error)
}
type GiteaAuthorizer interface {
	GiteaAuthorization(context.Context, string) (GiteaAuthSettings, error)
	ConfigureGiteaAuthorization(context.Context, string, string, string) error
	GiteaCredentials(context.Context, string) (string, string, error)
}
type TaskAdminRuntimeAuthenticator interface {
	AuthenticateTaskAdminRuntime(context.Context, string, string) bool
}

type SCMRuntimeAuthenticator interface {
	AuthenticateSCMRuntime(context.Context, string, string) bool
	AuthenticateSCMGitTicket(context.Context, string) (SCMGitTicket, bool)
}
type SCMProjectManager interface {
	SCMProjectStatus(context.Context, string, string) (SCMProjectSettings, error)
	ImportSCMProject(context.Context, string, string, string, string, string, string) (SCMProjectSettings, error)
	PullSCMProject(context.Context, string, string, string, string, string) (SCMProjectSettings, error)
	PrepareSCMPullRequest(context.Context, string, string, string, string, string) (SCMProjectSettings, error)
	SubmitSCMProject(context.Context, string, string, SCMPullRequestConfirmation, string, string, string) (SCMProjectSettings, error)
}
type RuntimeWarmPreparer interface {
	PrepareWarm(context.Context, string) (RuntimeStatus, error)
}

type RuntimeInitializer interface {
	Warm(context.Context, string) error
	RuntimeStatus(context.Context, string) (RuntimeStatus, error)
}
type RuntimeEngineController interface {
	RuntimeEngine(context.Context, string) (string, error)
	SwitchRuntimeEngine(context.Context, string, string) error
}
type RuntimeRequestGate interface {
	BeginRuntimeRequest(context.Context, string) (RuntimeStatus, func(), error)
}
type WorkspaceUsageProvider interface {
	WorkspaceUsage(context.Context, string) (WorkspaceUsage, error)
}
type WorkspaceStorageSummaryProvider interface {
	WorkspaceStorageSummary(context.Context, string) (WorkspaceStorageSummary, error)
}
type DevelopmentCacheManager interface {
	ClearDevelopmentCache(context.Context, string) (WorkspaceUsage, error)
}
type LiteLLMKeyRotationPreparer interface {
	PrepareLiteLLMKeyRotation(context.Context, string) error
}
type ProjectFileBrowser interface {
	PrepareProjectFiles(context.Context, string, string, string) error
	ProjectFilesEndpoint(string) *url.URL
}
type SkillCataloger interface {
	Skills(context.Context, string, string) ([]Skill, error)
}
type DreaminaRuntimeAuthenticator interface {
	AuthenticateDreaminaRuntime(context.Context, string, string) bool
}
type OCRRuntimeAuthenticator interface {
	AuthenticateOCRRuntime(context.Context, string, string) bool
}
type MediaRuntimeAuthenticator interface {
	AuthenticateMediaRuntime(context.Context, string, string) bool
}

type MarkItDownRuntimeAuthenticator interface {
	AuthenticateMarkItDownRuntime(context.Context, string, string) bool
}

type ChartRuntimeAuthenticator interface {
	AuthenticateChartRuntime(context.Context, string, string) bool
}

type XiaohongshuRuntimeAuthenticator interface {
	AuthenticateXiaohongshuRuntime(context.Context, string, string) bool
	ExecuteXiaohongshu(context.Context, string, xhsworker.ExecuteRequest) (xhsworker.ExecuteResult, error)
}
type QichachaRuntime interface {
	AuthenticateQichachaRuntime(context.Context, string, string) bool
	ExecuteQichacha(context.Context, string, toolworker.Request) (toolworker.Result, error)
}
type GCXRuntime interface {
	AuthenticateGCXRuntime(context.Context, string, string) bool
	ExecuteGCX(context.Context, string, toolworker.Request) (toolworker.Result, error)
}
type ZhihuRuntime interface {
	AuthenticateZhihuRuntime(context.Context, string, string) bool
}

type WeComRuntime interface {
	AuthenticateWeComRuntime(context.Context, string, string) bool
	ExecuteWeCom(context.Context, string, toolworker.Request) (toolworker.Result, error)
	ExecuteWeComFile(context.Context, string, toolworker.FileRequest) (toolworker.Result, error)
}
type BrowserRuntime interface {
	AuthenticateBrowserRuntime(context.Context, string, string) bool
	ExecuteBrowser(context.Context, string, BrowserRequest) (BrowserResult, error)
}
type PluginAuthorizer interface {
	AuthenticatePluginRuntime(context.Context, string, string) bool
}

var ErrModelNotConfigured = errors.New("model not configured")
var ErrRuntimeBusy = errors.New("runtime busy")
var ErrRuntimeEngineMismatch = errors.New("runtime engine mismatch")
var ErrRuntimeStreamInterrupted = errors.New("runtime resumable stream interrupted")
var ErrRuntimeUnavailable = errors.New("runtime unavailable")
var ErrTaskRunFinished = errors.New("task run finished")
var ErrTaskNotRunning = errors.New("task not running")
var ErrWorkspaceDiskFull = errors.New("workspace disk full")

type Agent interface {
	Prompt(context.Context, string, string, func(Event) error) error
	Health(context.Context) error
	Model(context.Context, string) (ModelSettings, error)
	ConfigureModel(context.Context, string, ModelConfig) error
}
