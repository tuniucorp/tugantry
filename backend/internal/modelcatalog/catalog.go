// Package modelcatalog owns the reviewed company model catalog. Environment
// configuration may select entries, never grant capabilities to unknown IDs.
package modelcatalog

import (
	_ "embed"
	"encoding/json"
	"errors"
)

//go:embed catalog.json
var raw []byte

type Model struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Images         bool     `json:"images"`
	InternalSkills bool     `json:"internalSkills"`
	GoalEvaluation bool     `json:"goalEvaluation"`
	DefaultEffort  string   `json:"defaultEffort"`
	Efforts        []string `json:"efforts"`
	ContextWindow         int      `json:"contextWindow"`
	MaxTokens             int      `json:"maxTokens"`
	AutoCompactTokenLimit int      `json:"autoCompactTokenLimit,omitempty"`
}

var catalog = func() struct {
	Version      int
	DefaultModel string
	Models       []Model
} {
	var c struct {
		Version      int
		DefaultModel string
		Models       []Model
	}
	if json.Unmarshal(raw, &c) != nil || c.Version != 1 {
		panic("invalid model catalog")
	}
	seen := map[string]bool{}
	for _, m := range c.Models {
		if m.ID == "" || seen[m.ID] || m.ContextWindow <= 0 || m.MaxTokens <= 0 || m.MaxTokens > m.ContextWindow {
			panic("invalid model catalog entry")
		}
		if m.AutoCompactTokenLimit < 0 || (m.AutoCompactTokenLimit > 0 && (m.AutoCompactTokenLimit >= m.ContextWindow || m.ContextWindow-m.AutoCompactTokenLimit < 16384)) {
			panic("invalid model catalog compaction limit")
		}
		seen[m.ID] = true
	}
	if !seen[c.DefaultModel] {
		panic("invalid model catalog default")
	}
	return c
}()

var retiredModels = map[string]bool{
	"deepseek-v4-pro":              true,
	"deepseek-v4-flash":            true,
	"deepseek-v4-flash-vision-exp": true,
	"kimi-k3":                      true,
	"claude-fable-5":               true,
	"glm-5.2":                      true,
}

func IsRetired(id string) bool { return retiredModels[id] }

func Default() string { return catalog.DefaultModel }
func Lookup(id string) (Model, bool) {
	for _, m := range catalog.Models {
		if m.ID == id {
			m.Efforts = append([]string(nil), m.Efforts...)
			return m, true
		}
	}
	return Model{}, false
}

// Resolve looks up a catalog model or synthesizes default capabilities when id
// is explicitly enabled and not retired.
func Resolve(id string, enabled []string) (Model, bool) {
	if id == "" || IsRetired(id) {
		return Model{}, false
	}
	allowed := false
	for _, v := range enabled {
		if v == id {
			allowed = true
			break
		}
	}
	if !allowed {
		return Model{}, false
	}
	if m, ok := Lookup(id); ok {
		return m, true
	}
	return Model{
		ID:             id,
		Name:           id,
		Images:         true,
		InternalSkills: true,
		GoalEvaluation: true,
		DefaultEffort:  "high",
		Efforts:        []string{"low", "medium", "high"},
		ContextWindow:  128000,
		MaxTokens:      16384,
	}, true
}

func IDs() []string {
	ids := []string{}
	for _, m := range catalog.Models {
		ids = append(ids, m.ID)
	}
	return ids
}
func Allowed(id string, enabled []string) bool {
	if _, ok := Lookup(id); !ok {
		return false
	}
	for _, v := range enabled {
		if v == id {
			return true
		}
	}
	return false
}
func AllowedOrConfigured(id string, enabled []string) bool {
	_, ok := Resolve(id, enabled)
	return ok
}
func ValidateConfiguredSelection(enabled []string, defaultID, goalID string) error {
	for _, id := range enabled {
		if id == "" || IsRetired(id) {
			return errors.New("unsupported company model")
		}
	}
	if !AllowedOrConfigured(defaultID, enabled) {
		return errors.New("default company model must be enabled")
	}
	goal, ok := Resolve(goalID, enabled)
	if !ok || !goal.GoalEvaluation {
		return errors.New("goal evaluation model must be enabled and approved")
	}
	return nil
}
