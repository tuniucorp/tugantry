package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
)

type GitCommitAuthor struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}
type GitCommitAuthorStore interface {
	GitCommitAuthor(context.Context, string) (GitCommitAuthor, error)
	ConfigureGitCommitAuthor(context.Context, string, GitCommitAuthor) error
}

func ValidGitCommitAuthor(a GitCommitAuthor) bool {
	if a.Name != strings.TrimSpace(a.Name) || a.Email != strings.TrimSpace(a.Email) || a.Name == "" || len(a.Name) > 128 || len(a.Email) > 254 || strings.ContainsAny(a.Name+a.Email, "<>\"\\") {
		return false
	}
	for _, r := range a.Name + a.Email {
		if unicode.IsControl(r) {
			return false
		}
	}
	m, err := mail.ParseAddress(a.Email)
	return err == nil && m.Address == a.Email && m.Name == "" && strings.Contains(a.Email, "@")
}
func gitAuthorData(a GitCommitAuthor) (map[string][]byte, error) {
	if !ValidGitCommitAuthor(a) {
		return nil, errors.New("invalid Git commit author")
	}
	raw, _ := json.Marshal(a)
	// Values cannot introduce additional Git config sections or options.
	config := fmt.Sprintf("[user]\n\tname = \"%s\"\n\temail = \"%s\"\n", a.Name, a.Email)
	return map[string][]byte{"git-author-json": raw, "git-author-config": []byte(config)}, nil
}
func decodeGitAuthor(raw []byte) (GitCommitAuthor, error) {
	if len(raw) == 0 {
		return GitCommitAuthor{}, nil
	}
	var a GitCommitAuthor
	if json.Unmarshal(raw, &a) != nil || !ValidGitCommitAuthor(a) {
		return a, errors.New("invalid stored Git commit author")
	}
	return a, nil
}
func (k *Kubernetes) GitCommitAuthor(ctx context.Context, owner string) (GitCommitAuthor, error) {
	s, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(owner), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return GitCommitAuthor{}, nil
	}
	if err != nil {
		return GitCommitAuthor{}, err
	}
	return decodeGitAuthor(s.Data["git-author-json"])
}
func (k *Kubernetes) ConfigureGitCommitAuthor(ctx context.Context, owner string, a GitCommitAuthor) error {
	data, err := gitAuthorData(a)
	if err != nil {
		return err
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
		s, err := secrets.Get(ctx, modelSecretName(owner), metav1.GetOptions{})
		if err != nil {
			return err
		}
		if s.Data == nil {
			s.Data = map[string][]byte{}
		}
		for key, value := range data {
			s.Data[key] = value
		}
		_, err = secrets.Update(ctx, s, metav1.UpdateOptions{})
		return err
	})
}
func (k *Kubernetes) gitAuthorVolume(owner string) corev1.Volume {
	optional := true
	return corev1.Volume{Name: "git-author", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: modelSecretName(owner), Optional: &optional, Items: []corev1.KeyToPath{{Key: "git-author-json", Path: "author.json"}, {Key: "git-author-config", Path: "config"}}}}}
}

var gitAuthorOwnerPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (b *Bridge) GitCommitAuthor(_ context.Context, owner string) (GitCommitAuthor, error) {
	if !gitAuthorOwnerPattern.MatchString(owner) {
		return GitCommitAuthor{}, errors.New("invalid Git author owner")
	}
	path := b.route(owner).GiteaCredentialFile
	if path == "" {
		return GitCommitAuthor{}, nil
	}
	b.giteaMu.Lock()
	defer b.giteaMu.Unlock()
	raw, err := os.ReadFile(filepath.Join(path+".authors", owner, "author.json"))
	if errors.Is(err, os.ErrNotExist) {
		return GitCommitAuthor{}, nil
	}
	if err != nil {
		return GitCommitAuthor{}, err
	}
	return decodeGitAuthor(raw)
}
func (b *Bridge) ConfigureGitCommitAuthor(_ context.Context, owner string, a GitCommitAuthor) error {
	data, err := gitAuthorData(a)
	if err != nil {
		return err
	}
	path := b.route(owner).GiteaCredentialFile
	if !gitAuthorOwnerPattern.MatchString(owner) || path == "" {
		return errors.New("local Git author configuration unavailable")
	}
	b.giteaMu.Lock()
	defer b.giteaMu.Unlock()
	path = filepath.Join(path+".authors", owner, "identity")
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	for suffix, key := range map[string]string{"author.json": "git-author-json", "config": "git-author-config"} {
		f, err := os.CreateTemp(filepath.Dir(path), ".git-author-*")
		if err != nil {
			return err
		}
		name := f.Name()
		defer os.Remove(name)
		if err = f.Chmod(0644); err != nil {
			f.Close()
			return err
		}
		if _, err = f.Write(data[key]); err != nil {
			f.Close()
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		if err = os.Rename(name, filepath.Join(filepath.Dir(path), suffix)); err != nil {
			return err
		}
	}
	return nil
}
