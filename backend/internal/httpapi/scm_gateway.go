package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"tugantry/backend/internal/runtime"
)

var (
	scmUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	scmBranchName      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
	scmChangeKey       = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func validSCMInput(username, token string) bool {
	return scmUsernamePattern.MatchString(username) && len(token) >= 8 && len(token) <= 4096 &&
		strings.TrimSpace(token) == token && !strings.ContainsAny(token, "\r\n\x00")
}

func validSCMBranch(value string) bool {
	return scmBranchName.MatchString(value) && !strings.Contains(value, "..") && !strings.Contains(value, "//") && !strings.HasSuffix(value, ".") && !strings.HasSuffix(value, "/")
}

func scmEmployeeProjectBranch(username string) string {
	if !scmUsernamePattern.MatchString(username) {
		return ""
	}
	return "feature/" + strings.ToLower(username)
}

func validatePullRequestPreparation(result runtime.SCMProjectSettings, username, _ string) error {
	expectedSource := scmEmployeeProjectBranch(username)
	if !result.Connected || result.RepositoryURL == "" || result.TargetBranch != result.Branch || !validSCMBranch(result.SourceBranch) || !validSCMBranch(result.TargetBranch) ||
		expectedSource == "" || result.ProjectBranch != expectedSource || result.SourceBranch != expectedSource || !scmChangeKey.MatchString(result.ChangeKey) ||
		strings.TrimSpace(result.PullRequestTitle) != result.PullRequestTitle ||
		len(result.PullRequestTitle) < 1 || len(result.PullRequestTitle) > 120 || strings.ContainsAny(result.PullRequestTitle, "\r\n\x00") ||
		strings.TrimSpace(result.PullRequestDescription) != result.PullRequestDescription || len(result.PullRequestDescription) < 1 || len(result.PullRequestDescription) > 8000 || strings.ContainsRune(result.PullRequestDescription, '\x00') {
		return errors.New("invalid_scm_pr_description")
	}
	return nil
}

func safeSCMError(err error) string {
	if err == nil {
		return "scm_operation_failed"
	}
	switch err.Error() {
	case "project_already_initialized", "project_default_branch_unavailable", "project_default_branch_conflict", "invalid_domain_username", "domain_username_required":
		return err.Error()
	default:
		return "scm_operation_failed"
	}
}

func doSCMJSON(ctxRequest *http.Request, client *http.Client, username, token string, target string, method string, input any, output any) (int, error) {
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctxRequest.Context(), method, target, body)
	if err != nil {
		return 0, err
	}
	req.SetBasicAuth(username, token)
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if output != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(output); err != nil {
			return resp.StatusCode, err
		}
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	}
	return resp.StatusCode, nil
}

func (s *Server) scmClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
