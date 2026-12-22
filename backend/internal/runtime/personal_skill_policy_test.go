package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"tugantry/backend/internal/personalskillpolicy"
)

func TestPersonalSkillPolicyNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		version int
		failure bool
	}{
		{"legacy 404", 404, "", 1, false},
		{"new", 200, `{"supportedVersions":[1,2]}`, 2, false},
		{"known intersection", 200, `{"supportedVersions":[1,9]}`, 1, false},
		{"auth must not downgrade", 403, "", 0, true},
		{"unavailable must not downgrade", 503, "", 0, true},
		{"bad JSON", 200, `{"supportedVersions":[1,2]} {}`, 0, true},
		{"unknown", 200, `{"supportedVersions":[9]}`, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/v1/skills/transfer-policy" || r.Header.Get("X-TuGantry-Principal") != "employee-a" || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("missing policy route/identity")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			bridge := NewBridge(server.URL, "test", time.Second)
			policy, err := bridge.PersonalSkillTransferPolicy(context.Background(), "employee-a")
			if (err != nil) != tc.failure || policy.Version != tc.version {
				t.Fatalf("policy=%+v err=%v", policy, err)
			}
		})
	}
}

func TestPersonalSkillPolicyTimeoutDoesNotDowngrade(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	policy, err := NewBridge(server.URL, "test", time.Second).PersonalSkillTransferPolicy(ctx, "employee-a")
	if err == nil || policy.Version != 0 {
		t.Fatalf("timeout downgraded: policy=%+v err=%v", policy, err)
	}
}

func TestKubernetesPersonalSkillPolicyUsesReadyIdentityAndActivity(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", BridgeToken: "test-runtime-token", RequestTimeout: time.Second})
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = skillTransferTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/v1/skills/transfer-policy" || r.URL.Host != runtimeName("employee-a")+".tugantry.svc.cluster.local:8787" || r.Header.Get("Authorization") != "Bearer "+k.employeeBridgeToken(runtimeName("employee-a")) || r.Header.Get("X-TuGantry-Principal") != "employee-a" || k.active[runtimeName("employee-a")] != 1 {
			t.Error("policy read lost Runtime identity or activity")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"supportedVersions":[1,2]}`))}, nil
	})
	policy, err := k.PersonalSkillTransferPolicy(MarkRuntimeReady(context.Background(), "employee-a"), "employee-a")
	if err != nil || policy.Version != 2 || k.active[runtimeName("employee-a")] != 0 || len(client.Actions()) != 0 {
		t.Fatalf("policy=%+v err=%v", policy, err)
	}
}

func TestPersonalSkillTransferBoundedResponse(t *testing.T) {
	large := bytes.Repeat([]byte{123}, personalskillpolicy.Latest().ContentBytes-1024)
	for _, tc := range []struct {
		name    string
		version int
		reply   func() string
		fails   bool
	}{
		{"legacy Backend and Runtime", 0, func() string { return `{"name":"demo"}` }, false},
		{"old Backend new Runtime", 0, func() string { return `{"name":"demo","policyVersion":1}` }, false},
		{"new both large response", 2, func() string {
			b, _ := json.Marshal(SkillPackage{Name: "demo", PolicyVersion: 2, Files: []SkillPackageFile{{Path: "assets/font", Data: large}}})
			return string(b)
		}, false},
		{"mismatched policy", 2, func() string { return `{"name":"demo","policyVersion":1}` }, true},
		{"trailing JSON", 2, func() string { return `{"name":"demo","policyVersion":2}{}` }, true},
		{"oversized body", 2, func() string {
			return fmt.Sprintf(`{"name":"demo","policyVersion":2,"padding":"%s"}`, strings.Repeat("x", personalskillpolicy.Latest().MessageBytes))
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.reply()) }))
			defer server.Close()
			bridge := NewBridge(server.URL, "test", time.Second)
			_, err := bridge.TransferPersonalSkill(context.Background(), "employee-a", SkillPackage{Action: "export", Name: "demo", PolicyVersion: tc.version})
			if (err != nil) != tc.fails {
				t.Fatalf("err=%v", err)
			}
		})
	}
}
