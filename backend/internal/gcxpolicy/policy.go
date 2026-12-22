package gcxpolicy

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

const (
	MaxArgs     = 128
	MaxArgBytes = 64 * 1024
)

var (
	ErrUnsupportedCommand = errors.New("unsupported gcx command")
	ErrForbiddenFlag      = errors.New("forbidden gcx option")
	ErrInvalidArguments   = errors.New("invalid gcx arguments")

	orgIDPattern = regexp.MustCompile(`^[0-9]{1,12}$`)
)

var forbiddenOptionPrefixes = []string{
	"--insecure-log-http-payload",
	"--config",
	"--server",
	"--token",
	"--org-id",
	"--cloud-token",
	"--cloud-stack",
	"--username",
	"--password",
	"--authorization",
	"--api-key",
	"--apikey",
}

var prototypeFlags = map[string]bool{
	"--constructor":    true,
	"--tostring":       true,
	"--valueof":        true,
	"--__proto__":      true,
	"--hasownproperty": true,
}

var forbiddenConfigSubcommands = map[string]bool{
	"edit":        true,
	"set":         true,
	"unset":       true,
	"use-context": true,
	"view":        true,
	"init":        true,
	"delete":      true,
	"remove":      true,
	"rm":          true,
	"import":      true,
	"export":      true,
}

// ValidateArgv validates incoming gcx arguments before dispatching to gcx-worker.
func ValidateArgv(args []string) (string, error) {
	if len(args) == 0 || len(args) > MaxArgs {
		return "", ErrInvalidArguments
	}
	for _, arg := range args {
		if arg == "" || len(arg) > MaxArgBytes || strings.ContainsFunc(arg, unicode.IsControl) {
			return "", ErrInvalidArguments
		}
		head := strings.ToLower(strings.SplitN(arg, "=", 2)[0])
		if prototypeFlags[head] {
			return "", ErrForbiddenFlag
		}
	}
	if len(args) == 1 && (args[0] == "--version" || args[0] == "version" || args[0] == "-h" || args[0] == "--help") {
		return "", ErrInvalidArguments
	}
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if lower == "-c" || strings.HasPrefix(lower, "-c=") {
			return "", ErrForbiddenFlag
		}
		for _, opt := range forbiddenOptionPrefixes {
			if lower == opt || strings.HasPrefix(lower, opt+"=") {
				return "", ErrForbiddenFlag
			}
		}
	}
	cmd := strings.ToLower(args[0])
	sub := ""
	if len(args) > 1 {
		sub = strings.ToLower(args[1])
	}
	switch cmd {
	case "login", "logout", "auth":
		return "", ErrUnsupportedCommand
	case "agent":
		if sub == "skills" {
			return "", ErrUnsupportedCommand
		}
	case "cloud":
		if sub == "login" || sub == "logout" {
			return "", ErrUnsupportedCommand
		}
	case "config":
		if forbiddenConfigSubcommands[sub] {
			return "", ErrUnsupportedCommand
		}
	}
	return cmd, nil
}

// ValidServerURL validates a Grafana server URL configured via Settings/Integrations.
func ValidServerURL(raw string) (string, bool) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if len(trimmed) < 8 || len(trimmed) > 512 || strings.ContainsAny(trimmed, " \t\r\n") || strings.ContainsFunc(trimmed, unicode.IsControl) {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", false
	}
	parsed.Scheme = scheme
	host := strings.ToLower(strings.Trim(parsed.Hostname(), "[]"))
	if host == "" || host == "metadata.google.internal" || host == "169.254.169.254" {
		return "", false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLinkLocalUnicast() {
		return "", false
	}
	return strings.TrimRight(parsed.String(), "/"), true
}

// ValidToken validates a Grafana Service Account / Cloud token.
func ValidToken(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 8 || len(trimmed) > 4096 || strings.ContainsAny(trimmed, " \t\r\n") || strings.ContainsFunc(trimmed, unicode.IsControl) {
		return "", false
	}
	return trimmed, true
}

// ValidOrgID validates an optional Grafana numeric org ID.
func ValidOrgID(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", true
	}
	return trimmed, orgIDPattern.MatchString(trimmed)
}
