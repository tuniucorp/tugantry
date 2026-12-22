package workspace

import (
	"context"
	"path/filepath"
	"testing"
)

func TestTaskObjectsPersistAndRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "objects.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	projects, err := s.List(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	for kind, label := range map[string]string{"member": "会员", "order": "订单", "product": "产品"} {
		task, err := s.CreateTask(WithTaskObject(ctx, TaskObject{Type: kind, ID: "00123"}), "owner", projects[0].ID, "ignored")
		if err != nil {
			t.Fatal(err)
		}
		if task.Name != label+"00123" || task.ObjectType != kind || task.ObjectID != "00123" {
			t.Fatalf("task=%+v", task)
		}
		if _, err = s.ArchiveTask(ctx, "owner", task.ID); err != nil {
			t.Fatal(err)
		}
		restored, err := s.RestoreTask(ctx, "owner", task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if restored.ObjectID != task.ObjectID || restored.ObjectType != kind {
			t.Fatalf("restored=%+v", restored)
		}
		if _, err = s.ResolveTask(ctx, "other-owner", task.ID); err == nil {
			t.Fatal("cross owner access")
		}
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	projects, err = s.List(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, task := range projects[0].Tasks {
		if task.ObjectType != "" {
			count++
			if task.ObjectID != "00123" {
				t.Fatal(task)
			}
		}
	}
	if count != 3 {
		t.Fatalf("object task count=%d", count)
	}
}

func TestValidateTaskObject(t *testing.T) {
	for _, item := range []TaskObject{{Type: "unknown", ID: "1"}, {Type: "order"}, {Type: "member", ID: "../123"}, {Type: "direct", ID: "123"}, {Type: "product", ID: "123\n456"}} {
		if _, err := ValidateTaskObject(item.Type, item.ID); err == nil {
			t.Fatalf("accepted %+v", item)
		}
	}
	if o, err := ValidateTaskObject("order", " 00123 "); err != nil || o.ID != "00123" {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := ValidateTaskObject("direct", ""); err != nil {
		t.Fatal(err)
	}
}
