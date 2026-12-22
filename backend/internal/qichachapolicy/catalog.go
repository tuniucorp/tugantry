package qichachapolicy

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

//go:embed catalog.json
var catalogJSON []byte

var ErrToolNotEnabled = errors.New("qichacha tool is not enabled")

type catalog struct {
	Version  string              `json:"version"`
	Services map[string][]string `json:"services"`
}

var allowedTools = loadCatalog()

func ValidateArgv(argv []string) (service, tool string, err error) {
	if len(argv) < 3 || len(argv) > 128 || argv[len(argv)-1] != "--json" {
		return "", "", errors.New("invalid qichacha arguments")
	}
	total := 0
	for _, arg := range argv {
		total += len(arg)
		if arg == "" || len(arg) > 64<<10 || !utf8.ValidString(arg) || strings.IndexFunc(arg, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return "", "", errors.New("invalid qichacha arguments")
		}
		lower := strings.ToLower(arg)
		for _, option := range []string{"--authorization", "--mcpbaseurl", "--api-key", "--apikey", "--endpoint", "--base-url"} {
			if lower == option || strings.HasPrefix(lower, option+"=") {
				return "", "", errors.New("qichacha credential and endpoint overrides are disabled")
			}
		}
	}
	if total > 128<<10 {
		return "", "", errors.New("qichacha arguments are too large")
	}
	service, tool = argv[0], argv[1]
	if !allowedTools[service][tool] {
		return "", "", ErrToolNotEnabled
	}
	return service, tool, nil
}

func loadCatalog() map[string]map[string]bool {
	var parsed catalog
	if err := json.Unmarshal(catalogJSON, &parsed); err != nil {
		panic(fmt.Sprintf("parse qichacha tool catalog: %v", err))
	}
	if parsed.Version != "qcc-agent-cli@1.0.10" || len(parsed.Services) == 0 {
		panic("invalid qichacha tool catalog")
	}
	result := make(map[string]map[string]bool, len(parsed.Services))
	for service, tools := range parsed.Services {
		result[service] = make(map[string]bool, len(tools))
		for _, tool := range tools {
			if tool == "" || result[service][tool] {
				panic("invalid duplicate qichacha tool")
			}
			result[service][tool] = true
		}
	}
	return result
}
