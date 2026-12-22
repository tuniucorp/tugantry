package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"tugantry/backend/internal/workspace"
)

func failedEmptyWorkspaceFixture(t *testing.T, owners ...string) (*Kubernetes, *workspace.Store, *verifiedRestore, workspace.WorkspaceInitializationIdentity) {
	t.Helper()
	k, store, client, owner, name, holder := restoreRuntimeFixture(t, owners...)
	installStatefulSetScaleReactors(t, client)
	ctx := context.Background()
	if _, err := client.CoreV1().PersistentVolumeClaims("test").Create(ctx, restoredClaim(owner, name, ""), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r, _, err := k.prepareVerifiedRestore(ctx, owner, name, holder, store)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.FailVerifiedRuntimeRestore(ctx, name, r.lifecycle.RestoreAttemptID, holder, "navigation_missing", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = client.AppsV1().StatefulSets("test").Create(ctx, &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err = client.CoreV1().Pods("test").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Labels: map[string]string{ownerLabel: owner, appNameLabel: runtimeAppName}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:new", VolumeMounts: []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}}}}, Volumes: []corev1.Volume{{Name: "workspace", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "workspace-" + name + "-0"}}}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return k, store, r, workspace.WorkspaceInitializationIdentity{ResourceKey: owner, Subject: "synthetic-subject", Username: "synthetic-user"}
}

func TestEmptyWorkspaceCoordinatorKeepsSourceAndNormalActivation(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("fresh=%v", fresh), func(t *testing.T) {
			k, store, previous, who := failedEmptyWorkspaceFixture(t)
			ctx, name := context.Background(), runtimeName(who.ResourceKey)
			init := &emptyWorkspaceInitialization{who: who, attempt: previous.lifecycle.RestoreAttemptID}
			if done, err := k.admitEmptyWorkspaceInitialization(ctx, name, previous.holder, init); err != nil || done {
				t.Fatalf("admit %v %v", done, err)
			}
			r, _, err := k.prepareVerifiedRestore(WithRestoreAttempt(ctx, init.attempt), who.ResourceKey, name, previous.holder, store)
			if err != nil {
				t.Fatal(err)
			}
			r.evidence.FreshClaim = fresh
			var initialized, activated bool
			var writes int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/readyz" {
					_ = json.NewEncoder(w).Encode(RuntimeEngineState{Engine: "pi", RestoreRequired: true, EmptyInitializationVersion: 1})
					return
				}
				if req.Header.Get("X-TuGantry-Principal") != who.ResourceKey || req.Header.Get("X-TuGantry-Restore-Attempt") != init.attempt {
					t.Error("unbound identity")
				}
				report := workspace.RestoreNavigationReport{Version: 1, SchemaVersion: 5, Integrity: "ok", Projects: 1, Tasks: 1, Digest: strings.Repeat("e", 64), AttemptID: init.attempt, Activated: activated}
				switch req.URL.Path {
				case "/v1/storage/initialize-empty":
					writes++
					initialized = true
					life, _ := store.RuntimeStorage(ctx, name)
					e, _ := workspace.DecodeRuntimeRestoreEvidence(life.RestoreEvidence)
					if e.Version != 2 || e.Initialization == nil || e.Initialization.ConfirmedBy != who.Subject {
						t.Error("workspace write preceded durable consent")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"report": report, "inventoryDigest": strings.Repeat("f", 64)})
				case "/v1/storage/restore-check":
					if !initialized {
						w.WriteHeader(409)
						_ = json.NewEncoder(w).Encode(map[string]string{"error": "navigation_missing"})
						return
					}
					_ = json.NewEncoder(w).Encode(report)
				case "/v1/storage/restore-activate":
					activated = true
					report.Activated = true
					_ = json.NewEncoder(w).Encode(report)
				default:
					t.Errorf("unexpected request %s", req.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			bridge := NewBridge(server.URL, "synthetic-bridge-token", time.Second)
			if err = k.initializeVerifiedEmptyWorkspace(ctx, who.ResourceKey, name, "deepseek-flash", init, r, bridge); err != nil {
				t.Fatal(err)
			}
			if activated {
				t.Fatal("helper bypassed ordinary activation")
			}
			if err = k.finishVerifiedRestore(ctx, who.ResourceKey, name, r, bridge); err != nil {
				t.Fatal(err)
			}
			life, _ := store.RuntimeStorage(ctx, name)
			if life.State != workspace.RuntimeStorageHot || life.MountGeneration != 2 || writes != 1 {
				t.Fatalf("life %+v writes %d", life, writes)
			}
			if done, err := k.admitEmptyWorkspaceInitialization(ctx, name, previous.holder, init); err != nil || !done {
				t.Fatal(done, err)
			}
			points, err := store.ReadyRuntimeSnapshots(ctx, name)
			if err != nil || len(points) != 1 || !points[0].Pinned || points[0].SourcePVCUID != "source-uid" {
				t.Fatal("source snapshot was modified", points, err)
			}

		})
	}
}

func TestEmptyWorkspaceRejectsBeforeWriteForOldRuntimeWrongSourceAndLostLease(t *testing.T) {
	for _, mode := range []string{"old-runtime", "source-owner", "changed-pvc", "lease-lost", "existing-navigation", "business-references", "wrong-mount", "subpath", "overlay", "pending-claim", "unpinned-snapshot"} {
		t.Run(mode, func(t *testing.T) {
			k, store, previous, who := failedEmptyWorkspaceFixture(t)
			ctx, name := context.Background(), runtimeName(who.ResourceKey)
			init := &emptyWorkspaceInitialization{who: who, attempt: previous.lifecycle.RestoreAttemptID}
			if _, err := k.admitEmptyWorkspaceInitialization(ctx, name, previous.holder, init); err != nil {
				t.Fatal(err)
			}
			r, _, err := k.prepareVerifiedRestore(ctx, who.ResourceKey, name, previous.holder, store)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "source-owner":
				k.readRecoverySnapshot = func(context.Context, string) (recoverySnapshotInfo, error) {
					return recoverySnapshotInfo{UID: r.evidence.SnapshotUID, Owner: "someone-else", Ready: true}, nil
				}
			case "changed-pvc":
				claim, _ := k.client.CoreV1().PersistentVolumeClaims("test").Get(ctx, "workspace-"+name+"-0", metav1.GetOptions{})
				claim.UID = "replacement"
				_, err = k.client.CoreV1().PersistentVolumeClaims("test").Update(ctx, claim, metav1.UpdateOptions{})
				if err != nil {
					t.Fatal(err)
				}
			case "lease-lost":
				if err = store.ReleaseControlLease(ctx, name+"/engine", previous.holder); err != nil {
					t.Fatal(err)
				}
			case "wrong-mount", "subpath", "overlay":
				pod, _ := k.client.CoreV1().Pods("test").Get(ctx, name+"-0", metav1.GetOptions{})
				if mode == "wrong-mount" {
					pod.Spec.Volumes[0].PersistentVolumeClaim.ClaimName = "another-claim"
				}
				if mode == "subpath" {
					pod.Spec.Containers[0].VolumeMounts[0].SubPath = "empty"
				}
				if mode == "overlay" {
					pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "other", MountPath: "/workspace/.tugantry"})
				}
				if _, err = k.client.CoreV1().Pods("test").Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			case "pending-claim":
				claim, _ := k.client.CoreV1().PersistentVolumeClaims("test").Get(ctx, "workspace-"+name+"-0", metav1.GetOptions{})
				claim.Status.Phase = corev1.ClaimPending
				if _, err = k.client.CoreV1().PersistentVolumeClaims("test").UpdateStatus(ctx, claim, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			case "unpinned-snapshot":
				point := r.point
				point.Pinned = false
				if err = store.UpsertRuntimeSnapshot(ctx, point, time.Now()); err != nil {
					t.Fatal(err)
				}
			case "business-references":
				if _, err = store.CreateProject(ctx, who.Subject, "historical"); err != nil {
					t.Fatal(err)
				}
			}
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/readyz" {
					version := 1
					if mode == "old-runtime" {
						version = 0
					}
					_ = json.NewEncoder(w).Encode(RuntimeEngineState{Engine: "pi", RestoreRequired: true, EmptyInitializationVersion: version})
					return
				}
				if req.Method == http.MethodPost {
					writes.Add(1)
					w.WriteHeader(500)
					return
				}
				if mode == "existing-navigation" {
					_ = json.NewEncoder(w).Encode(workspace.RestoreNavigationReport{Version: 1, SchemaVersion: 5, Integrity: "ok", Digest: strings.Repeat("a", 64), AttemptID: init.attempt})
					return
				}
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "navigation_missing"})
			}))
			defer server.Close()
			if err = k.initializeVerifiedEmptyWorkspace(ctx, who.ResourceKey, name, "deepseek-flash", init, r, NewBridge(server.URL, "token", time.Second)); err == nil || writes.Load() != 0 {
				t.Fatalf("unsafe write err=%v calls=%d", err, writes.Load())
			}
		})
	}
}

func TestEmptyWorkspaceUnknownInstallCannotActivateOrReplay(t *testing.T) {
	k, store, previous, who := failedEmptyWorkspaceFixture(t)
	ctx, name := context.Background(), runtimeName(who.ResourceKey)
	init := &emptyWorkspaceInitialization{who: who, attempt: previous.lifecycle.RestoreAttemptID}
	_, _ = k.admitEmptyWorkspaceInitialization(ctx, name, previous.holder, init)
	r, _, _ := k.prepareVerifiedRestore(ctx, who.ResourceKey, name, previous.holder, store)
	installed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/readyz" {
			_ = json.NewEncoder(w).Encode(RuntimeEngineState{Engine: "pi", RestoreRequired: true, EmptyInitializationVersion: 1})
			return
		}
		if req.URL.Path == "/v1/storage/initialize-empty" {
			installed = true
			w.WriteHeader(503)
			return
		}
		if !installed {
			w.WriteHeader(409)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "navigation_missing"})
			return
		}
		if req.Method == http.MethodPost {
			t.Error("unknown install activated")
		}
		_ = json.NewEncoder(w).Encode(workspace.RestoreNavigationReport{Version: 1, SchemaVersion: 5, Integrity: "ok", Projects: 1, Tasks: 1, Digest: strings.Repeat("a", 64), AttemptID: init.attempt})
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	if err := k.initializeVerifiedEmptyWorkspace(ctx, who.ResourceKey, name, "deepseek-flash", init, r, bridge); err == nil {
		t.Fatal("unknown install accepted")
	}
	if err := k.finishVerifiedRestore(ctx, who.ResourceKey, name, r, bridge); restoreErrorCode(err) != "workspace_initialization_incomplete" {
		t.Fatal(err)
	}
	if err := k.initializeVerifiedEmptyWorkspace(ctx, who.ResourceKey, name, "deepseek-flash", init, r, bridge); err == nil {
		t.Fatal("initialization replayed")
	}
}

func TestTwoBackendsSerializeEmptyWorkspaceConfirmation(t *testing.T) {
	k, store, previous, who := failedEmptyWorkspaceFixture(t)
	ctx, name := context.Background(), runtimeName(who.ResourceKey)
	if err := store.ReleaseControlLease(ctx, name+"/engine", previous.holder); err != nil {
		t.Fatal(err)
	}
	second := newKubernetesWithClient(k.client, k.cfg)
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for _, backend := range []*Kubernetes{k, second} {
		wg.Add(1)
		go func(backend *Kubernetes) {
			defer wg.Done()
			locked, holder, release, err := backend.acquireControlLockWithLease(ctx, name+"/engine")
			if err != nil {
				t.Error(err)
				return
			}
			defer release()
			if _, err = backend.admitEmptyWorkspaceInitialization(locked, name, holder, &emptyWorkspaceInitialization{who: who, attempt: previous.lifecycle.RestoreAttemptID}); err == nil {
				accepted.Add(1)
			}
		}(backend)
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("accepted=%d", accepted.Load())
	}
}
