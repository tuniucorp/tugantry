package workspace

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

type TaskObject struct {
	Type string `json:"objectType,omitempty"`
	ID   string `json:"objectId,omitempty"`
}
type taskObjectKey struct{}

var taskObjectID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func ValidateTaskObject(kind, id string) (TaskObject, error) {
	id = strings.TrimSpace(id)
	if kind == "" || kind == "direct" {
		if id != "" {
			return TaskObject{}, errors.New("invalid_task_object")
		}
		return TaskObject{}, nil
	}
	if (kind != "member" && kind != "order" && kind != "product") || !taskObjectID.MatchString(id) {
		return TaskObject{}, errors.New("invalid_task_object")
	}
	return TaskObject{Type: kind, ID: id}, nil
}
func (o TaskObject) Name() string {
	return map[string]string{"member": "会员", "order": "订单", "product": "产品"}[o.Type] + o.ID
}
func WithTaskObject(ctx context.Context, o TaskObject) context.Context {
	return context.WithValue(ctx, taskObjectKey{}, o)
}
func CreationTaskObject(ctx context.Context) TaskObject {
	o, _ := ctx.Value(taskObjectKey{}).(TaskObject)
	return o
}
