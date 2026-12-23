package litellm

import (
	"errors"
	"tugantry/backend/internal/modelcatalog"
)

// ConfigureGoalModel updates the approved goal-evaluation model when enabled.
func (c *Client) ConfigureGoalModel(id string) error {
	if id == "" {
		id = modelcatalog.Default()
	}
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	m, ok := modelcatalog.Resolve(id, c.models)
	if !ok || !m.GoalEvaluation {
		return errors.New("goal evaluation model must be enabled and approved")
	}
	c.goalModel = id
	return nil
}

// UpdateModels updates the active model allowlist and picks a valid goal evaluation model.
func (c *Client) UpdateModels(models []string, preferredGoal string) {
	if c == nil {
		return
	}
	copied := append([]string(nil), models...)
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	c.models = copied
	for _, candidate := range []string{preferredGoal, c.goalModel, modelcatalog.Default()} {
		if candidate == "" {
			continue
		}
		if m, ok := modelcatalog.Resolve(candidate, copied); ok && m.GoalEvaluation {
			c.goalModel = candidate
			return
		}
	}
	for _, candidate := range copied {
		if m, ok := modelcatalog.Resolve(candidate, copied); ok && m.GoalEvaluation {
			c.goalModel = candidate
			return
		}
	}
	c.goalModel = ""
}
