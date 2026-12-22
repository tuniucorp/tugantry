package runtime

import (
	"context"
	"errors"
	"net/http"
	"tugantry/backend/internal/workspace"
)

var (
	ErrPersonalModelUnsupported = errors.New("runtime_personal_model_unsupported")
	ErrInvalidModelID           = errors.New("invalid_model_id")
)

func (b *Bridge) ConfigurePersonalModelResolver(resolve func(context.Context, string) (string, string, error)) {
	b.personalModelResolver = resolve
}
func (k *Kubernetes) ConfigurePersonalModelResolver(resolve func(context.Context, string) (string, string, error)) {
	k.personalModelResolver = resolve
}
func (b *Bridge) personalModelHeaders(ctx context.Context, principal string, req *http.Request) error {
	if b.personalModelResolver == nil {
		return nil
	}
	model, effort, err := b.personalModelResolver(ctx, principal)
	if err != nil {
		return err
	}
	if model == "" {
		return nil
	}
	if !workspace.IsOpenAIModel(model) || !workspace.ValidModelReasoning(model, effort) {
		return errors.New("invalid personal model settings")
	}
	req.Header.Set("X-TuGantry-OpenAI-Model", model)
	req.Header.Set("X-TuGantry-OpenAI-Effort", effort)
	return nil
}
