package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"tugantry/backend/internal/personalskillpolicy"
)

type SkillPackageFile struct {
	ModifiedAt string `json:"modifiedAt,omitempty"`
	Path       string `json:"path"`
	Data       []byte `json:"data"`
}
type SkillPackage struct {
	Action        string                       `json:"action,omitempty"`
	Name          string                       `json:"name,omitempty"`
	Files         []SkillPackageFile           `json:"files,omitempty"`
	Error         string                       `json:"error,omitempty"`
	PolicyVersion int                          `json:"policyVersion,omitempty"`
	FileCount     int                          `json:"fileCount,omitempty"`
	ContentBytes  int                          `json:"contentBytes,omitempty"`
	Reason        string                       `json:"reason,omitempty"`
	Details       *personalskillpolicy.Details `json:"details,omitempty"`
}

type PersonalSkillPolicyReader interface {
	PersonalSkillTransferPolicy(context.Context, string) (personalskillpolicy.Policy, error)
}

func (b *Bridge) PersonalSkillTransferPolicy(ctx context.Context, principal string) (personalskillpolicy.Policy, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.route(principal).BaseURL+"/v1/skills/transfer-policy", nil)
	if err != nil {
		return personalskillpolicy.Policy{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, "")
	resp, err := b.client.Do(req)
	if err != nil {
		return personalskillpolicy.Policy{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return personalskillpolicy.Legacy(), nil
	}
	if resp.StatusCode != http.StatusOK {
		return personalskillpolicy.Policy{}, fmt.Errorf("skill policy status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (16<<10)+1))
	if err != nil || len(raw) > 16<<10 {
		return personalskillpolicy.Policy{}, fmt.Errorf("invalid skill policy response")
	}
	var result struct {
		SupportedVersions []int `json:"supportedVersions"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return personalskillpolicy.Policy{}, fmt.Errorf("invalid skill policy response")
	}
	var selected personalskillpolicy.Policy
	for _, version := range result.SupportedVersions {
		if p, ok := personalskillpolicy.ForVersion(version); ok && p.Version > selected.Version {
			selected = p
		}
	}
	if selected.Version == 0 {
		return selected, fmt.Errorf("no shared skill policy")
	}
	return selected, nil
}

type PersonalSkillTransferer interface {
	TransferPersonalSkill(context.Context, string, SkillPackage) (SkillPackage, error)
}

func (b *Bridge) TransferPersonalSkill(ctx context.Context, principal string, input SkillPackage) (SkillPackage, error) {
	var result SkillPackage
	raw, err := json.Marshal(input)
	if err != nil {
		return result, err
	}
	version := input.PolicyVersion
	if version == 0 {
		version = 1
	}
	policy, ok := personalskillpolicy.ForVersion(version)
	if !ok || len(raw) > policy.MessageBytes {
		return result, fmt.Errorf("skill transfer message too large or unsupported")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+"/v1/skills/transfer", bytes.NewReader(raw))
	if err != nil {
		return result, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	req.Header.Set("Content-Type", "application/json")
	setRuntimeIdentityHeaders(ctx, req, "")
	resp, err := b.client.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return result, fmt.Errorf("skill transfer status %d", resp.StatusCode)
	}
	response, err := io.ReadAll(io.LimitReader(resp.Body, int64(policy.MessageBytes)+1))
	if err != nil || len(response) > policy.MessageBytes {
		return result, fmt.Errorf("invalid skill transfer response size")
	}
	if err := json.Unmarshal(response, &result); err != nil {
		return result, err
	}
	if version >= 2 && result.PolicyVersion != version {
		return SkillPackage{}, fmt.Errorf("skill transfer policy mismatch")
	}
	return result, nil
}

var _ PersonalSkillTransferer = (*Kubernetes)(nil)
var _ PersonalSkillTransferer = (*Bridge)(nil)

func (k *Kubernetes) TransferPersonalSkill(ctx context.Context, principal string, input SkillPackage) (SkillPackage, error) {
	name := runtimeName(principal)
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return SkillPackage{}, err
	}
	defer done()
	bridge, err := k.bridgeForRequest(ctx, principal, name)
	if err != nil {
		return SkillPackage{}, err
	}
	return bridge.TransferPersonalSkill(ctx, principal, input)
}

func (k *Kubernetes) PersonalSkillTransferPolicy(ctx context.Context, principal string) (personalskillpolicy.Policy, error) {
	name := runtimeName(principal)
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return personalskillpolicy.Policy{}, err
	}
	defer done()
	bridge, err := k.bridgeForRequest(ctx, principal, name)
	if err != nil {
		return personalskillpolicy.Policy{}, err
	}
	return bridge.PersonalSkillTransferPolicy(ctx, principal)
}

var _ PersonalSkillPolicyReader = (*Kubernetes)(nil)
var _ PersonalSkillPolicyReader = (*Bridge)(nil)
