package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"tugantry/backend/internal/runtime"
)

var browserSessionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{7,63}$`)

func (s *Server) executeBrowser(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Principal      string   `json:"principal"`
		Session        string   `json:"session"`
		Argv           []string `json:"argv"`
		Artifact       bool     `json:"artifact,omitempty"`
		DocumentBase64 string   `json:"documentBase64,omitempty"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 6<<20+1))
	if err != nil || len(body) > 6<<20 || json.Unmarshal(body, &input) != nil || !browserSessionPattern.MatchString(input.Session) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_browser_request"})
		return
	}
	browser, ok := s.agent.(runtime.BrowserRuntime)
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !browser.AuthenticateBrowserRuntime(r.Context(), input.Principal, token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if err = validateBrowserRequest(input.Argv, input.Artifact, input.DocumentBase64); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_browser_command"})
		return
	}
	result, err := browser.ExecuteBrowser(r.Context(), input.Principal, runtime.BrowserRequest{Session: input.Session, Argv: input.Argv, Artifact: input.Artifact, DocumentBase64: input.DocumentBase64})
	if err != nil {
		if errors.Is(err, runtime.ErrRuntimeBusy) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "browser_session_limit"})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "browser_session_failed"})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func validateBrowserRequest(argv []string, artifact bool, documentBase64 string) error {
	if len(argv) == 0 || len(argv) > 64 {
		return errInvalidBrowserCommand
	}
	allowed := map[string]bool{
		"open": true, "close": true, "snapshot": true, "click": true, "dblclick": true,
		"fill": true, "type": true, "press": true, "hover": true, "select": true,
		"check": true, "uncheck": true, "screenshot": true, "pdf": true, "render-pdf": true, "goto": true, "go-back": true,
		"go-forward": true, "reload": true, "tab-list": true, "tab-new": true,
		"tab-select": true, "tab-close": true, "dialog-accept": true, "dialog-dismiss": true,
		"wait-for": true, "console": true, "network": true,
	}
	if !allowed[argv[0]] || artifact && argv[0] != "screenshot" && argv[0] != "pdf" && argv[0] != "render-pdf" {
		return errInvalidBrowserCommand
	}
	if (argv[0] == "pdf" || argv[0] == "render-pdf") && !artifact {
		return errInvalidBrowserCommand
	}
	if argv[0] == "render-pdf" {
		decoded, decodeErr := base64.StdEncoding.DecodeString(documentBase64)
		if len(argv) != 1 || decodeErr != nil || len(decoded) == 0 || len(decoded) > 4<<20 || !utf8.Valid(decoded) {
			return errInvalidBrowserCommand
		}
	} else if documentBase64 != "" {
		return errInvalidBrowserCommand
	}
	for _, arg := range argv {
		if arg == "" || len(arg) > 4096 || strings.ContainsAny(arg, "\x00\r\n") || forbiddenBrowserOption(arg) {
			return errInvalidBrowserCommand
		}
	}
	if argv[0] == "open" || argv[0] == "goto" || argv[0] == "tab-new" {
		if len(argv) < 2 || !publicBrowserURL(argv[1]) {
			return errInvalidBrowserCommand
		}
	}
	return nil
}

func forbiddenBrowserOption(arg string) bool {
	lower := strings.ToLower(arg)
	for _, prefix := range []string{"--no-sandbox", "--filename", "--config", "--session", "--profile", "--persistent", "--extension", "--connect", "--cdp", "--state", "--storage", "--browser", "--user-data"} {
		if lower == prefix || strings.HasPrefix(lower, prefix+"=") {
			return true
		}
	}
	return strings.Contains(lower, "unrestricted-file-access")
}

var errInvalidBrowserCommand = &browserValidationError{}

type browserValidationError struct{}

func (*browserValidationError) Error() string { return "invalid browser command" }

func publicBrowserURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return publicBrowserIP(ip)
	}
	return strings.Contains(host, ".")
}

func publicBrowserIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, raw := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3"} {
		_, network, _ := net.ParseCIDR(raw)
		if network.Contains(ip) {
			return false
		}
	}
	return true
}
