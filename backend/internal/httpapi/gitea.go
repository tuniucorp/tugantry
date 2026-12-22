package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
)

var (
	giteaComponent = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	giteaGitPath   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}/[A-Za-z0-9][A-Za-z0-9._-]{0,127}\.git/(?:info/refs|git-upload-pack|git-receive-pack)$`)
)

func (s *Server) giteaOrigin() string {
	if s == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(s.giteaBaseURL), "/")
}

func buildGiteaRepositoryURL(origin, owner, repository string) (string, bool) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	owner, repository = strings.TrimSpace(owner), strings.TrimSpace(repository)
	if origin == "" || !giteaComponent.MatchString(owner) || !giteaComponent.MatchString(repository) || strings.HasSuffix(strings.ToLower(repository), ".git") {
		return "", false
	}
	return origin + "/" + owner + "/" + repository + ".git", true
}

func (s *Server) buildGiteaRepositoryURL(owner, repository string) (string, bool) {
	return buildGiteaRepositoryURL(s.giteaOrigin(), owner, repository)
}

func getGiteaAuthorization(s *Server, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	a, ok := s.agent.(runtime.GiteaAuthorizer)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "gitea_authorization_unavailable"})
		return
	}
	status, err := a.GiteaAuthorization(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "gitea_authorization_unavailable"})
		return
	}
	writeJSON(w, 200, status)
}

func putGiteaAuthorization(s *Server, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Username string `json:"username"`
		Token    string `json:"token"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if json.NewDecoder(r.Body).Decode(&in) != nil || !validSCMInput(in.Username, in.Token) {
		writeJSON(w, 400, map[string]string{"error": "invalid_gitea_credentials"})
		return
	}
	origin := s.giteaOrigin()
	if origin == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gitea_unavailable"})
		return
	}
	check, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, origin+"/api/v1/user", nil)
	check.Header.Set("Authorization", "token "+in.Token)
	check.Header.Set("Accept", "application/json")
	client := s.scmClient(min(s.cfg.RequestTimeout, 20*time.Second))
	response, err := client.Do(check)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "gitea_unavailable"})
		return
	}
	defer response.Body.Close()
	if response.StatusCode == 401 || response.StatusCode == 403 {
		io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		writeJSON(w, 401, map[string]string{"error": "invalid_gitea_credentials"})
		return
	}
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "gitea_unavailable"})
		return
	}
	var user struct {
		Login string `json:"login"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&user) != nil || !strings.EqualFold(user.Login, in.Username) {
		writeJSON(w, 401, map[string]string{"error": "invalid_gitea_credentials"})
		return
	}
	a, ok := s.agent.(runtime.GiteaAuthorizer)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "gitea_authorization_unavailable"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	if err = a.ConfigureGiteaAuthorization(r.Context(), p.ResourceKey, user.Login, in.Token); err != nil {
		if errors.Is(err, runtime.ErrRuntimeBusy) {
			writeJSON(w, 409, map[string]string{"error": "runtime_busy"})
			return
		}
		slog.ErrorContext(r.Context(), "configure Gitea authorization failed", "error", err, "resource_key", p.ResourceKey)
		writeJSON(w, 503, map[string]string{"error": "gitea_authorization_failed"})
		return
	}
	writeJSON(w, 200, runtime.GiteaAuthSettings{State: "authorized", Username: user.Login})
}

func validGiteaGitRequest(r *http.Request, path string) bool {
	if !giteaGitPath.MatchString(path) {
		return false
	}
	if strings.HasSuffix(path, "/info/refs") {
		values := r.URL.Query()
		service := values.Get("service")
		return r.Method == http.MethodGet && len(values) == 1 && (service == "git-upload-pack" || service == "git-receive-pack")
	}
	return r.Method == http.MethodPost && r.URL.RawQuery == ""
}

func proxyGiteaGit(s *Server, w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/internal/v1/gitea/git/")
	if !validGiteaGitRequest(r, path) {
		writeJSON(w, 404, map[string]string{"error": "not_found"})
		return
	}
	authenticator, authOK := s.agent.(runtime.SCMRuntimeAuthenticator)
	authorizer, credentialsOK := s.agent.(runtime.GiteaAuthorizer)
	if !authOK || !credentialsOK {
		writeGiteaGitUnauthorized(w, "unauthorized")
		return
	}
	principal := r.Header.Get("X-TuGantry-Principal")
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !authenticator.AuthenticateSCMRuntime(r.Context(), principal, token) {
		_, ticket, basic := r.BasicAuth()
		claims, valid := authenticator.AuthenticateSCMGitTicket(r.Context(), ticket)
		repositoryPath := strings.TrimSuffix(strings.TrimSuffix(path, "/info/refs"), "/git-upload-pack")
		readRequest := strings.HasSuffix(path, "/git-upload-pack") || (strings.HasSuffix(path, "/info/refs") && r.URL.Query().Get("service") == "git-upload-pack")
		if !basic || !valid || !readRequest || claims.Access != "read" || claims.RepositoryPath != repositoryPath {
			writeGiteaGitUnauthorized(w, "unauthorized")
			return
		}
		// The verified ticket, never a caller-provided header, supplies the owner.
		principal = claims.Principal
	}
	if principal == "" {
		writeGiteaGitUnauthorized(w, "unauthorized")
		return
	}
	origin := s.giteaOrigin()
	target, err := url.Parse(origin)
	if origin == "" || err != nil || !target.IsAbs() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gitea_unavailable"})
		return
	}
	username, credential, err := authorizer.GiteaCredentials(r.Context(), principal)
	if err != nil {
		writeGiteaGitUnauthorized(w, "gitea_not_authorized")
		return
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	original := proxy.Director
	proxy.Director = func(request *http.Request) {
		original(request)
		request.URL.Path = "/" + path
		request.Host = target.Host
		request.Header.Del("Authorization")
		request.Header.Del("X-TuGantry-Principal")
		request.Header.Del("Cookie")
		request.Header.Del("Proxy-Authorization")
		request.SetBasicAuth(username, credential)
	}
	proxy.ModifyResponse = func(response *http.Response) error {
		if response.StatusCode >= 300 && response.StatusCode < 400 {
			return errors.New("Gitea Git upstream redirect rejected")
		}
		response.Header.Set("Cache-Control", "no-store")
		response.Header.Del("Set-Cookie")
		return nil
	}
	proxy.ErrorHandler = func(response http.ResponseWriter, request *http.Request, proxyErr error) {
		slog.ErrorContext(request.Context(), "Gitea Git gateway failed", "error", proxyErr, "resource_key", principal)
		writeJSON(response, 502, map[string]string{"error": "gitea_unavailable"})
	}
	proxy.ServeHTTP(w, r)
}

// Git/libcurl needs an authentication challenge before sending helper credentials.
func writeGiteaGitUnauthorized(w http.ResponseWriter, code string) {
	w.Header().Set("WWW-Authenticate", `Basic realm="TuGantry Git"`)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": code})
}
