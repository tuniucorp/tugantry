package runtime

import (
	"context"
	"errors"
	"io"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"net/http"
	"strings"
	"testing"
	"time"
)

type runtimeRoundTripFunc func(*http.Request) (*http.Response, error)

func (f runtimeRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRuntimeUpdateChecksOnlyCurrentEngineWithoutMutation(t *testing.T) {
	for _, engine := range []string{"pi", "codex"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			owner := "alice"
			one := int32(1)
			sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: runtimeName(owner), Namespace: "test", Annotations: map[string]string{runtimeEngineAnnotation: engine}}, Spec: appsv1.StatefulSetSpec{Replicas: &one, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:current"}}}}}}
			seed := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{})
			sts.Spec.Template.Spec.Volumes = []corev1.Volume{seed.gitAuthorVolume(owner)}
			sts.Spec.Template.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "git-author", MountPath: "/var/run/tugantry/git-author", ReadOnly: true}}
			sts.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "GIT_CONFIG_GLOBAL", Value: "/var/run/tugantry/git-author/config"}, {Name: "TUGANTRY_GIT_AUTHOR_FILE", Value: "/var/run/tugantry/git-author/author.json"}}
			client := fake.NewSimpleClientset(sts)
			k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "test", PiImage: "runtime:current", CodexImage: "runtime:current"})
			if engine == "pi" {
				k.cfg.CodexImage = "other:new"
			} else {
				k.cfg.PiImage = "other:new"
			}
			changed, err := k.UpdateRuntimeImage(ctx, owner)
			if changed || err != nil {
				t.Fatalf("up to date: %v %v", changed, err)
			}
			for _, a := range client.Actions() {
				if a.GetVerb() != "get" {
					t.Fatalf("no-op mutated %v", a)
				}
			}
			if engine == "pi" {
				k.cfg.PiImage = "runtime:new"
			} else {
				k.cfg.CodexImage = "runtime:new"
			}
			actual, changed, err := k.runtimeImageUpdate(ctx, owner)
			if actual != engine || !changed || err != nil {
				t.Fatalf("%s %v %v", actual, changed, err)
			}
			// A pending lifecycle transition is never replaced by a manual update.
			sts.Annotations[runtimeSwitchAnnotation] = engine
			sts.Annotations[runtimeSwitchStartedAnnotation] = time.Now().UTC().Format(time.RFC3339Nano)
			client.AppsV1().StatefulSets("test").Update(ctx, sts, metav1.UpdateOptions{})
			if err := k.activateEngineImage(ctx, runtimeName(owner), owner, engine, true); !errors.Is(err, ErrRuntimeBusy) {
				t.Fatalf("transition: %v", err)
			}
			delete(sts.Annotations, runtimeSwitchAnnotation)
			client.AppsV1().StatefulSets("test").Update(ctx, sts, metav1.UpdateOptions{})
			oldTransport := http.DefaultTransport
			defer func() { http.DefaultTransport = oldTransport }()
			http.DefaultTransport = runtimeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"engine":"` + engine + `","active":1,"queued":0}`)), Header: make(http.Header)}, nil
			})
			if err := k.activateEngineImage(ctx, runtimeName(owner), owner, engine, true); !errors.Is(err, ErrRuntimeBusy) {
				t.Fatalf("active turn: %v", err)
			}
			unchanged, _ := client.AppsV1().StatefulSets("test").Get(ctx, runtimeName(owner), metav1.GetOptions{})
			if unchanged.Spec.Template.Spec.Containers[0].Image != "runtime:current" || *unchanged.Spec.Replicas != 1 {
				t.Fatal("busy runtime modified")
			}
			zero := int32(0)
			sts.Spec.Replicas = &zero
			client.AppsV1().StatefulSets("test").Update(ctx, sts, metav1.UpdateOptions{})
			if err := k.activateEngineImage(ctx, runtimeName(owner), owner, engine, true); err != nil {
				t.Fatal(err)
			}
			updated, _ := client.AppsV1().StatefulSets("test").Get(ctx, runtimeName(owner), metav1.GetOptions{})
			if updated.Spec.Template.Spec.Containers[0].Image != "runtime:new" {
				t.Fatal("same-engine image was not updated")
			}

		})
	}
}

func TestRuntimeUpdateRecoversExpiredSwitchInSingleRequest(t *testing.T) {
	ctx := context.Background()
	owner := "alice"
	name := runtimeName(owner)
	zero := int32(0)
	client := fake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test", Annotations: map[string]string{
			runtimeEngineAnnotation: "codex", runtimeSwitchAnnotation: "codex",
			runtimeSwitchStartedAnnotation: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
		}},
		Spec: appsv1.StatefulSetSpec{Replicas: &zero, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:old"}},
		}}},
	})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "test", CodexImage: "runtime:new", StartTimeout: time.Minute})
	// No preceding status GET and no second update attempt.
	if err := k.activateEngineImage(ctx, name, owner, "codex", true); err != nil {
		t.Fatal(err)
	}
	sts, err := client.AppsV1().StatefulSets("test").Get(ctx, name, metav1.GetOptions{})
	if err != nil || sts.Spec.Template.Spec.Containers[0].Image != "runtime:new" {
		t.Fatalf("first update did not apply new image: %v", err)
	}
}

func TestRuntimeUpdateDetectsAndRepairsAuthorTemplateWithCurrentImage(t *testing.T) {
	for _, engine := range []string{"pi", "codex"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			owner := "alice"
			name := runtimeName(owner)
			zero := int32(0)
			client := fake.NewSimpleClientset(&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test", Annotations: map[string]string{runtimeEngineAnnotation: engine}}, Spec: appsv1.StatefulSetSpec{Replicas: &zero, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:current"}}}}}})
			k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "test", PiImage: "runtime:current", CodexImage: "runtime:current", FileBrowserImage: "files:current"})
			_, changed, err := k.runtimeImageUpdate(ctx, owner)
			if err != nil || !changed {
				t.Fatal("missing mount considered current", changed, err)
			}
			if err := k.activateEngineImage(ctx, name, owner, engine, true); err != nil {
				t.Fatal(err)
			}
			_, changed, err = k.runtimeImageUpdate(ctx, owner)
			if err != nil || changed {
				t.Fatal("repair did not converge", changed, err)
			}
			sts, _ := client.AppsV1().StatefulSets("test").Get(ctx, name, metav1.GetOptions{})
			for _, tc := range []struct {
				name   string
				mutate func(*corev1.PodSpec)
			}{
				{"missing mount", func(s *corev1.PodSpec) { s.Containers[0].VolumeMounts = nil }},
				{"missing env", func(s *corev1.PodSpec) { s.Containers[0].Env = nil }},
				{"wrong owner", func(s *corev1.PodSpec) {
					for i := range s.Volumes {
						if s.Volumes[i].Name == "git-author" {
							s.Volumes[i].Secret.SecretName = modelSecretName("bob")
						}
					}
				}},
				{"extra secret field", func(s *corev1.PodSpec) {
					for i := range s.Volumes {
						if s.Volumes[i].Name == "git-author" {
							s.Volumes[i].Secret.Items = append(s.Volumes[i].Secret.Items, corev1.KeyToPath{Key: "gitea-token", Path: "token"})
						}
					}
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					spec := sts.Spec.Template.Spec.DeepCopy()
					tc.mutate(spec)
					if k.runtimeGitAuthorConfigured(*spec, owner) {
						t.Fatal("invalid template accepted")
					}
				})
			}
		})
	}
}
