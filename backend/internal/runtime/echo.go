package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"tugantry/backend/internal/attachmentpolicy"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

var echoProjectIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var echoProjectKeyPattern = regexp.MustCompile(`^[a-f0-9]{4}$`)

type Echo struct {
	filesRoot               string
	filesEndpoint           *url.URL
	attachmentPolicyVersion int
	attachmentInstance      string
	mu                      sync.Mutex
	memberChats             map[string][]HistoryTurn
	attachments             map[string]AttachmentContent
}

func NewEcho(filesRoot, rawFilesEndpoint string) (*Echo, error) {
	var instanceRaw [24]byte
	_, _ = rand.Read(instanceRaw[:])
	echo := &Echo{
		filesRoot:               filepath.Clean(filesRoot),
		attachmentPolicyVersion: attachmentpolicy.Current().Version,
		attachmentInstance:      hex.EncodeToString(instanceRaw[:]),
		memberChats:             map[string][]HistoryTurn{},
		attachments:             map[string]AttachmentContent{},
	}
	if filesRoot == "" {
		echo.filesRoot = ""
		return echo, nil
	}
	endpoint, err := url.Parse(rawFilesEndpoint)
	if err != nil || endpoint.Scheme == "" || endpoint.Host == "" {
		return nil, fmt.Errorf("invalid echo project file browser URL %q", rawFilesEndpoint)
	}
	echo.filesEndpoint = endpoint
	return echo, nil
}

func (e *Echo) SetAttachmentPolicyVersion(version int) {
	if _, ok := attachmentpolicy.ForVersion(version); ok {
		e.attachmentPolicyVersion = version
	}
}

func (e *Echo) TaskAttachmentPolicy(_ context.Context, _ string, task TaskRef) (AttachmentPolicy, error) {
	version := e.attachmentPolicyVersion
	if version <= 0 {
		version = attachmentpolicy.Current().Version
	}
	policy, ok := attachmentpolicy.ForVersion(version)
	if !ok {
		return LegacyAttachmentPolicy("legacy"), nil
	}
	engine := task.Engine
	if engine != "pi" && engine != "codex" {
		engine = "pi"
	}
	if policy.Version < 2 {
		return LegacyAttachmentPolicy("legacy"), nil
	}
	reason := ""
	if policy.Version < attachmentpolicy.Current().Version {
		reason = "runtime_update_required"
	}
	return AttachmentPolicy{
		State:      "enhanced",
		Reason:     reason,
		Policy:     policy,
		Instance:   e.attachmentInstance,
		Engine:     engine,
		Extensions: attachmentpolicy.Extensions(),
	}, nil
}

func (e *Echo) CreateTaskAttachmentStream(ctx context.Context, principal string, task TaskRef, metadata Attachment, body io.Reader, capability AttachmentPolicy) (Attachment, error) {
	if capability.State != "enhanced" {
		return Attachment{}, errors.New("attachment policy unconfirmed")
	}
	limit := capability.Policy.DocumentBytes
	if limit <= 0 {
		limit = attachmentpolicy.MaxDocumentBytes()
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return Attachment{}, err
	}
	if int64(len(data)) > limit {
		return Attachment{}, errors.New("attachment_too_large")
	}
	return e.CreateTaskAttachment(ctx, principal, task, metadata, data)
}

func (e *Echo) OpenTaskAttachment(ctx context.Context, principal string, task TaskRef, attachmentID string) (Attachment, io.ReadCloser, error) {
	content, err := e.TaskAttachment(ctx, principal, task, attachmentID, true)
	if err != nil {
		return Attachment{}, nil, err
	}
	return content.Attachment, io.NopCloser(bytes.NewReader(content.Data)), nil
}

func (e *Echo) CreateTaskAttachment(_ context.Context, principal string, task TaskRef, metadata Attachment, data []byte) (Attachment, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Attachment{}, err
	}
	metadata.ID = hex.EncodeToString(raw[:])
	metadata.Size = int64(len(data))
	e.mu.Lock()
	e.attachments[principal+"/"+task.LegacyID+"/"+metadata.ID] = AttachmentContent{Attachment: metadata, Data: append([]byte(nil), data...)}
	e.mu.Unlock()
	return metadata, nil
}

func (e *Echo) TaskAttachment(_ context.Context, principal string, task TaskRef, attachmentID string, includeData bool) (AttachmentContent, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	content, ok := e.attachments[principal+"/"+task.LegacyID+"/"+attachmentID]
	if !ok {
		return AttachmentContent{}, errors.New("attachment_not_found")
	}
	if !includeData {
		content.Data = nil
	}
	return content, nil
}

func (e *Echo) DeleteTaskAttachment(_ context.Context, principal string, task TaskRef, attachmentID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	key := principal + "/" + task.LegacyID + "/" + attachmentID
	if _, ok := e.attachments[key]; !ok {
		return errors.New("attachment_not_found")
	}
	delete(e.attachments, key)
	return nil
}

func (e *Echo) PrepareProjectFiles(_ context.Context, _ string, projectID, projectKey string) error {
	if e.filesRoot == "" || e.filesEndpoint == nil {
		return fmt.Errorf("echo project file browser is not configured")
	}
	if !echoProjectIDPattern.MatchString(projectID) || !echoProjectKeyPattern.MatchString(projectKey) {
		return fmt.Errorf("invalid echo project identity")
	}
	projectsRoot := filepath.Join(e.filesRoot, "projects")
	projectRoot := filepath.Join(projectsRoot, projectKey)
	aliasesRoot := filepath.Join(projectsRoot, ".tugantry-browser")
	if err := os.MkdirAll(projectRoot, 0o750); err != nil {
		return fmt.Errorf("create echo project directory: %w", err)
	}
	if err := os.MkdirAll(aliasesRoot, 0o750); err != nil {
		return fmt.Errorf("create echo file browser directory: %w", err)
	}
	alias := filepath.Join(aliasesRoot, projectID)
	target := filepath.Join("..", projectKey)
	info, err := os.Lstat(alias)
	if err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("echo project alias is not a symlink")
		}
		current, readErr := os.Readlink(alias)
		if readErr != nil || current != target {
			return fmt.Errorf("echo project alias target mismatch")
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("inspect echo project alias: %w", err)
	}
	if err = os.Symlink(target, alias); err != nil {
		return fmt.Errorf("create echo project alias: %w", err)
	}
	return nil
}

func (e *Echo) ProjectFilesEndpoint(string) *url.URL { return e.filesEndpoint }

func (*Echo) Warm(context.Context, string) error { return nil }
func (*Echo) RuntimeStatus(context.Context, string) (RuntimeStatus, error) {
	return RuntimeStatus{State: "ready", Progress: 100}, nil
}
func (e *Echo) WorkspaceUsage(context.Context, string) (WorkspaceUsage, error) {
	const totalBytes = int64(10 * 1024 * 1024 * 1024)
	var usedBytes int64
	if e.filesRoot == "" {
		return WorkspaceUsage{TotalBytes: totalBytes}, nil
	}
	err := filepath.Walk(e.filesRoot, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			usedBytes += info.Size()
		}
		return nil
	})
	if err != nil {
		return WorkspaceUsage{}, fmt.Errorf("measure echo workspace usage: %w", err)
	}
	return WorkspaceUsage{UsedBytes: usedBytes, TotalBytes: totalBytes}, nil
}
func (e *Echo) ClearDevelopmentCache(ctx context.Context, principal string) (WorkspaceUsage, error) {
	return e.WorkspaceUsage(ctx, principal)
}
func (*Echo) ArchiveTask(context.Context, string, TaskRef) error { return nil }
func (*Echo) RestoreTask(context.Context, string, TaskRef) error { return nil }
func (*Echo) Skills(_ context.Context, _ string, modelID string) ([]Skill, error) {
	return echoSkillCatalog(modelID)
}

func (*Echo) XiaohongshuAuthorization(context.Context, string) (XiaohongshuAuthSettings, error) {
	return XiaohongshuAuthSettings{State: "not_authorized"}, nil
}
func (*Echo) StartXiaohongshuAuthorization(context.Context, string) (XiaohongshuAuthSettings, error) {
	return XiaohongshuAuthSettings{State: "pending", QRImage: "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=", ExpiresAt: time.Now().Add(4 * time.Minute).UTC().Format(time.RFC3339)}, nil
}
func (*Echo) PrepareLiteLLMKeyRotation(context.Context, string) error                 { return nil }
func (*Echo) Health(context.Context) error                                            { return nil }
func (*Echo) Model(context.Context, string) (ModelSettings, error) {
	return ModelSettings{Configured: true, Provider: "echo", ModelID: "echo"}, nil
}
func (*Echo) ConfigureModel(context.Context, string, ModelConfig) error { return nil }
func (e *Echo) TaskHistory(_ context.Context, principal string, task TaskRef) (HistoryPage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !task.HistoryPaginated {
		return HistoryPage{Turns: append([]HistoryTurn(nil), e.memberChats[principal+"/"+task.LegacyID]...)}, nil
	}
	turns := e.memberChats[principal+"/"+task.LegacyID]
	if task.HistoryDetail {
		return HistoryPage{}, ErrInvalidHistoryCursor
	}
	page, err := PaginateHistory(turns, task.HistoryBefore)
	if err == nil && task.HistoryFormat == 2 {
		page.FormatVersion, page.Pagination, page.Snapshot = 2, "cursor-v2", fmt.Sprintf("echo-%d", len(turns))
		page.State = "empty"
		if len(page.Turns) != 0 {
			page.State = "ready"
		}
	}
	return page, err
}
func (e *Echo) AppendTaskMemberMessage(_ context.Context, principal string, task TaskRef, actorUsername, message string) (HistoryTurn, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	saved := HistoryTurn{
		ID: fmt.Sprintf("chat-%d", time.Now().UnixNano()), Kind: "chat", Message: message,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), ActorUsername: actorUsername,
	}
	key := principal + "/" + task.LegacyID
	e.memberChats[key] = append(e.memberChats[key], saved)
	return saved, nil
}
func (e *Echo) PromptTask(ctx context.Context, principal string, _ TaskRef, prompt string, emit func(Event) error) error {
	return e.Prompt(ctx, principal, prompt, emit)
}
func (e *Echo) ReplaceLatestTask(ctx context.Context, principal string, _ TaskRef, prompt string, emit func(Event) error) error {
	return e.Prompt(ctx, principal, prompt, emit)
}
func (*Echo) Prompt(ctx context.Context, principal, prompt string, emit func(Event) error) error {
	events := []Event{
		{Type: "status", Data: map[string]string{"state": "running"}},
		{Type: "thinking_start", Data: map[string]any{}},
		{Type: "thinking_delta", Data: "先理解用户请求。"},
		{Type: "thinking_delta", Data: "接下来读取本地示例文件。"},
		{Type: "thinking_end", Data: map[string]any{}},
		{Type: "tool_start", Data: map[string]any{"id": "local-read-1", "name": "read", "summary": "/workspace/README.md"}},
		{Type: "tool_update", Data: map[string]any{"id": "local-read-1", "name": "read", "output": "# Local fixture\nTuGantry Docker development environment", "state": "running"}},
		{Type: "tool_end", Data: map[string]any{"id": "local-read-1", "name": "read", "output": "# Local fixture\nTuGantry Docker development environment", "state": "completed"}},
		{Type: "text_delta", Data: "已经读取示例文件，接下来继续执行验证。"},
		{Type: "thinking_start", Data: map[string]any{}},
		{Type: "thinking_delta", Data: "文件读取完成，继续执行一个安全的示例命令。"},
		{Type: "thinking_end", Data: map[string]any{}},
		{Type: "tool_start", Data: map[string]any{"id": "local-bash-1", "name": "bash", "summary": "printf 'local runtime ready\\n'"}},
		{Type: "tool_end", Data: map[string]any{"id": "local-bash-1", "name": "bash", "output": "local runtime ready\n", "state": "completed"}},
		{Type: "thinking_start", Data: map[string]any{}},
		{Type: "thinking_delta", Data: "示例步骤已经完成，准备生成最终回答。"},
		{Type: "thinking_end", Data: map[string]any{}},
		{Type: "text_delta", Data: "本地开发回显："},
		{Type: "text_delta", Data: prompt},
		{Type: "done", Data: map[string]string{"reason": "complete"}},
	}
	for _, event := range events {
		if err := emitEchoEvent(ctx, event, emit); err != nil {
			return err
		}
	}
	return nil
}

func emitEchoEvent(ctx context.Context, event Event, emit func(Event) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(80 * time.Millisecond):
		return emit(event)
	}
}
