package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const (
	browserAppLabel     = "tugantry-browser-session"
	browserSessionLabel = "tugantry.io/browser-session"
	browserActivity     = "tugantry.io/browser-last-activity"
	browserExpires      = "tugantry.io/browser-expires-at"
	browserWorkerPort   = 8795
	maxBrowserPerOwner  = 3
	maxBrowserResponse  = 48 << 20
)

func (k *Kubernetes) AuthenticateBrowserRuntime(ctx context.Context, principal, token string) bool {
	if principal == "" || token == "" {
		return false
	}
	secret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil {
		return false
	}
	expected := secret.Data["browser-runtime-token"]
	return len(expected) == len(token) && subtle.ConstantTimeCompare(expected, []byte(token)) == 1
}

func (k *Kubernetes) ExecuteBrowser(ctx context.Context, principal string, request BrowserRequest) (BrowserResult, error) {
	name := browserPodName(principal, request.Session)
	lock := k.lock("browser/" + name)
	if err := lock.LockContext(ctx); err != nil {
		return BrowserResult{}, err
	}
	defer lock.Unlock()
	ownerLock := k.lock("browser-owner/" + principal)
	if err := ownerLock.LockContext(ctx); err != nil {
		return BrowserResult{}, err
	}
	pod, token, err := k.ensureBrowserPod(ctx, principal, request.Session, name)
	ownerLock.Unlock()
	if err != nil {
		return BrowserResult{}, err
	}
	body, _ := json.Marshal(request)
	workerURL := fmt.Sprintf("http://%s:%d/v1/execute", pod.Status.PodIP, browserWorkerPort)
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, workerURL, bytes.NewReader(body))
	if err != nil {
		return BrowserResult{}, err
	}
	httpRequest.Header.Set("Authorization", "Bearer "+token)
	httpRequest.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: k.cfg.RequestTimeout}
	response, err := client.Do(httpRequest)
	if err != nil {
		_ = k.client.CoreV1().Pods(k.cfg.Namespace).Delete(ctx, name, metav1.DeleteOptions{})
		return BrowserResult{}, fmt.Errorf("call browser worker: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = k.client.CoreV1().Pods(k.cfg.Namespace).Delete(ctx, name, metav1.DeleteOptions{})
		return BrowserResult{}, fmt.Errorf("browser worker status %d", response.StatusCode)
	}
	var result BrowserResult
	if err = json.NewDecoder(io.LimitReader(response.Body, maxBrowserResponse)).Decode(&result); err != nil {
		_ = k.client.CoreV1().Pods(k.cfg.Namespace).Delete(ctx, name, metav1.DeleteOptions{})
		return BrowserResult{}, fmt.Errorf("decode browser worker response: %w", err)
	}
	if request.Argv[0] == "close" || result.ExitCode != 0 {
		_ = k.client.CoreV1().Pods(k.cfg.Namespace).Delete(ctx, name, metav1.DeleteOptions{})
	} else {
		_ = k.touchBrowserPod(ctx, pod)
	}
	return result, nil
}

func (k *Kubernetes) ensureBrowserPod(ctx context.Context, principal, session, name string) (*corev1.Pod, string, error) {
	pods := k.client.CoreV1().Pods(k.cfg.Namespace)
	pod, err := pods.Get(ctx, name, metav1.GetOptions{})
	if err == nil && pod.Spec.Containers[0].Image != k.cfg.BrowserImage {
		if deleteErr := pods.Delete(ctx, name, metav1.DeleteOptions{}); deleteErr != nil && !apierrors.IsNotFound(deleteErr) {
			return nil, "", deleteErr
		}
		if err = k.waitBrowserDeleted(ctx, name); err != nil {
			return nil, "", err
		}
		pod = nil
		err = apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, name)
	}
	if apierrors.IsNotFound(err) {
		owned, listErr := pods.List(ctx, metav1.ListOptions{LabelSelector: ownerLabel + "=" + principal + ",app.kubernetes.io/name=" + browserAppLabel})
		if listErr != nil {
			return nil, "", listErr
		}
		if len(owned.Items) >= maxBrowserPerOwner {
			return nil, "", ErrRuntimeBusy
		}
		tokenBytes := make([]byte, 32)
		if _, err = rand.Read(tokenBytes); err != nil {
			return nil, "", err
		}
		token := base64.RawURLEncoding.EncodeToString(tokenBytes)
		created := k.browserPod(principal, session, name, token)
		pod, err = pods.Create(ctx, created, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			pod, err = pods.Get(ctx, name, metav1.GetOptions{})
		}
	}
	if err != nil {
		return nil, "", err
	}
	token := browserWorkerToken(pod)
	if token == "" {
		return nil, "", fmt.Errorf("browser worker token missing")
	}
	pod, err = k.waitBrowserReady(ctx, name)
	return pod, token, err
}

func (k *Kubernetes) browserPod(principal, session, name, token string) *corev1.Pod {
	now := time.Now().UTC()
	nonRoot, readOnly, allowEsc, automount := true, true, false, false
	uid := int64(10001)
	grace := int64(5)
	deadline := int64(k.cfg.BrowserMaxLifetime / time.Second)
	labels := map[string]string{
		"app.kubernetes.io/name": browserAppLabel, "app.kubernetes.io/part-of": "tugantry",
		"app.kubernetes.io/managed-by": "tugantry", ownerLabel: principal, browserSessionLabel: session,
	}
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels, Annotations: map[string]string{
		browserActivity: now.Format(time.RFC3339Nano), browserExpires: now.Add(k.cfg.BrowserMaxLifetime).Format(time.RFC3339Nano),
	}}, Spec: corev1.PodSpec{
		ServiceAccountName: "tugantry-browser", AutomountServiceAccountToken: &automount, RestartPolicy: corev1.RestartPolicyNever,
		TerminationGracePeriodSeconds: &grace, ActiveDeadlineSeconds: &deadline,
		SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: &nonRoot, RunAsUser: &uid, RunAsGroup: &uid, FSGroup: &uid, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
		Containers: []corev1.Container{{
			Name: "browser", Image: k.cfg.BrowserImage, ImagePullPolicy: corev1.PullIfNotPresent,
			Env:             []corev1.EnvVar{{Name: "BROWSER_WORKER_TOKEN", Value: token}},
			Ports:           []corev1.ContainerPort{{Name: "worker", ContainerPort: browserWorkerPort}},
			SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &allowEsc, ReadOnlyRootFilesystem: &readOnly, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
			Resources:       browserResources(k.cfg.ResourceProfile),
			VolumeMounts:    []corev1.VolumeMount{{Name: "tmp", MountPath: "/tmp"}, {Name: "dev-shm", MountPath: "/dev/shm"}},
			ReadinessProbe:  &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/readyz", Port: intstr.FromString("worker")}}, InitialDelaySeconds: 1, PeriodSeconds: 2},
			LivenessProbe:   &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromString("worker")}}, InitialDelaySeconds: 10, PeriodSeconds: 10},
		}},
		Volumes: []corev1.Volume{
			{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: resource.NewQuantity(1<<30, resource.BinarySI)}}},
			{Name: "dev-shm", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory, SizeLimit: resource.NewQuantity(256<<20, resource.BinarySI)}}},
		},
	}}
}

func browserResources(profile string) corev1.ResourceRequirements {
	if profile == "compact" {
		return corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("256Mi"), corev1.ResourceEphemeralStorage: resource.MustParse("256Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi"), corev1.ResourceEphemeralStorage: resource.MustParse("1Gi")}}
	}
	return corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: resource.MustParse("512Mi"), corev1.ResourceEphemeralStorage: resource.MustParse("256Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("2Gi"), corev1.ResourceEphemeralStorage: resource.MustParse("1Gi")}}
}

func (k *Kubernetes) waitBrowserReady(ctx context.Context, name string) (*corev1.Pod, error) {
	deadline := time.NewTimer(k.cfg.StartTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		pod, err := k.client.CoreV1().Pods(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
			return nil, fmt.Errorf("browser pod terminated with phase %s", pod.Status.Phase)
		}
		for _, condition := range pod.Status.Conditions {
			if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue && pod.Status.PodIP != "" {
				return pod, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, fmt.Errorf("browser pod readiness timeout")
		case <-ticker.C:
		}
	}
}

func (k *Kubernetes) waitBrowserDeleted(ctx context.Context, name string) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, err := k.client.CoreV1().Pods(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (k *Kubernetes) touchBrowserPod(ctx context.Context, pod *corev1.Pod) error {
	copy := pod.DeepCopy()
	if copy.Annotations == nil {
		copy.Annotations = map[string]string{}
	}
	copy.Annotations[browserActivity] = time.Now().UTC().Format(time.RFC3339Nano)
	_, err := k.client.CoreV1().Pods(k.cfg.Namespace).Update(ctx, copy, metav1.UpdateOptions{})
	return err
}

func browserWorkerToken(pod *corev1.Pod) string {
	if pod == nil || len(pod.Spec.Containers) == 0 {
		return ""
	}
	for _, value := range pod.Spec.Containers[0].Env {
		if value.Name == "BROWSER_WORKER_TOKEN" {
			return value.Value
		}
	}
	return ""
}

func browserPodName(principal, session string) string {
	sum := sha256.Sum256([]byte(principal + "\x00" + session))
	return "browser-" + hex.EncodeToString(sum[:12])
}

func (k *Kubernetes) reapBrowsers() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pods, err := k.client.CoreV1().Pods(k.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/managed-by=tugantry,app.kubernetes.io/name=" + browserAppLabel})
	if err != nil {
		return
	}
	now := time.Now()
	for _, pod := range pods.Items {
		last, lastErr := time.Parse(time.RFC3339Nano, pod.Annotations[browserActivity])
		expires, expiresErr := time.Parse(time.RFC3339Nano, pod.Annotations[browserExpires])
		if lastErr != nil || expiresErr != nil || now.Sub(last) >= k.cfg.BrowserIdle || now.After(expires) || pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
			_ = k.client.CoreV1().Pods(k.cfg.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{})
		}
	}
}

var _ BrowserRuntime = (*Kubernetes)(nil)
