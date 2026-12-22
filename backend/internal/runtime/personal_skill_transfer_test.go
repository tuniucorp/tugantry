package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
)

type skillTransferTransport func(*http.Request) (*http.Response, error)

func (f skillTransferTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestKubernetesPersonalSkillTransfer(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", BridgeToken: "test-runtime-token", RequestTimeout: time.Second})
	transfer, ok := any(k).(PersonalSkillTransferer)
	if !ok {
		t.Fatal("Kubernetes runtime does not expose personal Skill import/export")
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	calls := 0
	http.DefaultTransport = skillTransferTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/v1/skills/transfer" || r.URL.Host != runtimeName("employee-a")+".tugantry.svc.cluster.local:8787" || r.Header.Get("Authorization") != "Bearer "+k.employeeBridgeToken(runtimeName("employee-a")) || r.Header.Get("X-TuGantry-Principal") != "employee-a" {
			t.Errorf("unexpected Runtime route or identity")
		}
		if k.active[runtimeName("employee-a")] != 1 {
			t.Error("missing Runtime activity lease")
		}
		var input SkillPackage
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		body := `{"name":"demo","files":[{"path":"SKILL.md","data":"ZGVtbw=="}]}`
		if input.Action == "import" {
			body = `{"error":"skill_already_exists"}`
		} else if input.Action != "export" {
			t.Errorf("unexpected action %s", input.Action)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	ctx := MarkRuntimeReady(context.Background(), "employee-a")
	result, err := transfer.TransferPersonalSkill(ctx, "employee-a", SkillPackage{Action: "export", Name: "demo"})
	if err != nil || result.Name != "demo" || len(result.Files) != 1 || string(result.Files[0].Data) != "demo" {
		t.Fatalf("export=%+v err=%v", result, err)
	}
	result, err = transfer.TransferPersonalSkill(ctx, "employee-a", SkillPackage{Action: "import", Files: []SkillPackageFile{{Path: "SKILL.md", Data: []byte("demo")}}})
	if err != nil || result.Error != "skill_already_exists" {
		t.Fatalf("import=%+v err=%v", result, err)
	}
	if calls != 2 || k.active[runtimeName("employee-a")] != 0 {
		t.Fatal("request count or activity cleanup incorrect")
	}
	if len(client.Actions()) != 0 {
		t.Fatal("ready request unexpectedly reconciled Kubernetes")
	}
}
