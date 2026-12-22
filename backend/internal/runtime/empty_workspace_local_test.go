package runtime

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"tugantry/backend/internal/workspace"
)

// Opt-in local integration: real Node Bridge and SQLite workspace, fake
// Kubernetes and isolated control DB. It cannot contact a cluster or a model.
func TestEmptyWorkspaceLocalBridgeEndToEnd(t *testing.T) {
	node := os.Getenv("TUGANTRY_TEST_NODE")
	if node == "" {
		t.Skip("set TUGANTRY_TEST_NODE to run the local Node Bridge integration")
	}
	for _, owner := range []string{"synthetic-owner-one", "synthetic-owner-two"} {
		t.Run(owner, func(t *testing.T) {
			k, store, previous, who := failedEmptyWorkspaceFixture(t, owner)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			name := runtimeName(owner)
			if err := store.ReleaseControlLease(ctx, name+"/engine", previous.holder); err != nil {
				t.Fatal(err)
			}
			k.cfg.StartTimeout = 5 * time.Second
			k.cfg.RequestTimeout = 5 * time.Second
			k.cfg.BridgeToken = "synthetic-local-integration-master-token"
			k.probeInterval = 10 * time.Millisecond
			set, _ := k.client.AppsV1().StatefulSets("test").Get(ctx, name, metav1.GetOptions{})
			one := int32(1)
			set.Spec.Replicas = &one
			set.Spec.Template.Spec.Containers = []corev1.Container{{Name: "pi-agent", Image: "runtime:new"}}
			if _, err := k.client.AppsV1().StatefulSets("test").Update(ctx, set, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			pod, err := k.client.CoreV1().Pods("test").Get(ctx, name+"-0", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue}}, ContainerStatuses: []corev1.ContainerStatus{{Name: "pi-agent", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}
			if _, err = k.client.CoreV1().Pods("test").UpdateStatus(ctx, pod, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}

			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			work := filepath.Join(root, "workspace")
			home := filepath.Join(root, "home")
			for _, dir := range []string{work, home, filepath.Join(work, ".tugantry/filebrowser"), filepath.Join(work, "projects/.tugantry-browser")} {
				if err = os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			aux := filepath.Join(work, ".tugantry/filebrowser/filebrowser.db")
			if err = os.WriteFile(aux, []byte("synthetic preferences"), 0600); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := listener.Addr().(*net.TCPAddr).Port
			listener.Close()
			entry, err := filepath.Abs("../../../runtime/bridge.mjs")
			if err != nil {
				t.Fatal(err)
			}
			command := exec.CommandContext(ctx, node, entry)
			command.Dir = work
			command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "PORT=" + strconv.Itoa(port), "PI_WORKSPACE=" + work, "RESOURCE_KEY=" + owner, "BRIDGE_TOKEN=" + k.employeeBridgeToken(name), "TUGANTRY_RUNTIME_ENGINE=pi", "TUGANTRY_MODEL_PROVIDER=litellm", "TUGANTRY_MODEL_ID=deepseek-flash", "TUGANTRY_LITELLM_MODELS=deepseek-flash", "TUGANTRY_LITELLM_BASE_URL=https://127.0.0.1:1/v1", "TUGANTRY_LITELLM_API_KEY=synthetic-no-real-key", "TUGANTRY_STORAGE_RESTORE_REQUIRED=1"}
			output, err := os.Create(filepath.Join(root, "bridge.log"))
			if err != nil {
				t.Fatal(err)
			}
			defer output.Close()
			command.Stdout = output
			command.Stderr = output
			if err = command.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
			base := fmt.Sprintf("http://127.0.0.1:%d", port)
			transport := &http.Transport{Proxy: nil}
			defer transport.CloseIdleConnections()
			local := &http.Client{Transport: transport, Timeout: time.Second}
			ready := false
			for i := 0; i < 100; i++ {
				res, e := local.Get(base + "/readyz")
				if e == nil {
					res.Body.Close()
					if res.StatusCode == 200 {
						ready = true
						break
					}
				}
				time.Sleep(25 * time.Millisecond)
			}
			if !ready {
				data, _ := os.ReadFile(filepath.Join(root, "bridge.log"))
				t.Fatalf("local Bridge not ready: %s", data)
			}
			for _, c := range []struct {
				token, principal string
				want             int
			}{
				{"", owner, http.StatusUnauthorized},
				{k.employeeBridgeToken(name), "different-owner", http.StatusForbidden},
			} {
				req, _ := http.NewRequest(http.MethodPost, base+"/v1/storage/initialize-empty", nil)
				req.Header.Set("Authorization", "Bearer "+c.token)
				req.Header.Set("X-TuGantry-Principal", c.principal)
				res, err := local.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != c.want {
					t.Fatalf("initialization authorization = %d", res.StatusCode)
				}
			}
			old := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = old })
			target, _ := url.Parse(base)
			http.DefaultTransport = observerTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != name+".test.svc.cluster.local:8787" {
					return nil, fmt.Errorf("unexpected host in local test")
				}
				copy := req.Clone(req.Context())
				copy.URL.Scheme = target.Scheme
				copy.URL.Host = target.Host
				return transport.RoundTrip(copy)
			})
			// No initialization endpoint exists on the normal warm path.
			bridge := k.runtimeBridge(name)
			if _, err = bridge.CheckWorkspaceRestore(ctx, owner, previous.lifecycle.RestoreAttemptID); restoreErrorCode(err) != "navigation_missing" {
				t.Fatal(err)
			}
			for range 2 {
				status, err := k.InitializeEmptyWorkspace(ctx, who, previous.lifecycle.RestoreAttemptID)
				if err != nil || status.State != "ready" {
					data, _ := os.ReadFile(filepath.Join(root, "bridge.log"))
					t.Fatalf("status %+v err %v\n%s", status, err, data)
				}
			}
			life, _ := store.RuntimeStorage(ctx, name)
			if life.State != workspace.RuntimeStorageHot || life.MountGeneration != 2 {
				t.Fatalf("life %+v", life)
			}
			before, err := bridge.List(ctx, owner)
			if err != nil || len(before) != 1 || len(before[0].Tasks) != 1 {
				t.Fatalf("defaults %+v %v", before, err)
			}
			for range 2 {
				if err = bridge.MigrateNavigation(ctx, owner, workspace.NavigationSnapshot{Version: 3}); err != nil {
					t.Fatal(err)
				}
			}
			after, err := bridge.List(ctx, owner)
			if err != nil || len(after) != 1 || after[0].ID != before[0].ID || after[0].Tasks[0].ID != before[0].Tasks[0].ID {
				t.Fatal("bootstrap duplicated defaults", after, err)
			}
			if data, _ := os.ReadFile(aux); string(data) != "synthetic preferences" {
				t.Fatal("auxiliary state changed")
			}
		})
	}
}
