package workspace

import (
	"context"
	"database/sql"
	"errors"
)

func (s *Store) AgentReasoning(ctx context.Context, owner, model string) (string, error) {
	var effort string
	err := s.db.QueryRowContext(ctx, "SELECT default_reasoning_effort FROM user_settings WHERE owner=?", owner).Scan(&effort)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return defaultReasoningEffort(model, effort), err
}

// Reviewed against Codex 0.144.4 model/list, 2026-09-06.
var OpenAIModels = map[string][]string{
	OpenAICodexModelID:    {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-6-astra":         {"low", "medium", "high", "xhigh", "max"},
	"gpt-5.6-sol":         {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-5.6-terra":       {"low", "medium", "high", "xhigh", "max", "ultra"},
	"gpt-5.6-luna":        {"low", "medium", "high", "xhigh", "max"},
	"gpt-5.5":             {"low", "medium", "high", "xhigh"},
	"gpt-5.4-mini":        {"low", "medium", "high", "xhigh"},
	"gpt-5.3-codex-spark": {"low", "medium", "high", "xhigh"},
}

func IsOpenAIModel(model string) bool { _, ok := OpenAIModels[model]; return ok }
func OpenAIModelIDs() []string {
	return []string{OpenAICodexModelID, "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-6-astra"}
}
func ValidModelReasoning(model, effort string) bool {
	if !IsOpenAIModel(model) {
		return ValidModelID(model) && effort == reasoningEffortForModel(model)
	}
	for _, allowed := range OpenAIModels[model] {
		if effort == allowed {
			return true
		}
	}
	return false
}

type creationReasoningKey struct{}

func WithCreationReasoning(ctx context.Context, effort string) context.Context {
	return context.WithValue(ctx, creationReasoningKey{}, effort)
}
func CreationReasoning(ctx context.Context, model string) string {
	effort, _ := ctx.Value(creationReasoningKey{}).(string)
	return defaultReasoningEffort(model, effort)
}

func SelectableOpenAIModels() map[string][]string {
	result := map[string][]string{}
	for _, id := range OpenAIModelIDs() {
		result[id] = OpenAIModels[id]
	}
	return result
}

// Read both values from one database snapshot, using the task owner's resource key.
func (s *Store) PersonalModelSettings(ctx context.Context, owner string) (string, string, error) {
	var model, effort string
	err := s.db.QueryRowContext(ctx, "SELECT default_model_id,default_reasoning_effort FROM user_settings WHERE owner=?", owner).Scan(&model, &effort)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if !IsOpenAIModel(model) {
		return "", "", nil
	}
	return model, defaultReasoningEffort(model, effort), nil
}
