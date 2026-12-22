package runtime

import (
	"context"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"os"
	"path/filepath"
	"testing"
)

func TestGitCommitAuthorValidation(t *testing.T) {
	if !ValidGitCommitAuthor(GitCommitAuthor{"张三", "zhangsan@example.com"}) {
		t.Fatal("valid author rejected")
	}
	for _, a := range []GitCommitAuthor{{"", "a@b.com"}, {"Alice\n[include]", "a@b.com"}, {"Alice\"", "a@b.com"}, {"Alice", "Alice <a@b.com>"}, {"Alice", "a@b.com\n"}, {"Alice", "invalid"}} {
		if ValidGitCommitAuthor(a) {
			t.Fatalf("accepted invalid author %#v", a)
		}
	}
}
func TestGitAuthorSecretIsolationAndProjection(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName("alice"), Namespace: "tugantry"}, Data: map[string][]byte{"gitea-token": []byte("retained-token")}})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	a := GitCommitAuthor{"Alice", "alice@example.com"}
	if err := k.ConfigureGitCommitAuthor(ctx, "alice", a); err != nil {
		t.Fatal(err)
	}
	got, err := k.GitCommitAuthor(ctx, "alice")
	if err != nil || got != a {
		t.Fatal(got, err)
	}
	other, err := k.GitCommitAuthor(ctx, "bob")
	if err != nil || other.Name != "" {
		t.Fatal("cross-owner read", other, err)
	}
	s, _ := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("alice"), metav1.GetOptions{})
	if string(s.Data["gitea-token"]) != "retained-token" {
		t.Fatal("PAT overwritten")
	}
	v := k.gitAuthorVolume("alice").Secret
	if v.SecretName != modelSecretName("alice") || len(v.Items) != 2 {
		t.Fatal("wrong projection")
	}
	for _, i := range v.Items {
		if i.Key != "git-author-json" && i.Key != "git-author-config" {
			t.Fatal("credential projected")
		}
	}
}
func TestLocalGitAuthorIndependentOfToken(t *testing.T) {
	b := &Bridge{}
	path := filepath.Join(t.TempDir(), "credential.json")
	if err := b.SetLocalGiteaCredentialFile(path); err != nil {
		t.Fatal(err)
	}
	a := GitCommitAuthor{"Local User", "local@example.com"}
	if err := b.ConfigureGitCommitAuthor(context.Background(), "alice", a); err != nil {
		t.Fatal(err)
	}
	got, err := b.GitCommitAuthor(context.Background(), "alice")
	if err != nil || got != a {
		t.Fatal(got, err)
	}
	other, err := b.GitCommitAuthor(context.Background(), "bob")
	if err != nil || other.Name != "" {
		t.Fatal("local author crossed owner", other, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("author save created PAT file")
	}
	if _, err := os.Stat(filepath.Join(path+".authors", "alice", "config")); err != nil {
		t.Fatal(err)
	}
}

func TestExistingRuntimeReceivesGitAuthorMountOnColdActivation(t *testing.T) {
	for _, engine := range []string{"pi", "codex"} {
		t.Run(engine, func(t *testing.T) {
			ctx := context.Background()
			owner := "alice"
			name := runtimeName(owner)
			zero := int32(0)
			client := fake.NewSimpleClientset(&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Annotations: map[string]string{runtimeEngineAnnotation: engine}}, Spec: appsv1.StatefulSetSpec{Replicas: &zero, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", VolumeMounts: []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}}}}}}}})
			k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test", CodexImage: "codex:test", FileBrowserImage: "files:test", BridgeSecret: "backend-secrets", ModelSecret: "model-secrets"})
			for i := 0; i < 2; i++ {
				if err := k.ensure(ctx, name, owner, engine); err != nil {
					t.Fatal(err)
				}
			}
			sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, m := range sts.Spec.Template.Spec.Containers[0].VolumeMounts {
				if m.Name == "git-author" {
					count++
					if !m.ReadOnly || m.MountPath != "/var/run/tugantry/git-author" || m.SubPath != "" {
						t.Fatal(m)
					}
				}
			}
			if count != 1 {
				t.Fatal("missing or duplicate author mount", count)
			}
			count = 0
			for _, v := range sts.Spec.Template.Spec.Volumes {
				if v.Name == "git-author" {
					count++
					if v.Secret == nil || v.Secret.SecretName != modelSecretName(owner) || len(v.Secret.Items) != 2 {
						t.Fatal(v)
					}
				}
			}
			if count != 1 {
				t.Fatal("missing or duplicate author projection", count)
			}
		})
	}
}
