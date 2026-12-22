package runtime

import (
	"context"
	"reflect"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestRuntimeReleaseWaitsForCompletedScaleToZero(t *testing.T) {
	for _, engine := range []string{"pi", "codex"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			owner := "employee"
			name := runtimeName(owner)
			one, zero := int32(1), int32(0)
			template := corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers:     []corev1.Container{{Name: "pi-agent", Image: "runtime:old", Env: []corev1.EnvVar{{Name: "RELEASE", Value: "old"}}}, {Name: "file-browser", Image: "files:old"}},
				InitContainers: []corev1.Container{{Name: "restore", Image: "runtime:old"}},
			}}
			sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test", Annotations: map[string]string{runtimeEngineAnnotation: engine}}, Spec: appsv1.StatefulSetSpec{Replicas: &one, Template: template}}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "test", Labels: map[string]string{ownerLabel: owner, appNameLabel: runtimeAppName}}, Spec: template.Spec, Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
			sts.Status = appsv1.StatefulSetStatus{CurrentRevision: "old-revision", UpdateRevision: "old-revision", UpdatedReplicas: 1}
			pod.Labels[appsv1.ControllerRevisionHashLabelKey] = "old-revision"
			client := fake.NewSimpleClientset(sts, pod)
			k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "test", PiImage: "runtime:new", CodexImage: "runtime:new", FileBrowserImage: "files:new", StartTimeout: 10 * time.Millisecond})
			k.runtimeProbe = func(context.Context, string) (RuntimeEngineState, error) {
				return RuntimeEngineState{Engine: engine, Active: 1}, nil
			}
			// Same path used by new Turns: even idle-between-Turns or active work
			// must not update images, init containers, env, or the File Browser.
			for i := 0; i < 2; i++ {
				if err := k.activateCurrentEngine(ctx, name, owner, engine); err != nil {
					t.Fatal(err)
				}
				got, _ := client.AppsV1().StatefulSets("test").Get(ctx, name, metav1.GetOptions{})
				if !reflect.DeepEqual(got.Spec.Template, template) {
					t.Fatal("active template changed on a new Turn")
				}
			}
			status, err := k.RuntimeStatus(ctx, owner)
			if err != nil || status.State != "ready" {
				t.Fatalf("old release should remain ready: %+v %v", status, err)
			}
			deadline, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			if err := k.waitForRuntimeSupervisor(deadline, owner, name, engine, func(string) {}); err != nil {
				t.Fatal(err)
			}
			sts.Spec.Replicas = &zero
			if _, err := client.AppsV1().StatefulSets("test").Update(ctx, sts, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			// A terminating old Pod must disappear before its template is updated.
			if err := k.ensure(ctx, name, owner, engine); err == nil {
				t.Fatal("updated before old Pod termination")
			}
			got, _ := client.AppsV1().StatefulSets("test").Get(ctx, name, metav1.GetOptions{})
			if !reflect.DeepEqual(got.Spec.Template, template) {
				t.Fatal("terminating template changed")
			}
			if err := client.CoreV1().Pods("test").Delete(ctx, pod.Name, metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
			if err := k.ensure(ctx, name, owner, engine); err != nil {
				t.Fatal(err)
			}
			got, _ = client.AppsV1().StatefulSets("test").Get(ctx, name, metav1.GetOptions{})
			if got.Spec.Template.Spec.Containers[0].Image != "runtime:new" || *got.Spec.Replicas != 0 {
				t.Fatal("cold activation did not prepare new image before scaling up")
			}
			// A still-serving Backend from the previous release cannot roll it back.
			got.Spec.Replicas = &one
			if _, err := client.AppsV1().StatefulSets("test").Update(ctx, got, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			k.cfg.PiImage = "runtime:old"
			k.cfg.CodexImage = "runtime:old"
			if err := k.ensure(ctx, name, owner, engine); err != nil {
				t.Fatal(err)
			}
			final, _ := client.AppsV1().StatefulSets("test").Get(ctx, name, metav1.GetOptions{})
			if !reflect.DeepEqual(final.Spec.Template, got.Spec.Template) {
				t.Fatal("old Backend reverted active template")
			}
		})
	}
}
