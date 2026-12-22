package runtime

import (
	"context"
	"errors"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"reflect"
)

// RuntimeImageUpdater only updates the authenticated employee's current engine.
type RuntimeImageUpdater interface {
	UpdateRuntimeImage(context.Context, string) (bool, error)
}

var errRuntimeImageCurrent = errors.New("runtime image already current")

func (k *Kubernetes) runtimeImageUpdate(ctx context.Context, owner string) (string, bool, error) {
	sts, err := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, runtimeName(owner), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	engine := statefulSetEngine(sts)
	target, err := k.imageForEngine(engine)
	if err != nil {
		return "", false, err
	}
	applied, err := k.appliedRuntimeImage(sts)
	if err != nil {
		return "", false, err
	}
	return engine, applied != target || !k.runtimeGitAuthorConfigured(sts.Spec.Template.Spec, owner), nil
}

func (k *Kubernetes) UpdateRuntimeImage(ctx context.Context, owner string) (bool, error) {
	engine, changed, err := k.runtimeImageUpdate(ctx, owner)
	if err != nil || !changed {
		return false, err
	}
	// Recheck under the existing distributed engine lock. Reuse storage recovery,
	// busy checks, Open Design quiescence and credential snapshots before stopping.
	_, err = k.startBridgeForEngineUpdate(ctx, owner, runtimeName(owner), engine, true, true)
	if errors.Is(err, errRuntimeImageCurrent) {
		return false, nil
	}
	return err == nil, err
}

// Check the required author projection as well as the image. Older templates can
// carry the current image and env while still missing the actual Secret mount.
func (k *Kubernetes) runtimeGitAuthorConfigured(spec corev1.PodSpec, owner string) bool {
	expected := k.gitAuthorVolume(owner)
	volumeOK := false
	for _, v := range spec.Volumes {
		if v.Name != expected.Name {
			continue
		}
		if v.Secret == nil {
			return false
		}
		// The API server defaults this field; it does not affect the projection contract.
		expected.Secret.DefaultMode = v.Secret.DefaultMode
		volumeOK = reflect.DeepEqual(v.VolumeSource, expected.VolumeSource)
	}
	if !volumeOK {
		return false
	}
	for _, c := range spec.Containers {
		if c.Name != "pi-agent" {
			continue
		}
		mountOK := false
		for _, m := range c.VolumeMounts {
			if m.Name == "git-author" && m.MountPath == "/var/run/tugantry/git-author" && m.ReadOnly && m.SubPath == "" && m.SubPathExpr == "" {
				mountOK = true
			}
		}
		envOK := 0
		for _, e := range c.Env {
			if e.ValueFrom != nil {
				continue
			}
			if e.Name == "GIT_CONFIG_GLOBAL" && e.Value == "/var/run/tugantry/git-author/config" {
				envOK++
			}
			if e.Name == "TUGANTRY_GIT_AUTHOR_FILE" && e.Value == "/var/run/tugantry/git-author/author.json" {
				envOK++
			}
		}
		return mountOK && envOK == 2
	}
	return false
}
