package litellm

import (
	"errors"
	"tugantry/backend/internal/modelcatalog"
)

// ConfigureGoalModel is startup-only, before serving any employee requests.
func (c *Client) ConfigureGoalModel(id string) error {
	if id == "" {
		id = modelcatalog.Default()
	}
	m, ok := modelcatalog.Resolve(id, c.models)
	if !ok || !m.GoalEvaluation {
		return errors.New("goal evaluation model must be enabled and approved")
	}
	c.goalModel = id
	return nil
}
