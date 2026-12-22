package runtime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"tugantry/backend/internal/xhsworker"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestXiaohongshuPersistenceBindsAttemptAndDoesNotACKFailedSaves(t *testing.T) {
	const attempt = "12345678-1234-4234-8234-123456789012"
	const token = "01234567890123456789012345678901"
	old := base64.StdEncoding.EncodeToString([]byte(`{"a1":"old-a1","web_session":"old-session"}`))
	next := base64.StdEncoding.EncodeToString([]byte(`{"a1":"next-a1","web_session":"next-session"}`))
	newer := base64.StdEncoding.EncodeToString([]byte(`{"a1":"newer-a1","web_session":"newer-session"}`))
	for _, scenario := range []string{"success", "newer-cookie", "version-conflict", "save-failure", "missing-attempt", "ack-failure"} {
		t.Run(scenario, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			ctx := context.Background()
			name := modelSecretName("employee-a")
			client := fake.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", ResourceVersion: "7"},
				Data:       map[string][]byte{"xhs-auth-bundle": []byte(old), "unrelated-field": []byte("preserve-me")},
			})
			if scenario == "version-conflict" {
				client.PrependReactor("update", "secrets", func(action k8stesting.Action) (bool, kruntime.Object, error) {
					updated := action.(k8stesting.UpdateAction).GetObject().(*corev1.Secret)
					if updated.ResourceVersion != "7" {
						t.Error("Secret update lost resourceVersion")
					}
					return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "secrets"}, name, nil)
				})
			}
			if scenario == "save-failure" {
				client.PrependReactor("update", "secrets", func(k8stesting.Action) (bool, kruntime.Object, error) {
					return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "private-secret-name", nil)
				})
			}
			var acknowledgements atomic.Int32
			worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("missing Worker authentication")
				}
				switch r.URL.Path {
				case "/v1/auth/status":
					if scenario == "newer-cookie" {
						secret, _ := client.CoreV1().Secrets("tugantry").Get(ctx, name, metav1.GetOptions{})
						secret.Data["xhs-auth-bundle"] = []byte(newer)
						if _, err := client.CoreV1().Secrets("tugantry").Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
							t.Error(err)
						}
					}
					id := attempt
					if scenario == "missing-attempt" {
						id = ""
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"state": "persisting", "attemptId": id, "bundle": next})
				case "/v1/auth/ack":
					acknowledgements.Add(1)
					var input struct {
						Principal string
						AttemptID string `json:"attemptId"`
						Retain    bool   `json:"retainBundle"`
					}
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
						t.Error(err)
					}
					if input.Principal != "employee-a" || input.AttemptID != attempt || input.Retain {
						t.Error("ACK not bound to the persisted attempt")
					}
					secret, _ := client.CoreV1().Secrets("tugantry").Get(ctx, name, metav1.GetOptions{})
					if string(secret.Data["xhs-auth-bundle"]) != next {
						t.Error("ACK was sent before persistence")
					}
					if scenario == "ack-failure" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					_, _ = w.Write([]byte(`{"state":"authorized"}`))
				default:
					t.Error("unexpected Worker route")
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer worker.Close()
			k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", XiaohongshuWorkerURL: worker.URL, XiaohongshuWorkerToken: token})
			status, err := k.XiaohongshuAuthorization(ctx, "employee-a")
			if scenario == "success" {
				if err != nil || status.State != "authorized" {
					t.Fatalf("status=%s error=%v", status.State, err)
				}
			} else if err == nil {
				t.Fatal("expected an explicit failure")
			}
			want, ackCount := old, int32(0)
			if scenario == "success" || scenario == "ack-failure" {
				want, ackCount = next, 1
			}
			if scenario == "newer-cookie" {
				want = newer
			}
			secret, _ := client.CoreV1().Secrets("tugantry").Get(ctx, name, metav1.GetOptions{})
			if string(secret.Data["xhs-auth-bundle"]) != want || string(secret.Data["unrelated-field"]) != "preserve-me" {
				t.Fatal("unexpected credential or unrelated-field update")
			}
			if acknowledgements.Load() != ackCount {
				t.Fatalf("ACK count=%d want=%d", acknowledgements.Load(), ackCount)
			}
			if strings.Contains(logs.String(), "session") || strings.Contains(logs.String(), "private-secret-name") || strings.Contains(logs.String(), next) {
				t.Fatal("credential or raw storage error entered diagnostic logs")
			}
			wantEvent := "xhs_auth_persist_failed"
			if scenario == "success" {
				wantEvent = "xhs_auth_acknowledged"
			}
			if scenario == "ack-failure" {
				wantEvent = "xhs_auth_ack_failed"
			}
			if !strings.Contains(logs.String(), wantEvent) {
				t.Fatalf("missing outcome event %s", wantEvent)
			}
			if scenario == "success" {
				before := len(client.Actions())
				if err := k.persistXiaohongshuBundle(ctx, "employee-a", old, next); err != nil {
					t.Fatal(err)
				}
				for _, action := range client.Actions()[before:] {
					if action.GetVerb() == "update" {
						t.Fatal("idempotent save rewrote the Secret")
					}
				}
			}
		})
	}
}

func TestXiaohongshuBrowserProjectionExcludesPrivateAttemptAndDiagnostics(t *testing.T) {
	var internal xhsworker.AuthStatus
	err := json.Unmarshal([]byte(`{"state":"failed","error":"signature_verification_failed","stage":"confirming_session","attemptId":"12345678-1234-4234-8234-123456789012","bundle":"private-bundle","diagnostics":{"endpoint":"qrcode_status","httpStatus":400,"upstreamCode":300015,"exceptionType":"XhsApiError"}}`), &internal)
	if err != nil {
		t.Fatal(err)
	}
	public, err := json.Marshal(xhsAuthSettings(internal))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"attempt", "bundle", "diagnostics", "httpStatus", "upstreamCode", "qrcode_status", "XhsApiError"} {
		if strings.Contains(string(public), forbidden) {
			t.Fatalf("private field %s entered browser response", forbidden)
		}
	}
	if !strings.Contains(string(public), "signature_verification_failed") {
		t.Fatal("stable public error code lost")
	}
}

func TestXiaohongshuFailedAttemptDoesNotReplaceExistingCredentials(t *testing.T) {
	const token = "01234567890123456789012345678901"
	const previous = "previous-private-bundle"
	for _, reason := range []string{"verification_required", "signature_verification_failed", "upstream_api_error"} {
		t.Run(reason, func(t *testing.T) {
			ctx := context.Background()
			name := modelSecretName("employee")
			client := fake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry"}, Data: map[string][]byte{"xhs-auth-bundle": []byte(previous)}})
			worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/auth/status" {
					t.Error("failed attempt must not be acknowledged")
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"state": "failed", "error": reason})
			}))
			defer worker.Close()
			k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", XiaohongshuWorkerURL: worker.URL, XiaohongshuWorkerToken: token})
			status, err := k.XiaohongshuAuthorization(ctx, "employee")
			if err != nil || status.State != "failed" || status.Error != reason {
				t.Fatal("failure classification changed")
			}
			secret, _ := client.CoreV1().Secrets("tugantry").Get(ctx, name, metav1.GetOptions{})
			if string(secret.Data["xhs-auth-bundle"]) != previous {
				t.Fatal("failed login replaced prior credential")
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "update" || action.GetVerb() == "delete" {
					t.Fatal("failed login mutated the Secret")
				}
			}
		})
	}
}
