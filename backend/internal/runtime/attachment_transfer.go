package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"tugantry/backend/internal/attachmentpolicy"
)

type AttachmentPolicy struct {
	State      string                  `json:"state"`
	Reason     string                  `json:"reason,omitempty"`
	Policy     attachmentpolicy.Policy `json:"policy"`
	Instance   string                  `json:"-"`
	Engine     string                  `json:"-"`
	Extensions []string                `json:"extensions"`
}
type AttachmentPolicyReader interface {
	TaskAttachmentPolicy(context.Context, string, TaskRef) (AttachmentPolicy, error)
}
type AttachmentStreamStore interface {
	CreateTaskAttachmentStream(context.Context, string, TaskRef, Attachment, io.Reader, AttachmentPolicy) (Attachment, error)
	OpenTaskAttachment(context.Context, string, TaskRef, string) (Attachment, io.ReadCloser, error)
}

func LegacyAttachmentPolicy(state string) AttachmentPolicy {
	return AttachmentPolicy{State: state, Policy: attachmentpolicy.Legacy(), Extensions: attachmentpolicy.Extensions()}
}
func (b *Bridge) attachmentHTTPRequest(ctx context.Context, principal string, task TaskRef, method, suffix string, body io.Reader) (*http.Request, error) {
	path := "/v1/projects/" + task.ProjectKey + "/tasks/" + task.Key + suffix
	req, err := http.NewRequestWithContext(ctx, method, b.route(principal).BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	req.Header.Set("X-TuGantry-Legacy-Task-ID", task.LegacyID)
	setRuntimeIdentityHeaders(ctx, req, task.OwnerUsername)
	return req, nil
}
func (b *Bridge) TaskAttachmentPolicy(ctx context.Context, principal string, task TaskRef) (AttachmentPolicy, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := b.attachmentHTTPRequest(ctx, principal, task, http.MethodGet, "/attachment-policy", nil)
	if err != nil {
		return AttachmentPolicy{}, err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return AttachmentPolicy{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return LegacyAttachmentPolicy("legacy"), nil
	}
	if resp.StatusCode != http.StatusOK {
		return AttachmentPolicy{}, &bridgeStatusError{status: resp.StatusCode}
	}
	var response struct {
		Version  int    `json:"version"`
		Instance string `json:"instance"`
		Engine   string `json:"engine"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&response) != nil {
		return AttachmentPolicy{}, errors.New("invalid attachment policy")
	}
	policy, ok := attachmentpolicy.ForVersion(response.Version)
	if !ok || len(response.Instance) != 48 || (response.Engine != "pi" && response.Engine != "codex") {
		return AttachmentPolicy{}, errors.New("invalid attachment policy")
	}
	if task.Engine != "" && response.Engine != task.Engine {
		return AttachmentPolicy{}, ErrRuntimeEngineMismatch
	}
	state := "legacy"
	if policy.Version >= 2 {
		state = "enhanced"
	}
	reason := ""
	if policy.Version < attachmentpolicy.Current().Version {
		reason = "runtime_update_required"
	}
	return AttachmentPolicy{State: state, Reason: reason, Policy: policy, Instance: response.Instance, Engine: response.Engine, Extensions: attachmentpolicy.Extensions()}, nil
}
func (b *Bridge) CreateTaskAttachmentStream(ctx context.Context, principal string, task TaskRef, metadata Attachment, body io.Reader, capability AttachmentPolicy) (Attachment, error) {
	if capability.State != "enhanced" || capability.Instance == "" {
		return Attachment{}, errors.New("attachment policy unconfirmed")
	}
	raw, err := json.Marshal(metadata)
	if err != nil || len(raw) > 4096 {
		return Attachment{}, errors.New("invalid attachment metadata")
	}
	req, err := b.attachmentHTTPRequest(ctx, principal, task, http.MethodPost, "/attachments", body)
	if err != nil {
		return Attachment{}, err
	}
	req.ContentLength = metadata.Size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-TuGantry-Attachment-Metadata", base64.RawURLEncoding.EncodeToString(raw))
	req.Header.Set("X-TuGantry-Attachment-Instance", capability.Instance)
	resp, err := b.client.Do(req)
	if err != nil {
		return Attachment{}, err
	} // Never replay via the legacy writer.
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return Attachment{}, decodeBridgeError(resp)
	}
	var result Attachment
	err = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result)
	return result, err
}
func (b *Bridge) OpenTaskAttachment(ctx context.Context, principal string, task TaskRef, id string) (Attachment, io.ReadCloser, error) {
	content, err := b.TaskAttachment(ctx, principal, task, id, false)
	if err != nil {
		return Attachment{}, nil, err
	}
	if content.Size <= 0 || content.Size > attachmentpolicy.MaxDocumentBytes() {
		return Attachment{}, nil, errors.New("invalid attachment size")
	}
	req, err := b.attachmentHTTPRequest(ctx, principal, task, http.MethodGet, "/attachments/"+id, nil)
	if err != nil {
		return Attachment{}, nil, err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return Attachment{}, nil, err
	}
	if resp.StatusCode != http.StatusOK || (resp.ContentLength >= 0 && resp.ContentLength != content.Size) || strings.Split(resp.Header.Get("Content-Type"), ";")[0] != content.MIMEType {
		resp.Body.Close()
		return Attachment{}, nil, fmt.Errorf("invalid attachment response: %d", resp.StatusCode)
	}
	return content.Attachment, resp.Body, nil
}
func (k *Kubernetes) TaskAttachmentPolicy(ctx context.Context, principal string, task TaskRef) (AttachmentPolicy, error) {
	// Discovery never calls startBridge/Ensure/PrepareWarm. No policy cache is
	// shared across employees, instances, engines or image generations.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil {
		return AttachmentPolicy{}, err
	}
	if status.State != "ready" {
		policy := LegacyAttachmentPolicy("unconfirmed")
		policy.Reason = "runtime_not_ready"
		return policy, nil
	}
	return k.runtimeBridge(runtimeName(principal)).TaskAttachmentPolicy(ctx, principal, task)
}
func (k *Kubernetes) CreateTaskAttachmentStream(ctx context.Context, principal string, task TaskRef, metadata Attachment, source io.Reader, capability AttachmentPolicy) (Attachment, error) {
	bridge, done, err := k.taskAttachmentBridge(ctx, principal, task)
	if err != nil {
		return Attachment{}, err
	}
	defer done()
	return bridge.CreateTaskAttachmentStream(ctx, principal, task, metadata, source, capability)
}

type attachmentLeaseReader struct {
	io.ReadCloser
	done func()
	once sync.Once
}

func (r *attachmentLeaseReader) Close() error {
	err := r.ReadCloser.Close()
	r.once.Do(r.done)
	return err
}
func (k *Kubernetes) OpenTaskAttachment(ctx context.Context, principal string, task TaskRef, id string) (Attachment, io.ReadCloser, error) {
	bridge, done, err := k.taskAttachmentBridge(ctx, principal, task)
	if err != nil {
		return Attachment{}, nil, err
	}
	metadata, reader, err := bridge.OpenTaskAttachment(ctx, principal, task, id)
	if err != nil {
		done()
		return Attachment{}, nil, err
	}
	return metadata, &attachmentLeaseReader{ReadCloser: reader, done: done}, nil
}
