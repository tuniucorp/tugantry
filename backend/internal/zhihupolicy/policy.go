package zhihupolicy

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

var ErrOperationNotEnabled = errors.New("zhihu operation is not enabled")

func ValidateArgv(argv []string) (string, error) {
	if len(argv) != 3 || argv[0] != "call" || !utf8.ValidString(argv[2]) || len(argv[2]) > 16<<10 || strings.IndexFunc(strings.Join(argv, ""), func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", errors.New("invalid zhihu arguments")
	}
	op := argv[1]
	if !map[string]bool{"search-zhihu": true, "search-global": true, "hot": true, "answer": true}[op] {
		return "", ErrOperationNotEnabled
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(argv[2]), &raw); err != nil || raw == nil {
		return "", errors.New("invalid zhihu JSON arguments")
	}
	allowed := map[string]map[string]bool{
		"search-zhihu":  {"query": true, "count": true},
		"search-global": {"query": true, "count": true, "filter": true, "search_db": true},
		"hot":           {"limit": true},
		"answer":        {"query": true, "model": true},
	}[op]
	for key := range raw {
		if !allowed[key] {
			return "", fmt.Errorf("unknown zhihu field %q", key)
		}
	}
	if op != "hot" {
		var query string
		if json.Unmarshal(raw["query"], &query) != nil || len(strings.TrimSpace(query)) < 2 || (op != "answer" && len(query) > 100) || len(query) > 4000 || hasControl(query) {
			return "", errors.New("invalid query")
		}
	}
	if op == "hot" {
		if err := optionalInt(raw, "limit", 1, 30); err != nil {
			return "", err
		}
	}
	if op == "search-zhihu" {
		if err := optionalInt(raw, "count", 1, 10); err != nil {
			return "", err
		}
	}
	if op == "search-global" {
		if err := optionalInt(raw, "count", 1, 20); err != nil {
			return "", err
		}
		if value, ok := raw["filter"]; ok {
			var filter string
			if json.Unmarshal(value, &filter) != nil || len(strings.TrimSpace(filter)) < 1 || len(filter) > 1000 || hasControl(filter) {
				return "", errors.New("invalid filter")
			}
		}
		if value, ok := raw["search_db"]; ok {
			var database string
			if json.Unmarshal(value, &database) != nil || !map[string]bool{"all": true, "realtime": true, "static": true}[database] {
				return "", errors.New("invalid search_db")
			}
		}
	}
	if op == "answer" {
		if value, ok := raw["model"]; ok {
			var model string
			if json.Unmarshal(value, &model) != nil || !map[string]bool{"zhida-fast-1p5": true, "zhida-thinking-1p5": true, "zhida-agent": true}[model] {
				return "", errors.New("invalid model")
			}
		}
	}
	return op, nil
}

func hasControl(value string) bool {
	return strings.IndexFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0
}

func optionalInt(raw map[string]json.RawMessage, key string, min, max int) error {
	value, ok := raw[key]
	if !ok {
		return nil
	}
	var n int
	if json.Unmarshal(value, &n) != nil || n < min || n > max {
		return fmt.Errorf("invalid %s", key)
	}
	return nil
}
