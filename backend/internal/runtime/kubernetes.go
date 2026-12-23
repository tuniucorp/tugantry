package runtime

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"tugantry/backend/internal/contextlock"
	"tugantry/backend/internal/litellm"
	"tugantry/backend/internal/modelcatalog"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/plugins"
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/workspace"
	"tugantry/backend/internal/xhsworker"

	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/sync/singleflight"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	appslisters "k8s.io/client-go/listers/apps/v1"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/retry"
)

const (
	ownerLabel                     = "tugantry.io/resource-owner"
	appNameLabel                   = "app.kubernetes.io/name"
	runtimeAppName                 = "pi-runtime"
	runtimeEngineAnnotation        = "tugantry.io/runtime-engine"
	runtimeSwitchAnnotation        = "tugantry.io/runtime-switch-target"
	runtimeSwitchStartedAnnotation = "tugantry.io/runtime-switch-started-at"
	runtimeLastNodeAnnotation      = "tugantry.io/runtime-last-node"
	runtimePreferredNodeAnnotation = "tugantry.io/runtime-preferred-node"
	liteLLMRestartAnnotation       = "tugantry.io/litellm-runtime-restart-required"
	runtimeReadyPollInterval       = 500 * time.Millisecond
	runtimeReadyProbeTimeout       = time.Second
	controlLeaseTTL                = 90 * time.Second
	controlLeaseRenewInterval      = 30 * time.Second
	dingTalkSyncTimeout            = 10 * time.Second
)

const (
	dingTalkSyncUpdated       = "updated"
	dingTalkSyncUnchanged     = "unchanged"
	dingTalkSyncNotAuthorized = "not_authorized"
	dingTalkSyncBusy          = "busy"
	dingTalkSyncFailed        = "failed"
)

type KubernetesConfig struct {
	CompanyDefaultModel                                                                                                                                                                                  string
	StorageClass                                                                                                                                                                                         string
	BackendServiceName, LLMProvider                                                                                                                                                                      string
	Namespace, Environment, Image, PiImage, CodexImage, FileBrowserImage, BrowserImage, BridgeToken, BridgeSecret, ModelSecret, LiteLLMBaseURL, DreaminaBackendURL, BrowserBackendURL, TaskAdminBackendURL, GiteaGitURL, XiaohongshuWorkerURL, XiaohongshuWorkerToken, QichachaWorkerURL, QichachaWorkerToken, GCXWorkerURL, GCXWorkerToken, WeComWorkerURL, WeComWorkerToken, ResourceProfile, OTelTracesEndpoint string
	DirectSystemLLM            bool
	RuntimeModelProxy          bool
	PreprovisionedBridgeSecret bool
	NiuFluxChatEnabled         bool
	StorageLifecycleEnabled                                                                                                                                                                              bool
	LiteLLMModels                                                                                                                                                                                        []string
	Idle, StartTimeout, RequestTimeout                                                                                                                                                                   time.Duration
	StorageRestoreTimeout                                                                                                                                                                                time.Duration
	BrowserIdle, BrowserMaxLifetime                                                                                                                                                                      time.Duration
	Coordinator                                                                                                                                                                                          RuntimeCoordinator
	Plugins                                                                                                                                                                                              *plugins.Registry
}

func (k *Kubernetes) storageCoordinator() (RuntimeStorageCoordinator, bool) {
	if !k.cfg.StorageLifecycleEnabled {
		return nil, false
	}
	storage, ok := k.coordinator.(RuntimeStorageCoordinator)
	return storage, ok
}

type RuntimeCoordinator interface {
	BeginRuntimeActivity(context.Context, string, time.Duration) (string, error)
	RenewRuntimeActivity(context.Context, string, string, time.Duration) error
	EndRuntimeActivity(context.Context, string, string) error
	RuntimeHasActivity(context.Context, string) (bool, error)
	RuntimeIsIdle(context.Context, string, time.Duration) (bool, error)
	AcquireControlLease(context.Context, string, time.Duration) (string, error)
	RenewControlLease(context.Context, string, string, time.Duration) error
	ReleaseControlLease(context.Context, string, string) error
}

type RuntimeStorageCoordinator interface {
	RuntimeStorage(context.Context, string) (workspace.RuntimeStorageLifecycle, error)
	MarkRuntimeMounted(context.Context, string, time.Time) error
}

type Kubernetes struct {
	readRecoverySnapshot  func(context.Context, string) (recoverySnapshotInfo, error)
	personalModelResolver func(context.Context, string) (string, string, error)
	client                kubernetes.Interface
	cfg                   KubernetesConfig
	systemLLM             *SystemLLMConfig
	mu                    sync.Mutex
	locks                 map[string]*contextlock.Mutex
	active                map[string]int
	last                  map[string]time.Time
	warm                  map[string]RuntimeStatus
	warming               map[string]bool
	runtimeProbe          func(context.Context, string) (RuntimeEngineState, error)
	dingTalkSnapshot      func(context.Context, string, string) (bridgeDingTalkAuthSettings, error)
	probeInterval         time.Duration
	probeTimeout          time.Duration
	controlRenewInterval  time.Duration
	xhs                   *xhsworker.Client
	qichacha              *toolworker.Client
	gcx                   *toolworker.Client
	wecom                 *toolworker.Client
	coordinator           RuntimeCoordinator
	informerMu            sync.RWMutex
	stsLister             appslisters.StatefulSetLister
	stsSynced             cache.InformerSynced
	podLister             corelisters.PodLister
	podSynced             cache.InformerSynced
	secretFetch           singleflight.Group
	syncedPluginHashes    map[string]string
}

func NewKubernetes(cfg KubernetesConfig) (*Kubernetes, error) {
	restConfig, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("load in-cluster config: %w", err)
	}
	// A workbench page loads many protected assets concurrently. Each request
	// reads current Pod/StatefulSet status; client-go's 5 QPS / 10 burst defaults
	// otherwise exhaust the request gate deadline before reaching the API server.
	// Keep a bounded per-backend budget rather than disabling rate limiting.
	restConfig.QPS = 50
	restConfig.Burst = 100
	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, err
	}
	k := newKubernetesWithClient(client, cfg)
	snapshots, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return nil, err
	}
	k.readRecoverySnapshot = func(ctx context.Context, name string) (recoverySnapshotInfo, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		object, err := snapshots.Resource(schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}).Namespace(cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return recoverySnapshotInfo{}, err
		}
		ready, _, _ := unstructured.NestedBool(object.Object, "status", "readyToUse")
		claim, _, _ := unstructured.NestedString(object.Object, "spec", "source", "persistentVolumeClaimName")
		return recoverySnapshotInfo{UID: string(object.GetUID()), Owner: object.GetLabels()[ownerLabel], ClaimName: claim, Ready: ready}, nil
	}
	go k.reapLoop()
	return k, nil
}

func newKubernetesWithClient(client kubernetes.Interface, cfg KubernetesConfig) *Kubernetes {
	if cfg.PiImage == "" {
		cfg.PiImage = cfg.Image
	}
	if cfg.CodexImage == "" {
		cfg.CodexImage = cfg.Image
	}
	if cfg.ModelSecret == "" {
		cfg.ModelSecret = "tugantry-model-secrets"
	}
	defaultSvc := strings.TrimSpace(cfg.BackendServiceName)
	if defaultSvc == "" {
		defaultSvc = "tugantry-backend"
	}
	if cfg.DreaminaBackendURL == "" {
		cfg.DreaminaBackendURL = "http://" + defaultSvc + ":8080/internal/v1/dreamina/execute"
	}
	if cfg.BrowserBackendURL == "" {
		cfg.BrowserBackendURL = "http://" + defaultSvc + ":8080/internal/v1/browser/execute"
	}
	if cfg.TaskAdminBackendURL == "" {
		cfg.TaskAdminBackendURL = "http://" + defaultSvc + ":8080/internal/v1/task-admin/execute"
	}
	if cfg.GiteaGitURL == "" {
		cfg.GiteaGitURL = "http://" + defaultSvc + ":8080/internal/v1/gitea/git"
	}
	if cfg.BrowserIdle == 0 {
		cfg.BrowserIdle = time.Hour
	}
	if cfg.BrowserMaxLifetime == 0 {
		cfg.BrowserMaxLifetime = 24 * time.Hour
	}
	k := &Kubernetes{
		client: client, cfg: cfg, locks: map[string]*contextlock.Mutex{}, active: map[string]int{},
		last: map[string]time.Time{}, warm: map[string]RuntimeStatus{}, warming: map[string]bool{},
		probeInterval:        runtimeReadyPollInterval,
		probeTimeout:         runtimeReadyProbeTimeout,
		controlRenewInterval: controlLeaseRenewInterval,
		xhs:                  xhsworker.NewClient(cfg.XiaohongshuWorkerURL, cfg.XiaohongshuWorkerToken, cfg.RequestTimeout),
		qichacha:             toolworker.NewClient(cfg.QichachaWorkerURL, cfg.QichachaWorkerToken, cfg.RequestTimeout),
		gcx:                  toolworker.NewClient(cfg.GCXWorkerURL, cfg.GCXWorkerToken, cfg.RequestTimeout),
		wecom:                toolworker.NewClient(cfg.WeComWorkerURL, cfg.WeComWorkerToken, cfg.RequestTimeout),
		coordinator:          cfg.Coordinator,
	}
	k.runtimeProbe = func(ctx context.Context, name string) (RuntimeEngineState, error) {
		return k.runtimeBridge(name).RuntimeEngineState(ctx)
	}
	k.dingTalkSnapshot = func(ctx context.Context, name, principal string) (bridgeDingTalkAuthSettings, error) {
		return k.runtimeBridge(name).SnapshotDingTalkAuthorization(ctx, principal)
	}
	return k
}

// StartInformers starts namespace-scoped StatefulSet and Pod SharedInformers
// (both granted get/list/watch by tugantry-runtime-coordinator RBAC) so
// RuntimeStatus serves hot read traffic from local watch-synced caches.
// Secrets intentionally remain on live per-name Get() (with in-flight
// singleflight deduplication only, no cross-request TTL cache) so least-privilege
// RBAC (no list/watch on Secrets) and immediate credential revocation both hold.
func (k *Kubernetes) StartInformers(ctx context.Context) {
	factory := informers.NewSharedInformerFactoryWithOptions(
		k.client,
		5*time.Minute,
		informers.WithNamespace(k.cfg.Namespace),
	)
	stsInformer := factory.Apps().V1().StatefulSets()
	podInformer := factory.Core().V1().Pods()
	k.informerMu.Lock()
	k.stsLister = stsInformer.Lister()
	k.stsSynced = stsInformer.Informer().HasSynced
	k.podLister = podInformer.Lister()
	k.podSynced = podInformer.Informer().HasSynced
	k.informerMu.Unlock()
	factory.Start(ctx.Done())
}

func (k *Kubernetes) getRuntimeStatefulSet(ctx context.Context, name string) (*appsv1.StatefulSet, error) {
	k.informerMu.RLock()
	lister, synced := k.stsLister, k.stsSynced
	k.informerMu.RUnlock()
	if lister != nil && synced != nil && synced() {
		sts, err := lister.StatefulSets(k.cfg.Namespace).Get(name)
		if err == nil {
			return sts.DeepCopy(), nil
		}
		if !apierrors.IsNotFound(err) {
			return nil, err
		}
		// Fall through on NotFound only? No: synced informer is authoritative,
		// so return the standard NotFound error without hitting the API server.
		return nil, err
	}
	return k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
}

func (k *Kubernetes) listRuntimePods(ctx context.Context, principal string) ([]corev1.Pod, error) {
	selectorText := runtimePodSelector(principal)
	k.informerMu.RLock()
	lister, synced := k.podLister, k.podSynced
	k.informerMu.RUnlock()
	if lister != nil && synced != nil && synced() {
		selector, err := labels.Parse(selectorText)
		if err == nil {
			items, listErr := lister.Pods(k.cfg.Namespace).List(selector)
			if listErr != nil {
				return nil, listErr
			}
			pods := make([]corev1.Pod, 0, len(items))
			for _, item := range items {
				pods = append(pods, *item.DeepCopy())
			}
			return pods, nil
		}
	}
	podList, err := k.client.CoreV1().Pods(k.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: selectorText})
	if err != nil {
		return nil, err
	}
	return podList.Items, nil
}

func (k *Kubernetes) imageForEngine(engine string) (string, error) {
	switch engine {
	case "pi":
		if k.cfg.PiImage != "" {
			return k.cfg.PiImage, nil
		}
	case "codex":
		if k.cfg.CodexImage != "" {
			return k.cfg.CodexImage, nil
		}
	default:
		return "", fmt.Errorf("invalid runtime engine %q", engine)
	}
	return "", fmt.Errorf("%s runtime image is not configured", engine)
}

func statefulSetEngine(sts *appsv1.StatefulSet) string {
	if engine := sts.Annotations[runtimeEngineAnnotation]; engine == "pi" || engine == "codex" {
		return engine
	}
	return "pi"
}

// The StatefulSet, rather than a newly deployed Backend's release config,
// defines the image for the current employee Runtime lifecycle.
func (k *Kubernetes) appliedRuntimeImage(sts *appsv1.StatefulSet) (string, error) {
	for _, container := range sts.Spec.Template.Spec.Containers {
		if container.Name == "pi-agent" && container.Image != "" {
			return container.Image, nil
		}
	}
	// Legacy incomplete templates have no applied image to pin yet.
	return k.imageForEngine(statefulSetEngine(sts))
}

func (k *Kubernetes) Health(ctx context.Context) error {
	_, err := k.client.AppsV1().StatefulSets(k.cfg.Namespace).List(ctx, metav1.ListOptions{Limit: 1})
	return err
}

func (k *Kubernetes) Warm(ctx context.Context, principal string) error {
	name := runtimeName(principal)
	k.mu.Lock()
	if k.warming[name] {
		k.mu.Unlock()
		return nil
	}
	k.warming[name] = true
	k.mu.Unlock()
	defer func() {
		k.mu.Lock()
		delete(k.warming, name)
		k.mu.Unlock()
	}()
	if status, err := k.RuntimeStatus(ctx, principal); err == nil && status.State == "ready" {
		return nil
	}
	k.setWarmStatus(name, RuntimeStatus{State: "creating", Progress: 5})
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return err
	}
	defer done()
	if _, err := k.startBridge(ctx, principal, name); err != nil {
		if errors.Is(err, workspace.ErrRestoreAttemptChanged) || restoreErrorCode(err) == "restore_attempt_finished" {
			return err
		}
		k.setWarmStatus(name, RuntimeStatus{State: "failed", Progress: 0})
		return err
	}
	k.setWarmStatus(name, RuntimeStatus{State: "ready", Progress: 100})
	return nil
}

func (k *Kubernetes) RuntimeStatus(ctx context.Context, principal string) (RuntimeStatus, error) {
	name := runtimeName(principal)
	stored := k.getWarmStatus(name)
	storageRestoring := false
	var storageLifecycle workspace.RuntimeStorageLifecycle
	if storage, ok := k.storageCoordinator(); ok {
		lifecycle, storageErr := storage.RuntimeStorage(ctx, name)
		if storageErr == nil {
			storageLifecycle = lifecycle
			switch lifecycle.State {
			case workspace.RuntimeStorageCold:
				return RuntimeStatus{State: "archived", Progress: 5}, nil
			case workspace.RuntimeStorageRestoring:
				storageRestoring = true
				if stored.State == "storage_verifying" && stored.AttemptID != "" && stored.AttemptID == lifecycle.RestoreAttemptID {
					return restoreStatus(lifecycle, "storage_verifying", 88), nil
				}
			case workspace.RuntimeStorageFailed:
				return restoreStatus(lifecycle, "failed", 0), nil
			}
		} else if !errors.Is(storageErr, sql.ErrNoRows) {
			return RuntimeStatus{}, storageErr
		}
	}
	sts, err := k.getRuntimeStatefulSet(ctx, name)
	if apierrors.IsNotFound(err) {
		if storageRestoring {
			return RuntimeStatus{State: "storage_restoring", Progress: 20}, nil
		}
		if stored.State == "failed" && !storageRestoring {
			return stored, nil
		}
		return RuntimeStatus{State: "creating", Progress: 5}, nil
	}
	if err != nil {
		return RuntimeStatus{}, err
	}
	if sts.Annotations[runtimeSwitchAnnotation] != "" {
		target := sts.Annotations[runtimeSwitchAnnotation]
		progress := 20
		if sts.Spec.Replicas != nil && *sts.Spec.Replicas > 0 {
			progress, err = k.runtimeSwitchProgress(ctx, principal, sts, target)
			if err != nil {
				return RuntimeStatus{}, err
			}
			if progress >= 92 {
				state, stateErr := k.probeRuntimeEngine(ctx, name)
				if stateErr == nil && state.Engine == target {
					if clearErr := k.clearRuntimeSwitch(ctx, name, target); clearErr == nil {
						delete(sts.Annotations, runtimeSwitchAnnotation)
						delete(sts.Annotations, runtimeSwitchStartedAnnotation)
					}
				}
			}
		}
		if sts.Annotations[runtimeSwitchAnnotation] != "" {
			switchTimeout := k.cfg.StartTimeout
			if switchTimeout <= 0 {
				switchTimeout = 3 * time.Minute
			}
			startedAt, parseErr := time.Parse(time.RFC3339Nano, sts.Annotations[runtimeSwitchStartedAnnotation])
			if parseErr != nil || time.Since(startedAt) > switchTimeout {
				if clearErr := k.clearRuntimeSwitch(ctx, name, target); clearErr == nil {
					return RuntimeStatus{State: "idle", Progress: 0}, nil
				}
			}
			return RuntimeStatus{State: "switching", Progress: progress}, nil
		}
	}
	if sts.Spec.Replicas == nil || *sts.Spec.Replicas == 0 {
		if storageRestoring {
			return restoreStatus(storageLifecycle, "storage_restoring", 20), nil
		}
		if stored.State == "failed" && !storageRestoring {
			return stored, nil
		}
		if stored.State != "" && stored.State != "ready" {
			return stored, nil
		}
		return RuntimeStatus{State: "idle", Progress: 0}, nil
	}
	podItems, err := k.listRuntimePods(ctx, principal)
	if err != nil {
		return RuntimeStatus{}, err
	}
	if len(podItems) == 0 {
		claims, claimErr := k.client.CoreV1().PersistentVolumeClaims(k.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: ownerLabel + "=" + principal})
		if claimErr != nil {
			return RuntimeStatus{}, claimErr
		}
		for _, claim := range claims.Items {
			if claim.Status.Phase == corev1.ClaimBound {
				return RuntimeStatus{State: "scheduling", Progress: 35}, nil
			}
		}
		if storageRestoring {
			return RuntimeStatus{State: "storage_restoring", Progress: 25}, nil
		}
		return RuntimeStatus{State: "storage", Progress: 20}, nil
	}
	pod := newestPod(podItems)
	if pod.Status.Phase == corev1.PodFailed {
		return RuntimeStatus{State: "failed", Progress: 0}, nil
	}
	engine := statefulSetEngine(sts)
	expectedImage, _ := k.appliedRuntimeImage(sts)
	if runtimeAgentReady(&pod) && podUsesRuntimeImage(pod, expectedImage) {
		if !runtimeRevisionConverged(sts, &pod) {
			return RuntimeStatus{State: "connecting", Progress: 90}, nil
		}
		// The Agent Supervisor is the employee Runtime health boundary. Auxiliary
		// containers such as File Browser may restart independently without making
		// task history and Agent operations unavailable.
		state, probeErr := k.probeRuntimeEngine(ctx, name)
		if probeErr != nil || state.Engine != engine {
			return RuntimeStatus{State: "connecting", Progress: 92}, nil
		}
		if storageRestoring || state.RestoreRequired && !state.RestoreActivated {
			return restoreStatus(storageLifecycle, "storage_verifying", 88), nil
		}
		status := restoreStatus(storageLifecycle, "ready", 100)
		k.setWarmStatus(name, status)
		return status, nil
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
			return RuntimeStatus{State: "scheduling", Progress: 35}, nil
		}
	}
	for _, status := range pod.Status.InitContainerStatuses {
		if status.State.Waiting != nil && isFatalContainerWait(status.State.Waiting.Reason) {
			return RuntimeStatus{State: "failed", Progress: 0}, nil
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == "pi-agent" && status.State.Waiting != nil && isFatalContainerWait(status.State.Waiting.Reason) {
			return RuntimeStatus{State: "failed", Progress: 0}, nil
		}
	}
	initTotal := len(pod.Spec.InitContainers)
	initCompleted := 0
	for _, status := range pod.Status.InitContainerStatuses {
		if status.State.Terminated != nil && status.State.Terminated.ExitCode == 0 {
			initCompleted++
		}
	}
	if initTotal > 0 && initCompleted < initTotal {
		if len(pod.Status.InitContainerStatuses) == 0 {
			return RuntimeStatus{State: "pulling", Progress: 52}, nil
		}
		// An init container that has not started is normally waiting for kubelet
		// to pull or unpack its image. Keep that time in the image-preparation
		// stage instead of presenting it as credential or File Browser work.
		// Once an init container is actually running, the initialization stage is
		// truthful and the completed-container count can advance its progress.
		for _, status := range pod.Status.InitContainerStatuses {
			if status.State.Terminated == nil && status.State.Waiting != nil {
				return RuntimeStatus{State: "pulling", Progress: 52 + (18 * initCompleted / initTotal)}, nil
			}
		}
		return RuntimeStatus{State: "initializing", Progress: 58 + (18 * initCompleted / initTotal)}, nil
	}
	for _, status := range pod.Status.ContainerStatuses {
		if status.State.Running != nil {
			return RuntimeStatus{State: "connecting", Progress: 90}, nil
		}
	}
	if stored.State == "failed" && !storageRestoring {
		return stored, nil
	}
	if len(pod.Status.ContainerStatuses) == 0 {
		return RuntimeStatus{State: "pulling", Progress: 52}, nil
	}
	return RuntimeStatus{State: "starting", Progress: 82}, nil
}

func (k *Kubernetes) runtimeSwitchProgress(ctx context.Context, principal string, sts *appsv1.StatefulSet, target string) (int, error) {
	if sts.Spec.Replicas == nil || *sts.Spec.Replicas == 0 {
		return 20, nil
	}
	pods, err := k.client.CoreV1().Pods(k.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: runtimePodSelector(principal)})
	if err != nil {
		return 0, err
	}
	if len(pods.Items) == 0 {
		return 40, nil
	}
	pod := newestPod(pods.Items)
	expectedImage, err := k.imageForEngine(target)
	if err != nil {
		return 0, err
	}
	if pod.DeletionTimestamp != nil || !podUsesRuntimeImage(pod, expectedImage) {
		return 30, nil
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
			return 45, nil
		}
	}
	if runtimeAgentReady(&pod) {
		return 92, nil
	}
	initTotal := len(pod.Spec.InitContainers)
	if initTotal > 0 {
		initCompleted := 0
		for _, status := range pod.Status.InitContainerStatuses {
			if status.State.Terminated != nil && status.State.Terminated.ExitCode == 0 {
				initCompleted++
			}
		}
		if initCompleted < initTotal {
			return 58 + (18 * initCompleted / initTotal), nil
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if status.State.Running != nil {
			return 84, nil
		}
	}
	return 52, nil
}

func runtimeRevisionConverged(sts *appsv1.StatefulSet, pod *corev1.Pod) bool {
	if sts.Status.UpdateRevision == "" {
		return false
	}
	if sts.Status.ObservedGeneration < sts.Generation || sts.Status.CurrentRevision != sts.Status.UpdateRevision {
		return false
	}
	desired := int32(0)
	if sts.Spec.Replicas != nil {
		desired = *sts.Spec.Replicas
	}
	if sts.Status.UpdatedReplicas < desired {
		return false
	}
	return pod.Labels[appsv1.ControllerRevisionHashLabelKey] == sts.Status.UpdateRevision
}

func runtimeAgentReady(pod *corev1.Pod) bool {
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == "pi-agent" {
			return status.Ready && status.State.Running != nil
		}
	}
	// Keep status evaluation compatible with minimal Kubernetes API objects
	// returned by tests and older clients that omit per-container status.
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func (k *Kubernetes) BeginRuntimeRequest(ctx context.Context, principal string) (RuntimeStatus, func(), error) {
	name := runtimeName(principal)
	unlock, err := k.acquireControlLock(ctx, name)
	if err != nil {
		return RuntimeStatus{}, func() {}, err
	}
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		unlock()
		return RuntimeStatus{}, func() {}, err
	}
	unlock()
	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil {
		done()
		return RuntimeStatus{}, func() {}, err
	}
	return status, done, nil
}

func (k *Kubernetes) setWarmStatus(name string, status RuntimeStatus) {
	k.mu.Lock()
	k.warm[name] = status
	k.mu.Unlock()
}

func (k *Kubernetes) getWarmStatus(name string) RuntimeStatus {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.warm[name]
}

func (k *Kubernetes) resolveSkillCatalogModel(ctx context.Context, principal, modelID string) string {
	if modelID != "" {
		return modelID
	}
	_, allowed := k.effectiveSystemGateway()
	if settings, err := k.Model(ctx, principal); err == nil && settings.Configured &&
		(workspace.IsOpenAIModel(settings.ModelID) || contains(allowed, settings.ModelID)) {
		return settings.ModelID
	}
	if defaultModelID := k.enabledDefaultModel(); defaultModelID != "" {
		return defaultModelID
	}
	return ""
}

func (k *Kubernetes) Skills(ctx context.Context, principal, modelID string) ([]Skill, error) {
	name := runtimeName(principal)
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return nil, err
	}
	defer done()
	bridge, err := k.startBridge(ctx, principal, name)
	if err != nil {
		return nil, err
	}
	return bridge.Skills(ctx, principal, k.resolveSkillCatalogModel(ctx, principal, modelID))
}

func newestPod(pods []corev1.Pod) corev1.Pod {
	newest := pods[0]
	for _, pod := range pods[1:] {
		if pod.CreationTimestamp.After(newest.CreationTimestamp.Time) {
			newest = pod
		}
	}
	return newest
}

func isFatalContainerWait(reason string) bool {
	switch reason {
	case "ErrImagePull", "ImagePullBackOff", "CreateContainerConfigError", "InvalidImageName", "CrashLoopBackOff":
		return true
	default:
		return false
	}
}

func podUsesRuntimeImage(pod corev1.Pod, image string) bool {
	if image == "" {
		return true
	}
	for _, container := range pod.Spec.Containers {
		if container.Name == "pi-agent" {
			return container.Image == image
		}
	}
	return false
}

func (k *Kubernetes) Prompt(ctx context.Context, principal, prompt string, emit func(Event) error) error {
	return k.promptTask(ctx, principal, TaskRef{}, prompt, false, emit)
}

func (k *Kubernetes) PromptTask(ctx context.Context, principal string, task TaskRef, prompt string, emit func(Event) error) error {
	return k.promptTask(ctx, principal, task, prompt, false, emit)
}

func (k *Kubernetes) CreateTaskAttachment(ctx context.Context, principal string, task TaskRef, metadata Attachment, data []byte) (Attachment, error) {
	bridge, done, err := k.taskAttachmentBridge(ctx, principal, task)
	if err != nil {
		return Attachment{}, err
	}
	defer done()
	return bridge.CreateTaskAttachment(ctx, principal, task, metadata, data)
}

func (k *Kubernetes) TaskAttachment(ctx context.Context, principal string, task TaskRef, attachmentID string, includeData bool) (AttachmentContent, error) {
	bridge, done, err := k.taskAttachmentBridge(ctx, principal, task)
	if err != nil {
		return AttachmentContent{}, err
	}
	defer done()
	return bridge.TaskAttachment(ctx, principal, task, attachmentID, includeData)
}

func (k *Kubernetes) DeleteTaskAttachment(ctx context.Context, principal string, task TaskRef, attachmentID string) error {
	bridge, done, err := k.taskAttachmentBridge(ctx, principal, task)
	if err != nil {
		return err
	}
	defer done()
	return bridge.DeleteTaskAttachment(ctx, principal, task, attachmentID)
}

func (k *Kubernetes) taskAttachmentBridge(ctx context.Context, principal string, task TaskRef) (*Bridge, func(), error) {
	name := runtimeName(principal)
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return nil, func() {}, err
	}
	engine := task.Engine
	if engine == "" {
		engine = "pi"
	}
	bridge, err := k.startBridgeForEngine(ctx, principal, name, engine)
	if err != nil {
		done()
		return nil, func() {}, err
	}
	return bridge, done, nil
}

func (k *Kubernetes) DingTalkStaffEmail(ctx context.Context, principal, staffID string) (string, error) {
	bridge, done, err := k.dingTalkBridge(ctx, principal)
	if err != nil {
		return "", err
	}
	defer done()
	email, callErr := bridge.DingTalkStaffEmail(ctx, principal, staffID)
	syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dingTalkSyncTimeout)
	defer cancel()
	_, _ = k.syncDingTalkBundleLocked(syncCtx, principal, "staff_email", bridge.SnapshotDingTalkAuthorization)
	return email, callErr
}

func (k *Kubernetes) ReplaceLatestTask(ctx context.Context, principal string, task TaskRef, prompt string, emit func(Event) error) error {
	return k.promptTask(ctx, principal, task, prompt, true, emit)
}

func (k *Kubernetes) AbortTask(ctx context.Context, principal string, task TaskRef) error {
	name := runtimeName(principal)
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return err
	}
	defer done()
	engine := task.Engine
	if engine == "" {
		engine = "pi"
	}
	bridge, err := k.startBridgeForEngine(ctx, principal, name, engine)
	if err != nil {
		return err
	}
	return bridge.AbortTask(ctx, principal, task)
}

func (k *Kubernetes) SteerTask(ctx context.Context, principal string, task TaskRef, guidanceID, message string) error {
	name := runtimeName(principal)
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return err
	}
	defer done()
	engine := task.Engine
	if engine == "" {
		engine = "pi"
	}
	bridge, err := k.startBridgeForEngine(ctx, principal, name, engine)
	if err != nil {
		return err
	}
	// The active PromptTask owns the task control lock until its event stream
	// completes. Steering must reach that same Turn instead of waiting on it.
	return bridge.SteerTask(ctx, principal, task, guidanceID, message)
}

func (k *Kubernetes) ResumeTask(ctx context.Context, principal string, task TaskRef, emit func(Event) error) error {
	name := runtimeName(principal)
	// Observing a journal must not contend with the Turn's execution lock.
	// Activity leases still prevent scale-to-zero while this observer is live.
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return err
	}
	defer done()
	engine := task.Engine
	if engine == "" {
		engine = "pi"
	}
	bridge, err := k.bridgeForEngineRequest(ctx, principal, name, engine)
	if err != nil {
		return err
	}
	// Credential synchronization belongs to the executor, not every reader
	// disconnecting from its stream.
	return bridge.ResumeTask(ctx, principal, task, emit)
}

func (k *Kubernetes) promptTask(ctx context.Context, principal string, task TaskRef, prompt string, replaceLatest bool, emit func(Event) error) error {
	name := runtimeName(principal)
	unlock, err := k.acquireControlLock(ctx, name+"/"+task.Key)
	if err != nil {
		return err
	}
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		unlock()
		return err
	}
	engine := task.Engine
	if engine == "" {
		engine = "pi"
	}
	bridge, err := k.startBridgeForEngine(ctx, principal, name, engine)
	if err != nil {
		done()
		unlock()
		return err
	}
	var runErr error
	if task.Key != "" {
		if replaceLatest {
			runErr = bridge.ReplaceLatestTask(ctx, principal, task, prompt, emit)
		} else {
			runErr = bridge.PromptTask(ctx, principal, task, prompt, emit)
		}
	} else {
		runErr = bridge.Prompt(ctx, principal, prompt, emit)
	}
	// Release the per-task lock immediately once the Turn completes so rapid
	// follow-up messages never wait behind post-Turn credential snapshot syncs.
	unlock()
	k.startPostTurnAuthSync(context.WithoutCancel(ctx), principal, task.ModelID, bridge, done)
	return runErr
}

func (k *Kubernetes) startPostTurnAuthSync(ctx context.Context, principal, modelID string, bridge *Bridge, releaseActivity func()) {
	go func() {
		defer releaseActivity()
		syncCtx, cancel := context.WithTimeout(ctx, dingTalkSyncTimeout)
		defer cancel()
		_, _ = k.syncDingTalkBundle(syncCtx, principal, "turn_complete", bridge.SnapshotDingTalkAuthorization)
		if workspace.IsOpenAIModel(modelID) {
			k.syncOpenAIAuth(ctx, principal, bridge)
		}
	}()
}

func (k *Kubernetes) syncOpenAIAuth(ctx context.Context, principal string, bridge *Bridge) {
	syncCtx, cancel := context.WithTimeout(ctx, dingTalkSyncTimeout)
	defer cancel()
	unlock, err := k.acquireControlLock(syncCtx, runtimeName(principal)+"/openai-auth")
	if err != nil {
		return
	}
	defer unlock()
	status, err := bridge.SnapshotOpenAIAuthorization(syncCtx, principal)
	if err != nil || status.State != "authorized" || status.Bundle == "" {
		return
	}
	if _, err = k.persistOpenAIAuthBundle(syncCtx, principal, status.Bundle); err != nil {
		slog.WarnContext(syncCtx, "OpenAI authorization snapshot sync failed", "resource_key", principal)
	}
}

func (k *Kubernetes) runWithPostTurnDingTalkSync(ctx context.Context, principal string, run func() error, snapshot dingTalkSnapshotter) error {
	turnErr := run()
	syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dingTalkSyncTimeout)
	defer cancel()
	_, _ = k.syncDingTalkBundle(syncCtx, principal, "turn_complete", snapshot)
	return turnErr
}

func (k *Kubernetes) PrepareProjectFiles(ctx context.Context, principal, projectID, projectKey string) error {
	name := runtimeName(principal)
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return err
	}
	defer done()
	bridge, err := k.startBridge(ctx, principal, name)
	if err != nil {
		return err
	}
	return bridge.prepareProjectFiles(ctx, principal, projectID, projectKey)
}

func (k *Kubernetes) SCMProjectStatus(ctx context.Context, principal, projectKey string) (SCMProjectSettings, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return SCMProjectSettings{}, err
	}
	defer done()
	return bridge.SCMProjectStatus(ctx, principal, projectKey)
}
func (k *Kubernetes) ImportSCMProject(ctx context.Context, principal, projectKey, repositoryURL, username, displayName, email string) (SCMProjectSettings, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return SCMProjectSettings{}, err
	}
	defer done()
	return bridge.ImportSCMProject(ctx, principal, projectKey, repositoryURL, username, displayName, email)
}
func (k *Kubernetes) PullSCMProject(ctx context.Context, principal, projectKey, username, displayName, email string) (SCMProjectSettings, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return SCMProjectSettings{}, err
	}
	defer done()
	return bridge.PullSCMProject(ctx, principal, projectKey, username, displayName, email)
}
func (k *Kubernetes) PrepareSCMPullRequest(ctx context.Context, principal, projectKey, username, displayName, email string) (SCMProjectSettings, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return SCMProjectSettings{}, err
	}
	defer done()
	return bridge.PrepareSCMPullRequest(ctx, principal, projectKey, username, displayName, email)
}
func (k *Kubernetes) SubmitSCMProject(ctx context.Context, principal, projectKey string, confirmation SCMPullRequestConfirmation, username, displayName, email string) (SCMProjectSettings, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return SCMProjectSettings{}, err
	}
	defer done()
	return bridge.SubmitSCMProject(ctx, principal, projectKey, confirmation, username, displayName, email)
}

func (k *Kubernetes) ProjectFilesEndpoint(principal string) *url.URL {
	endpoint, _ := url.Parse("http://" + runtimeName(principal) + "." + k.cfg.Namespace + ".svc:8081")
	return endpoint
}

func (k *Kubernetes) TaskHistory(ctx context.Context, principal string, task TaskRef) (HistoryPage, error) {
	name := runtimeName(principal)
	// History is a read, including while a Turn holds the execution lock.
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return HistoryPage{}, err
	}
	defer done()
	engine := task.Engine
	if engine == "" {
		engine = "pi"
	}
	bridge, err := k.bridgeForEngineRequest(ctx, principal, name, engine)
	if err != nil {
		return HistoryPage{}, err
	}
	return bridge.TaskHistory(ctx, principal, task)
}

func (k *Kubernetes) AppendTaskMemberMessage(ctx context.Context, principal string, task TaskRef, actorUsername, message string) (HistoryTurn, error) {
	name := runtimeName(principal)
	unlock, err := k.acquireControlLock(ctx, name+"/"+task.Key+"/member-chat")
	if err != nil {
		return HistoryTurn{}, err
	}
	defer unlock()
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return HistoryTurn{}, err
	}
	defer done()
	bridge, err := k.bridgeForRequest(ctx, principal, name)
	if err != nil {
		return HistoryTurn{}, err
	}
	return bridge.AppendTaskMemberMessage(ctx, principal, task, actorUsername, message)
}

func (k *Kubernetes) navigationBridge(ctx context.Context, principal string) (context.Context, *Bridge, func(), error) {
	name := runtimeName(principal)
	ctx, _, unlock, err := k.acquireControlLockWithLease(ctx, name+"/navigation")
	if err != nil {
		return nil, nil, nil, err
	}
	activityDone, err := k.beginActivity(ctx, name)
	if err != nil {
		unlock()
		return nil, nil, nil, err
	}
	done := func() { activityDone(); unlock() }
	bridge, err := k.bridgeForRequest(ctx, principal, name)
	if err != nil {
		done()
		return nil, nil, nil, err
	}
	return ctx, bridge, done, nil
}

func (k *Kubernetes) MigrateNavigation(ctx context.Context, principal string, snapshot workspace.NavigationSnapshot) error {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return err
	}
	defer done()
	return bridge.MigrateNavigation(ctx, principal, snapshot)
}

func (k *Kubernetes) WorkspaceStorageSummary(ctx context.Context, principal string) (WorkspaceStorageSummary, error) {
	// Read-only storage summary must never wake a scaled-to-zero Runtime Pod.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil {
		return WorkspaceStorageSummary{}, err
	}
	if status.State != "ready" {
		return WorkspaceStorageSummary{Available: false, State: status.State}, nil
	}
	return k.runtimeBridge(runtimeName(principal)).WorkspaceStorageSummary(ctx, principal)
}

func (k *Kubernetes) WorkspaceUsage(ctx context.Context, principal string) (WorkspaceUsage, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return WorkspaceUsage{}, err
	}
	defer done()
	return bridge.WorkspaceUsage(ctx, principal)
}

func (k *Kubernetes) ClearDevelopmentCache(ctx context.Context, principal string) (WorkspaceUsage, error) {
	name := runtimeName(principal)
	unlock, err := k.acquireControlLock(ctx, name)
	if err != nil {
		return WorkspaceUsage{}, err
	}
	defer unlock()
	active, err := k.hasActivity(ctx, name)
	if err != nil {
		return WorkspaceUsage{}, err
	}
	if active {
		return WorkspaceUsage{}, ErrRuntimeBusy
	}
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return WorkspaceUsage{}, err
	}
	defer done()
	bridge, err := k.bridgeForRequest(ctx, principal, name)
	if err != nil {
		return WorkspaceUsage{}, err
	}
	return bridge.ClearDevelopmentCache(ctx, principal)
}

func (k *Kubernetes) List(ctx context.Context, principal string) ([]workspace.Project, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return nil, err
	}
	defer done()
	return bridge.List(ctx, principal)
}

func (k *Kubernetes) CreateProject(ctx context.Context, principal, name string) (workspace.Project, error) {
	return k.CreateProjectWithEngine(ctx, principal, name, "pi")
}

func (k *Kubernetes) CreateProjectWithEngine(ctx context.Context, principal, name, engine string) (workspace.Project, error) {
	return k.CreateProjectWithRuntime(ctx, principal, name, engine, workspace.DefaultModelID)
}

func (k *Kubernetes) CreateProjectWithRuntime(ctx context.Context, principal, name, engine, modelID string) (workspace.Project, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.Project{}, err
	}
	defer done()
	return bridge.CreateProjectWithRuntime(ctx, principal, name, engine, modelID)
}

func (k *Kubernetes) ResolveProject(ctx context.Context, principal, projectID string) (workspace.Project, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.Project{}, err
	}
	defer done()
	return bridge.ResolveProject(ctx, principal, projectID)
}

func (k *Kubernetes) RenameProject(ctx context.Context, principal, projectID, name string) (workspace.Project, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.Project{}, err
	}
	defer done()
	return bridge.RenameProject(ctx, principal, projectID, name)
}

func (k *Kubernetes) CreateTask(ctx context.Context, principal, projectID, name string) (workspace.Task, error) {
	return k.CreateTaskWithEngine(ctx, principal, projectID, name, "pi")
}

func (k *Kubernetes) CreateTaskWithEngine(ctx context.Context, principal, projectID, name, engine string) (workspace.Task, error) {
	return k.CreateTaskWithRuntime(ctx, principal, projectID, name, engine, workspace.DefaultModelID)
}

func (k *Kubernetes) CreateTaskWithRuntime(ctx context.Context, principal, projectID, name, engine, modelID string) (workspace.Task, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.Task{}, err
	}
	defer done()
	return bridge.CreateTaskWithRuntime(ctx, principal, projectID, name, engine, modelID)
}

func (k *Kubernetes) SetTaskModel(ctx context.Context, principal, taskID, modelID string) (workspace.Task, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.Task{}, err
	}
	defer done()
	return bridge.SetTaskModel(ctx, principal, taskID, modelID)
}

func (k *Kubernetes) ResolveTask(ctx context.Context, principal, taskID string) (workspace.Task, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.Task{}, err
	}
	defer done()
	return bridge.ResolveTask(ctx, principal, taskID)
}

func (k *Kubernetes) RenameTask(ctx context.Context, principal, taskID, name string) (workspace.Task, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.Task{}, err
	}
	defer done()
	return bridge.RenameTask(ctx, principal, taskID, name)
}

func (k *Kubernetes) ListArchived(ctx context.Context, principal string) ([]workspace.ArchivedTask, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return nil, err
	}
	defer done()
	return bridge.ListArchived(ctx, principal)
}

func (k *Kubernetes) ListArchivedProjects(ctx context.Context, principal string) ([]workspace.ArchivedProject, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return nil, err
	}
	defer done()
	return bridge.ListArchivedProjects(ctx, principal)
}

func (k *Kubernetes) ResolveArchivedProject(ctx context.Context, principal, projectID string) (workspace.ArchivedProject, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.ArchivedProject{}, err
	}
	defer done()
	return bridge.ResolveArchivedProject(ctx, principal, projectID)
}

func (k *Kubernetes) ArchiveNavigationProject(ctx context.Context, principal, projectID string) (workspace.ArchivedProject, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.ArchivedProject{}, err
	}
	defer done()
	return bridge.ArchiveNavigationProject(ctx, principal, projectID)
}

func (k *Kubernetes) RestoreNavigationProject(ctx context.Context, principal, projectID string) (workspace.Project, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.Project{}, err
	}
	defer done()
	return bridge.RestoreNavigationProject(ctx, principal, projectID)
}

func (k *Kubernetes) DeleteArchivedProject(ctx context.Context, principal, projectID string) error {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return err
	}
	defer done()
	return bridge.DeleteArchivedProject(ctx, principal, projectID)
}

func (k *Kubernetes) ResolveArchivedTask(ctx context.Context, principal, taskID string) (workspace.ArchivedTask, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.ArchivedTask{}, err
	}
	defer done()
	return bridge.ResolveArchivedTask(ctx, principal, taskID)
}

func (k *Kubernetes) ArchiveNavigationTask(ctx context.Context, principal, taskID string) (workspace.ArchivedTask, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.ArchivedTask{}, err
	}
	defer done()
	return bridge.ArchiveNavigationTask(ctx, principal, taskID)
}

func (k *Kubernetes) RestoreNavigationTask(ctx context.Context, principal, taskID string) (workspace.Task, error) {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return workspace.Task{}, err
	}
	defer done()
	return bridge.RestoreNavigationTask(ctx, principal, taskID)
}

func (k *Kubernetes) DeleteArchivedTask(ctx context.Context, principal, taskID string) error {
	ctx, bridge, done, err := k.navigationBridge(ctx, principal)
	if err != nil {
		return err
	}
	defer done()
	return bridge.DeleteArchivedTask(ctx, principal, taskID)
}

func (k *Kubernetes) ArchiveTask(ctx context.Context, principal string, task TaskRef) error {
	return k.taskArchiveAction(ctx, principal, task, true)
}

func (k *Kubernetes) RestoreTask(ctx context.Context, principal string, task TaskRef) error {
	return k.taskArchiveAction(ctx, principal, task, false)
}

func (k *Kubernetes) taskArchiveAction(ctx context.Context, principal string, task TaskRef, archive bool) error {
	name := runtimeName(principal)
	unlock, err := k.acquireControlLock(ctx, name+"/"+task.Key)
	if err != nil {
		return err
	}
	defer unlock()
	done, err := k.beginActivity(ctx, name)
	if err != nil {
		return err
	}
	defer done()
	bridge, err := k.startBridge(ctx, principal, name)
	if err != nil {
		return err
	}
	if archive {
		return bridge.ArchiveTask(ctx, principal, task)
	}
	return bridge.RestoreTask(ctx, principal, task)
}

func (k *Kubernetes) DingTalkAuthorization(ctx context.Context, principal string) (DingTalkAuthSettings, error) {
	bridge, done, err := k.dingTalkBridge(ctx, principal)
	if err != nil {
		return DingTalkAuthSettings{}, err
	}
	defer done()
	status, err := bridge.dingTalkAuthorization(ctx, principal, http.MethodGet, "/v1/dingtalk/auth")
	if err != nil {
		return DingTalkAuthSettings{}, err
	}
	if status.Bundle != "" {
		if _, err = k.persistDingTalkBundle(ctx, principal, status.Bundle); err != nil {
			return DingTalkAuthSettings{}, err
		}
		if _, err = bridge.dingTalkAuthorization(ctx, principal, http.MethodPost, "/v1/dingtalk/auth/ack"); err != nil {
			return DingTalkAuthSettings{}, err
		}
		status.State, status.Bundle = "authorized", ""
	}
	return status.DingTalkAuthSettings, nil
}

func (k *Kubernetes) OpenAIAuthorization(ctx context.Context, principal string) (OpenAIAuthSettings, error) {
	bridge, done, err := k.openAIBridge(ctx, principal)
	if err != nil {
		return OpenAIAuthSettings{}, err
	}
	defer done()
	status, err := bridge.openAIAuthorization(ctx, principal, http.MethodGet, "/v1/openai/auth")
	if err != nil {
		return OpenAIAuthSettings{}, err
	}
	if status.State == "authorized" {
		snapshot, snapshotErr := bridge.SnapshotOpenAIAuthorization(ctx, principal)
		if snapshotErr != nil {
			return OpenAIAuthSettings{}, snapshotErr
		}
		if _, snapshotErr = k.persistOpenAIAuthBundle(ctx, principal, snapshot.Bundle); snapshotErr != nil {
			return OpenAIAuthSettings{}, snapshotErr
		}
	}
	return status.OpenAIAuthSettings, nil
}

func (k *Kubernetes) StartOpenAIAuthorization(ctx context.Context, principal string) (OpenAIAuthSettings, error) {
	bridge, done, err := k.openAIBridge(ctx, principal)
	if err != nil {
		return OpenAIAuthSettings{}, err
	}
	defer done()
	status, err := bridge.StartOpenAIAuthorization(ctx, principal)
	return status, err
}

func (k *Kubernetes) RemoveOpenAIAuthorization(ctx context.Context, principal string) error {
	bridge, done, err := k.openAIBridge(ctx, principal)
	if err != nil {
		return err
	}
	defer done()
	if err = bridge.RemoveOpenAIAuthorization(ctx, principal); err != nil {
		return err
	}
	secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		secret, loadErr := secrets.Get(ctx, modelSecretName(principal), metav1.GetOptions{})
		if loadErr != nil {
			return loadErr
		}
		if _, ok := secret.Data["codex-openai-auth-bundle"]; !ok {
			return nil
		}
		secret = secret.DeepCopy()
		delete(secret.Data, "codex-openai-auth-bundle")
		_, updateErr := secrets.Update(ctx, secret, metav1.UpdateOptions{})
		return updateErr
	})
}

func (k *Kubernetes) openAIBridge(ctx context.Context, principal string) (*Bridge, func(), error) {
	name := runtimeName(principal)
	activityDone, err := k.beginActivity(ctx, name)
	if err != nil {
		return nil, func() {}, err
	}
	bridge, err := k.startBridge(ctx, principal, name)
	if err != nil {
		activityDone()
		return nil, func() {}, err
	}
	unlock, err := k.acquireControlLock(ctx, name+"/openai-auth")
	if err != nil {
		activityDone()
		return nil, func() {}, err
	}
	return bridge, func() { unlock(); activityDone() }, nil
}

func (k *Kubernetes) persistOpenAIAuthBundle(ctx context.Context, principal, bundle string) (bool, error) {
	if principal == "" || len(bundle) == 0 || len(bundle) > 512*1024 {
		return false, errors.New("invalid OpenAI auth bundle")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(bundle)
	if err != nil || base64.StdEncoding.EncodeToString(decoded) != bundle || !json.Valid(decoded) {
		return false, errors.New("invalid OpenAI auth bundle")
	}
	secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
	changed := false
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		secret, loadErr := secrets.Get(ctx, modelSecretName(principal), metav1.GetOptions{})
		if loadErr != nil {
			return loadErr
		}
		if string(secret.Data["codex-openai-auth-bundle"]) == bundle {
			return nil
		}
		secret = secret.DeepCopy()
		if secret.Data == nil {
			secret.Data = map[string][]byte{}
		}
		secret.Data["codex-openai-auth-bundle"] = []byte(bundle)
		_, updateErr := secrets.Update(ctx, secret, metav1.UpdateOptions{})
		changed = updateErr == nil
		return updateErr
	})
	return changed, err
}

func (k *Kubernetes) StartDingTalkAuthorization(ctx context.Context, principal string) (DingTalkAuthSettings, error) {
	bridge, done, err := k.dingTalkBridge(ctx, principal)
	if err != nil {
		return DingTalkAuthSettings{}, err
	}
	defer done()
	status, err := bridge.dingTalkAuthorization(ctx, principal, http.MethodPost, "/v1/dingtalk/auth")
	return status.DingTalkAuthSettings, err
}

func (k *Kubernetes) dingTalkBridge(ctx context.Context, principal string) (*Bridge, func(), error) {
	name := runtimeName(principal)
	activityDone, err := k.beginActivity(ctx, name)
	if err != nil {
		return nil, func() {}, err
	}
	bridge, err := k.startBridge(ctx, principal, name)
	if err != nil {
		activityDone()
		return nil, func() {}, err
	}
	// Runtime startup takes the engine lock. Acquire the DingTalk lock only
	// afterwards so a concurrent engine switch cannot deadlock while its
	// stop flow snapshots DingTalk under the opposite lock order.
	unlock, err := k.acquireControlLock(ctx, name+"/dingtalk-auth")
	if err != nil {
		activityDone()
		return nil, func() {}, err
	}
	done := func() { unlock(); activityDone() }
	return bridge, done, nil
}

type dingTalkSnapshotter func(context.Context, string) (bridgeDingTalkAuthSettings, error)

func (k *Kubernetes) syncDingTalkBundle(ctx context.Context, principal, trigger string, snapshot dingTalkSnapshotter) (string, error) {
	started := time.Now()
	name := runtimeName(principal)
	unlock, err := k.acquireControlLock(ctx, name+"/dingtalk-auth")
	if err != nil {
		k.logDingTalkSync(trigger, dingTalkSyncFailed, started)
		return dingTalkSyncFailed, err
	}
	defer unlock()
	return k.syncDingTalkBundleLocked(ctx, principal, trigger, snapshot)
}

func (k *Kubernetes) syncDingTalkBundleLocked(ctx context.Context, principal, trigger string, snapshot dingTalkSnapshotter) (result string, err error) {
	started := time.Now()
	result = dingTalkSyncFailed
	defer func() { k.logDingTalkSync(trigger, result, started) }()
	status, err := snapshot(ctx, principal)
	if err != nil {
		if isBridgeStatus(err, http.StatusConflict) {
			return dingTalkSyncBusy, ErrRuntimeBusy
		}
		return dingTalkSyncFailed, err
	}
	switch status.State {
	case "not_authorized":
		if status.Bundle != "" {
			return dingTalkSyncFailed, errors.New("invalid DingTalk authorization snapshot")
		}
		return dingTalkSyncNotAuthorized, nil
	case "authorized":
		if status.Bundle == "" {
			return dingTalkSyncFailed, errors.New("invalid DingTalk authorization snapshot")
		}
	default:
		return dingTalkSyncFailed, errors.New("invalid DingTalk authorization snapshot")
	}
	changed, err := k.persistDingTalkBundle(ctx, principal, status.Bundle)
	if err != nil {
		return dingTalkSyncFailed, err
	}
	if changed {
		return dingTalkSyncUpdated, nil
	}
	return dingTalkSyncUnchanged, nil
}

func (k *Kubernetes) logDingTalkSync(trigger, result string, started time.Time) {
	slog.Info("dingtalk authorization snapshot sync",
		"trigger", trigger,
		"result", result,
		"duration_ms", time.Since(started).Milliseconds(),
	)
}

func (k *Kubernetes) persistDingTalkBundle(ctx context.Context, principal, bundle string) (bool, error) {
	if principal == "" || len(bundle) == 0 || len(bundle) > 512*1024 {
		return false, fmt.Errorf("invalid dingtalk auth bundle")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(bundle)
	if err != nil || base64.StdEncoding.EncodeToString(decoded) != bundle {
		return false, fmt.Errorf("invalid dingtalk auth bundle")
	}
	secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
	changed := false
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		secret, loadErr := secrets.Get(ctx, modelSecretName(principal), metav1.GetOptions{})
		if loadErr != nil {
			return loadErr
		}
		if string(secret.Data["dws-auth-bundle"]) == bundle {
			return nil
		}
		secret = secret.DeepCopy()
		if secret.Data == nil {
			secret.Data = map[string][]byte{}
		}
		secret.Data["dws-auth-bundle"] = []byte(bundle)
		if _, updateErr := secrets.Update(ctx, secret, metav1.UpdateOptions{}); updateErr != nil {
			return updateErr
		}
		changed = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("store employee dingtalk authorization: %w", err)
	}
	return changed, nil
}

func (k *Kubernetes) XiaohongshuAuthorization(ctx context.Context, principal string) (XiaohongshuAuthSettings, error) {
	bundle := k.xiaohongshuBundle(ctx, principal)
	status, err := k.xhs.AuthStatus(ctx, principal, bundle)
	if err != nil {
		if errors.Is(err, xhsworker.ErrNotAuthorized) || errors.Is(err, xhsworker.ErrInvalidAuthorization) {
			return XiaohongshuAuthSettings{State: "not_authorized"}, nil
		}
		return XiaohongshuAuthSettings{}, err
	}
	if status.Bundle != "" {
		if !xhsworker.ValidAttemptID(status.AttemptID) {
			logXiaohongshuSave(ctx, principal, "", "xhs_auth_persist_failed")
			return XiaohongshuAuthSettings{}, fmt.Errorf("invalid xiaohongshu authorization attempt")
		}
		if err = k.persistXiaohongshuBundle(ctx, principal, bundle, status.Bundle); err != nil {
			logXiaohongshuSave(ctx, principal, status.AttemptID, "xhs_auth_persist_failed")
			return XiaohongshuAuthSettings{}, err
		}
		logXiaohongshuSave(ctx, principal, status.AttemptID, "xhs_auth_persisted")
		if _, err = k.xhs.AckAuth(ctx, principal, status.AttemptID, false); err != nil {
			logXiaohongshuSave(ctx, principal, status.AttemptID, "xhs_auth_ack_failed")
			return XiaohongshuAuthSettings{}, err
		}
		logXiaohongshuSave(ctx, principal, status.AttemptID, "xhs_auth_acknowledged")
		status.State, status.Bundle = "authorized", ""
	}
	return xhsAuthSettings(status), nil
}

func (k *Kubernetes) StartXiaohongshuAuthorization(ctx context.Context, principal string) (XiaohongshuAuthSettings, error) {
	status, err := k.xhs.StartAuth(ctx, principal)
	return xhsAuthSettings(status), err
}

func (k *Kubernetes) XiaohongshuAuthorizationObservation(ctx context.Context, principal, authorizationID string) (xhsworker.AuthObservation, error) {
	return k.xhs.AuthObservation(ctx, principal, authorizationID)
}

func (k *Kubernetes) SubmitXiaohongshuSMS(ctx context.Context, principal string, input xhsworker.SMSSubmissionRequest) (xhsworker.SMSSubmission, error) {
	return k.xhs.SubmitSMS(ctx, principal, input)
}

func (k *Kubernetes) xiaohongshuBundle(ctx context.Context, principal string) string {
	secret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil {
		return ""
	}
	return string(secret.Data["xhs-auth-bundle"])
}

func (k *Kubernetes) AuthenticateXiaohongshuRuntime(ctx context.Context, principal, token string) bool {
	if principal == "" || token == "" {
		return false
	}
	secret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil {
		return false
	}
	expected := secret.Data["xiaohongshu-runtime-token"]
	return len(expected) == len(token) && subtle.ConstantTimeCompare(expected, []byte(token)) == 1
}

func (k *Kubernetes) ExecuteXiaohongshu(ctx context.Context, principal string, request xhsworker.ExecuteRequest) (xhsworker.ExecuteResult, error) {
	request.Principal = principal
	request.Bundle = k.xiaohongshuBundle(ctx, principal)
	if request.Bundle == "" {
		return xhsworker.ExecuteResult{}, xhsworker.ErrNotAuthorized
	}
	return k.xhs.Execute(ctx, request)
}

func (k *Kubernetes) AuthenticateQichachaRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "qichacha-runtime-token")
}
func (k *Kubernetes) AuthenticateGCXRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "gcx-runtime-token")
}
func (k *Kubernetes) AuthenticateZhihuRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "zhihu-runtime-token")
}
func (k *Kubernetes) AuthenticateWeComRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "wecom-runtime-token")
}
func (k *Kubernetes) AuthenticatePluginRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "plugins-runtime-token")
}

func (k *Kubernetes) ExecuteQichacha(ctx context.Context, principal string, request toolworker.Request) (toolworker.Result, error) {
	request.Principal, request.Environment = principal, nil
	return k.qichacha.Execute(ctx, request)
}
func (k *Kubernetes) ExecuteGCX(ctx context.Context, principal string, request toolworker.Request) (toolworker.Result, error) {
	if !k.gcx.Enabled() {
		return toolworker.Result{}, toolworker.ErrUnavailable
	}
	request.Principal, request.Environment = principal, nil
	return k.gcx.Execute(ctx, request)
}
func (k *Kubernetes) ExecuteWeCom(ctx context.Context, principal string, request toolworker.Request) (toolworker.Result, error) {
	request.Principal, request.Environment = principal, nil
	return k.wecom.Execute(ctx, request)
}
func (k *Kubernetes) ExecuteWeComFile(ctx context.Context, principal string, request toolworker.FileRequest) (toolworker.Result, error) {
	request.Principal = principal
	return k.wecom.ExecuteFile(ctx, request)
}

func cloneSecretData(src map[string][]byte) map[string][]byte {
	dst := make(map[string][]byte, len(src))
	for key, value := range src {
		copied := make([]byte, len(value))
		copy(copied, value)
		dst[key] = copied
	}
	return dst
}

func (k *Kubernetes) fetchEmployeeSecretData(ctx context.Context, name string) (map[string][]byte, error) {
	ch := k.secretFetch.DoChan(name, func() (any, error) {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		secret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(fetchCtx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		return cloneSecretData(secret.Data), nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(map[string][]byte), nil
	}
}

func (k *Kubernetes) authenticateEmployeeRuntimeToken(ctx context.Context, principal, token, key string) bool {
	if principal == "" || token == "" {
		return false
	}
	data, err := k.fetchEmployeeSecretData(ctx, modelSecretName(principal))
	if err != nil {
		return false
	}
	expected := data[key]
	return len(expected) == len(token) && subtle.ConstantTimeCompare(expected, []byte(token)) == 1
}

func (k *Kubernetes) persistXiaohongshuBundle(ctx context.Context, principal, expectedBundle, bundle string) error {
	if len(bundle) == 0 || len(bundle) > 64*1024 {
		return fmt.Errorf("invalid xiaohongshu auth bundle")
	}
	raw, err := base64.StdEncoding.DecodeString(bundle)
	if err != nil || len(raw) > 32*1024 {
		return fmt.Errorf("invalid xiaohongshu auth bundle")
	}
	var cookies map[string]any
	if json.Unmarshal(raw, &cookies) != nil {
		return fmt.Errorf("invalid xiaohongshu auth bundle")
	}
	allowed := map[string]bool{"a1": true, "webId": true, "web_session": true, "web_session_sec": true, "id_token": true, "websectiga": true, "sec_poison_id": true, "xsecappid": true, "gid": true, "abRequestId": true, "webBuild": true, "loadts": true, "saved_at": true}
	for key, value := range cookies {
		if !allowed[key] {
			return fmt.Errorf("invalid xiaohongshu auth bundle")
		}
		if key == "saved_at" {
			if _, ok := value.(float64); !ok {
				return fmt.Errorf("invalid xiaohongshu auth bundle")
			}
			continue
		}
		text, ok := value.(string)
		if !ok || text == "" || len(text) > 8*1024 {
			return fmt.Errorf("invalid xiaohongshu auth bundle")
		}
	}
	if a1, ok := cookies["a1"].(string); !ok || a1 == "" {
		return fmt.Errorf("invalid xiaohongshu auth bundle")
	}
	if session, ok := cookies["web_session"].(string); !ok || session == "" {
		return fmt.Errorf("invalid xiaohongshu auth bundle")
	}
	secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
	secret, err := secrets.Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("load employee credential secret: %w", err)
	}
	current := string(secret.Data["xhs-auth-bundle"])
	if current == bundle {
		return nil
	}
	if current != expectedBundle {
		return fmt.Errorf("xiaohongshu authorization changed while saving")
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	secret.Data["xhs-auth-bundle"] = []byte(bundle)
	if _, err = secrets.Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("store employee xiaohongshu authorization: %w", err)
	}
	return nil
}

func (k *Kubernetes) startBridge(ctx context.Context, principal, name string) (*Bridge, error) {
	engine := "pi"
	if sts, err := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{}); err == nil {
		engine = statefulSetEngine(sts)
	} else if !apierrors.IsNotFound(err) {
		return nil, err
	}
	if storage, ok := k.storageCoordinator(); ok {
		if lifecycle, storageErr := storage.RuntimeStorage(ctx, name); storageErr == nil && (lifecycle.State == workspace.RuntimeStorageCold || lifecycle.State == workspace.RuntimeStorageRestoring || lifecycle.State == workspace.RuntimeStorageFailed) {
			engine = lifecycle.Engine
		}
	}
	if IsAttachmentQuery(ctx) {
		return nil, ErrAttachmentRuntimeNotReady
	}
	return k.startBridgeForEngine(ctx, principal, name, engine)
}

func (k *Kubernetes) startBridgeForEngine(ctx context.Context, principal, name, engine string) (*Bridge, error) {
	return k.startBridgeForEngineMode(ctx, principal, name, engine, false)
}

func (k *Kubernetes) startBridgeForEngineMode(ctx context.Context, principal, name, engine string, allowSwitch bool) (*Bridge, error) {
	return k.startBridgeForEngineUpdate(ctx, principal, name, engine, allowSwitch, false)
}

func (k *Kubernetes) startBridgeForEngineUpdate(ctx context.Context, principal, name, engine string, allowSwitch, updateImage bool) (*Bridge, error) {
	return k.startBridgeForEngineInitialization(ctx, principal, name, engine, allowSwitch, updateImage, nil)
}

func (k *Kubernetes) startBridgeForEngineInitialization(ctx context.Context, principal, name, engine string, allowSwitch, updateImage bool, initialization *emptyWorkspaceInitialization) (bridgeResult *Bridge, resultErr error) {
	ctx, span := observability.StartSpan(ctx, "runtime.ensure_ready",
		attribute.String("tugantry.runtime.engine", engine),
		attribute.Bool("tugantry.runtime.switch", allowSwitch),
	)
	defer func() { observability.EndSpan(span, resultErr) }()
	settings, err := k.Model(ctx, principal)
	if err != nil {
		return nil, err
	}
	if !settings.Configured {
		return nil, ErrModelNotConfigured
	}
	span.AddEvent("runtime.model_configured")
	lockedCtx, holder, unlock, err := k.acquireControlLockWithLease(ctx, name+"/engine")
	if err != nil {
		return nil, err
	}
	span.AddEvent("runtime.statefulset_ready")
	defer unlock()
	ctx = lockedCtx
	if updateImage {
		var changed bool
		engine, changed, err = k.runtimeImageUpdate(ctx, principal)
		if err != nil {
			return nil, err
		}
		if !changed {
			return nil, errRuntimeImageCurrent
		}
	}
	previousEngine := ""
	restoring := false
	var verified *verifiedRestore
	verifiedStore, verifyErr := k.verifiedRestoreStore()
	if verifyErr != nil {
		return nil, verifyErr
	}
	if initialization != nil {
		completed, initErr := k.admitEmptyWorkspaceInitialization(ctx, name, holder, initialization)
		if initErr != nil {
			return nil, initErr
		}
		if completed {
			return k.runtimeBridge(name), nil
		}
		ctx = WithRestoreAttempt(ctx, initialization.attempt)
	}
	if verifiedStore != nil {
		verified, restoring, err = k.prepareVerifiedRestore(ctx, principal, name, holder, verifiedStore)
		if verified != nil {
			defer func() {
				if resultErr != nil {
					failCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_ = verified.store.FailVerifiedRuntimeRestore(failCtx, name, verified.lifecycle.RestoreAttemptID, holder, restoreErrorCode(resultErr), time.Now())
				}
			}()
		}
		if err != nil {
			return nil, err
		}
		if restoring {
			k.setWarmStatus(name, restoreStatus(verified.lifecycle, "storage_restoring", 20))
		}
	}

	if allowSwitch {
		if sts, getErr := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{}); getErr == nil {
			previousEngine = statefulSetEngine(sts)
		}
	}
	if allowSwitch {
		err = k.activateEngineImage(ctx, name, principal, engine, updateImage)
	} else {
		err = k.activateCurrentEngine(ctx, name, principal, engine)
	}
	if err != nil {
		return nil, err
	}
	if allowSwitch && previousEngine != "" && previousEngine != engine {
		span.AddEvent("runtime.previous_pod_stopped")
	}
	clearSwitch := true
	defer func() {
		if clearSwitch {
			_ = k.clearRuntimeSwitch(ctx, name, engine)
		}
	}()
	if err := k.scaleReplicas(ctx, name, 1); err != nil {
		return nil, err
	}
	span.AddEvent("runtime.scaled")
	bridge := k.runtimeBridge(name)
	startTimeout := k.cfg.StartTimeout
	if restoring && k.cfg.StorageRestoreTimeout > startTimeout {
		startTimeout = k.cfg.StorageRestoreTimeout
	}
	deadline, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	if err = k.waitForRuntimeSupervisor(deadline, principal, name, engine, func(event string) {
		span.AddEvent(event)
	}); err != nil {
		return nil, err
	}
	if storage, ok := k.storageCoordinator(); ok {
		if verified != nil {
			if initialization != nil {
				if err = k.initializeVerifiedEmptyWorkspace(deadline, principal, name, settings.ModelID, initialization, verified, bridge); err != nil {
					return nil, err
				}
			}
			k.setWarmStatus(name, restoreStatus(verified.lifecycle, "storage_verifying", 88))
			if err = k.finishVerifiedRestore(deadline, principal, name, verified, bridge); err != nil {
				return nil, err
			}
		} else {
			if err = k.resumeCompletedRestore(deadline, principal, name, bridge); err != nil {
				return nil, err
			}
			if err = storage.MarkRuntimeMounted(ctx, name, time.Now()); err != nil {
				return nil, fmt.Errorf("record workspace mount: %w", err)
			}
		}
	}

	if err := k.clearRuntimeSwitch(ctx, name, engine); err != nil {
		return nil, err
	}
	clearSwitch = false
	span.AddEvent("runtime.supervisor_ready")
	return bridge, nil
}

func (k *Kubernetes) waitForRuntimeSupervisor(ctx context.Context, principal, name, engine string, addEvent func(string)) error {
	sts, err := k.getRuntimeStatefulSet(ctx, name)
	if err != nil {
		return err
	}
	expectedImage, err := k.appliedRuntimeImage(sts)
	if err != nil {
		return err
	}
	interval := k.probeInterval
	if interval <= 0 {
		interval = runtimeReadyPollInterval
	}
	probeTimeout := k.probeTimeout
	if probeTimeout <= 0 {
		probeTimeout = runtimeReadyProbeTimeout
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	scheduledReported, readyReported := false, false
	for {
		scheduled, ready, statusErr := k.targetRuntimePodStatus(ctx, principal, expectedImage)
		if statusErr != nil {
			return statusErr
		}
		if scheduled && !scheduledReported {
			addEvent("runtime.target_pod_scheduled")
			scheduledReported = true
		}
		if ready {
			if !readyReported {
				addEvent("runtime.target_pod_ready")
				readyReported = true
			}
			state, probeErr := k.probeRuntimeEngineWithTimeout(ctx, name, probeTimeout)
			if probeErr == nil && state.Engine == engine {
				addEvent("runtime.bridge_ready")
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("runtime start timeout: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (k *Kubernetes) probeRuntimeEngine(ctx context.Context, name string) (RuntimeEngineState, error) {
	timeout := k.probeTimeout
	if timeout <= 0 {
		timeout = runtimeReadyProbeTimeout
	}
	return k.probeRuntimeEngineWithTimeout(ctx, name, timeout)
}

func (k *Kubernetes) probeRuntimeEngineWithTimeout(ctx context.Context, name string, timeout time.Duration) (RuntimeEngineState, error) {
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return k.runtimeProbe(probeCtx, name)
}

func (k *Kubernetes) targetRuntimePodStatus(ctx context.Context, principal, expectedImage string) (scheduled, ready bool, err error) {
	pods, err := k.client.CoreV1().Pods(k.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: runtimePodSelector(principal)})
	if err != nil {
		return false, false, err
	}
	if len(pods.Items) == 0 {
		return false, false, nil
	}
	pod := newestPod(pods.Items)
	if pod.DeletionTimestamp != nil || !podUsesRuntimeImage(pod, expectedImage) {
		return false, false, nil
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled {
			scheduled = condition.Status == corev1.ConditionTrue
		}
	}
	ready = runtimeAgentReady(&pod)
	return scheduled, ready, nil
}

func (k *Kubernetes) activateCurrentEngine(ctx context.Context, name, principal, engine string) error {
	if _, err := k.imageForEngine(engine); err != nil {
		return err
	}
	sts, err := k.getRuntimeStatefulSet(ctx, name)
	if apierrors.IsNotFound(err) {
		return k.ensure(ctx, name, principal, engine)
	}
	if err != nil {
		return err
	}
	if target := sts.Annotations[runtimeSwitchAnnotation]; target != "" {
		return ErrRuntimeBusy
	}
	if statefulSetEngine(sts) != engine {
		return ErrRuntimeEngineMismatch
	}
	return k.ensure(ctx, name, principal, engine)
}

func (k *Kubernetes) RuntimeEngine(ctx context.Context, principal string) (string, error) {
	sts, err := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, runtimeName(principal), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return statefulSetEngine(sts), nil
}

func (k *Kubernetes) SwitchRuntimeEngine(ctx context.Context, principal, engine string) error {
	_, err := k.startBridgeForEngineMode(ctx, principal, runtimeName(principal), engine, true)
	return err
}

func (k *Kubernetes) activateEngine(ctx context.Context, name, principal, engine string) error {
	return k.activateEngineImage(ctx, name, principal, engine, false)
}

func (k *Kubernetes) activateEngineImage(ctx context.Context, name, principal, engine string, updateImage bool) error {
	if _, err := k.imageForEngine(engine); err != nil {
		return err
	}
	sts, err := k.getRuntimeStatefulSet(ctx, name)
	if apierrors.IsNotFound(err) {
		return k.ensure(ctx, name, principal, engine)
	}
	if err != nil {
		return err
	}
	if updateImage && sts.Annotations[runtimeSwitchAnnotation] != "" {
		// The update caller holds the distributed engine lock. Reconcile a
		// completed/expired switch here, rather than relying on the browser's
		// concurrent status poll to clear it after this request returns busy.
		if _, err := k.RuntimeStatus(ctx, principal); err != nil {
			return err
		}
		sts, err = k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
	}
	if target := sts.Annotations[runtimeSwitchAnnotation]; target != "" {
		return ErrRuntimeBusy
	}
	current := statefulSetEngine(sts)
	if current == engine && !updateImage {
		return k.ensure(ctx, name, principal, engine)
	}
	if sts.Spec.Replicas != nil && *sts.Spec.Replicas > 0 {
		state, stateErr := k.runtimeBridge(name).RuntimeEngineState(ctx)
		if stateErr != nil {
			return fmt.Errorf("check runtime before engine switch: %w", stateErr)
		}
		if state.Engine != current || state.Active > 0 || state.Queued > 0 {
			return ErrRuntimeBusy
		}
	}
	markSwitch := func(mutationCtx context.Context) error {
		return retry.RetryOnConflict(retry.DefaultRetry, func() error {
			currentSTS, getErr := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(mutationCtx, name, metav1.GetOptions{})
			if getErr != nil {
				return getErr
			}
			if currentSTS.Annotations[runtimeSwitchAnnotation] != "" || statefulSetEngine(currentSTS) != current {
				return ErrRuntimeBusy
			}
			if currentSTS.Annotations == nil {
				currentSTS.Annotations = map[string]string{}
			}
			currentSTS.Annotations[runtimeSwitchAnnotation] = engine
			currentSTS.Annotations[runtimeSwitchStartedAnnotation] = time.Now().UTC().Format(time.RFC3339Nano)
			_, updateErr := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Update(mutationCtx, currentSTS, metav1.UpdateOptions{})
			return updateErr
		})
	}
	if err = k.stopIdleRuntime(ctx, name, principal, "engine_switch", markSwitch); err != nil {
		_ = k.clearRuntimeSwitch(ctx, name, engine)
		return err
	}
	if err = k.waitForRuntimePodsStopped(ctx, principal); err != nil {
		_ = k.clearRuntimeSwitch(ctx, name, engine)
		return err
	}
	if err = k.ensure(ctx, name, principal, engine); err != nil {
		_ = k.clearRuntimeSwitch(ctx, name, engine)
		return err
	}
	k.setWarmStatus(name, RuntimeStatus{State: "switching", Progress: 75})
	return nil
}

func (k *Kubernetes) clearRuntimeSwitch(ctx context.Context, name, engine string) error {
	clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for attempt := 0; attempt < 3; attempt++ {
		sts, err := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(clearCtx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if sts.Annotations[runtimeSwitchAnnotation] != engine {
			return nil
		}
		delete(sts.Annotations, runtimeSwitchAnnotation)
		delete(sts.Annotations, runtimeSwitchStartedAnnotation)
		if _, err = k.client.AppsV1().StatefulSets(k.cfg.Namespace).Update(clearCtx, sts, metav1.UpdateOptions{}); err == nil {
			return nil
		} else if !apierrors.IsConflict(err) {
			return err
		}
	}
	return ErrRuntimeBusy
}

func (k *Kubernetes) runtimeBridge(name string) *Bridge {
	bridge := NewBridge("http://"+name+"."+k.cfg.Namespace+".svc.cluster.local:8787", k.employeeBridgeToken(name), k.cfg.RequestTimeout)
	bridge.personalModelResolver = k.personalModelResolver
	return bridge
}

func (k *Kubernetes) syncPodPluginsIfNeeded(ctx context.Context, principal, name string, bridge *Bridge) {
	if k.cfg.Plugins == nil || k.cfg.Plugins.Count() == 0 || !k.cfg.Plugins.RequiresHTTPSync(64*1024) {
		return
	}
	manifestHash := k.cfg.Plugins.ManifestHash()
	if manifestHash == "" {
		return
	}
	podKey := manifestHash
	if pods, err := k.listRuntimePods(ctx, principal); err == nil && len(pods) > 0 {
		podKey = string(pods[0].UID) + "|" + manifestHash
	}
	k.mu.Lock()
	if k.syncedPluginHashes != nil && k.syncedPluginHashes[name] == podKey {
		k.mu.Unlock()
		return
	}
	k.mu.Unlock()
	if err := bridge.SyncPluginSpecs(ctx, principal, k.cfg.Plugins); err != nil {
		return
	}
	k.mu.Lock()
	if k.syncedPluginHashes == nil {
		k.syncedPluginHashes = make(map[string]string)
	}
	k.syncedPluginHashes[name] = podKey
	k.mu.Unlock()
}

func (k *Kubernetes) bridgeForRequest(ctx context.Context, principal, name string) (*Bridge, error) {
	if RuntimeReady(ctx, principal) {
		b := k.runtimeBridge(name)
		k.syncPodPluginsIfNeeded(ctx, principal, name, b)
		return b, nil
	}
	if IsAttachmentQuery(ctx) {
		return nil, ErrAttachmentRuntimeNotReady
	}
	b, err := k.startBridge(ctx, principal, name)
	if err == nil {
		k.syncPodPluginsIfNeeded(ctx, principal, name, b)
	}
	return b, err
}

func (k *Kubernetes) bridgeForEngineRequest(ctx context.Context, principal, name, engine string) (*Bridge, error) {
	if RuntimeReady(ctx, principal) {
		// The trusted HTTP gate already verified that the employee Runtime is
		// reachable. The Runtime history endpoint remains responsible for
		// rejecting a task whose fixed engine differs from the active image.
		b := k.runtimeBridge(name)
		k.syncPodPluginsIfNeeded(ctx, principal, name, b)
		return b, nil
	}
	b, err := k.startBridgeForEngine(ctx, principal, name, engine)
	if err == nil {
		k.syncPodPluginsIfNeeded(ctx, principal, name, b)
	}
	return b, err
}

func (k *Kubernetes) Model(ctx context.Context, principal string) (ModelSettings, error) {
	defaultProvider := k.systemProvider()
	defaultModel := k.effectiveSystemDefaultModel()
	secret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return ModelSettings{Configured: true, Provider: defaultProvider, ModelID: defaultModel}, nil
	}
	if err != nil {
		return ModelSettings{}, err
	}
	modelID := string(secret.Data["model-id"])
	provider := string(secret.Data["provider"])
	if provider == "" {
		provider = defaultProvider
	}
	configured := modelID != "" && !modelcatalog.IsRetired(modelID)
	if provider == "litellm" {
		_, allowed := k.effectiveSystemGateway()
		configured = configured && contains(allowed, modelID)
	} else if provider != "deepseek" {
		configured = configured && len(secret.Data["api-key"]) > 0
	}
	return ModelSettings{Configured: configured, Provider: provider, ModelID: modelID}, nil
}

func (k *Kubernetes) ConfigureModel(ctx context.Context, principal string, model ModelConfig) error {
	name := runtimeName(principal)
	unlock, err := k.acquireControlLock(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	active, err := k.hasActivity(ctx, name)
	if err != nil {
		return err
	}
	if active {
		return ErrRuntimeBusy
	}
	if model.Provider == "litellm" {
		_, allowed := k.effectiveSystemGateway()
		if model.ModelID == "" || modelcatalog.IsRetired(model.ModelID) || !contains(allowed, model.ModelID) {
			return errors.New("LiteLLM model alias is not enabled")
		}
		employeeSecret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
		if err != nil || len(employeeSecret.Data["litellm-api-key"]) < 16 || string(employeeSecret.Data["litellm-key-ready"]) != "true" {
			return errors.New("LiteLLM Virtual Key is unavailable")
		}
	}
	labels := map[string]string{"app.kubernetes.io/name": "pi-runtime-model", "app.kubernetes.io/part-of": "tugantry", "app.kubernetes.io/managed-by": "tugantry", ownerLabel: principal}
	secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
	secretName := modelSecretName(principal)
	data := map[string][]byte{"provider": []byte(model.Provider), "model-id": []byte(model.ModelID)}
	if model.Provider != "deepseek" && model.Provider != "litellm" {
		data["api-key"] = []byte(model.APIKey)
	}
	storeConfiguration := func(mutationCtx context.Context) error {
		current, getErr := secrets.Get(mutationCtx, secretName, metav1.GetOptions{})
		if apierrors.IsNotFound(getErr) {
			_, createErr := secrets.Create(mutationCtx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretName, Labels: labels}, Type: corev1.SecretTypeOpaque, Data: data}, metav1.CreateOptions{})
			return createErr
		}
		if getErr != nil {
			return getErr
		}
		current = current.DeepCopy()
		if current.Data == nil {
			current.Data = map[string][]byte{}
		}
		if model.Provider == "deepseek" || model.Provider == "litellm" {
			delete(current.Data, "api-key")
		}
		for key, value := range data {
			current.Data[key] = value
		}
		current.Labels = labels
		_, updateErr := secrets.Update(mutationCtx, current, metav1.UpdateOptions{})
		return updateErr
	}
	if err = k.stopIdleRuntimeLocked(ctx, name, principal, "model_configuration", storeConfiguration); err != nil {
		return fmt.Errorf("store employee model configuration: %w", err)
	}
	return nil
}

func (k *Kubernetes) LiteLLMCredential(ctx context.Context, principal string) (litellm.Credential, bool, error) {
	secret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return litellm.Credential{}, false, nil
	}
	if err != nil {
		return litellm.Credential{}, false, err
	}
	credential := litellm.Credential{
		UserID:      string(secret.Data["litellm-user-id"]),
		Key:         string(secret.Data["litellm-api-key"]),
		PreviousKey: string(secret.Data["litellm-previous-api-key"]),
		Ready:       string(secret.Data["litellm-key-ready"]) == "true",
	}
	return credential, credential.UserID != "" && len(credential.Key) >= 16, nil
}

func (k *Kubernetes) StoreLiteLLMCredential(ctx context.Context, principal string, credential litellm.Credential) error {
	if credential.UserID == "" || len(credential.Key) < 16 {
		return errors.New("invalid employee LiteLLM credential")
	}
	labels := map[string]string{"app.kubernetes.io/name": "pi-runtime-model", "app.kubernetes.io/part-of": "tugantry", "app.kubernetes.io/managed-by": "tugantry", ownerLabel: principal}
	secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
	secretName := modelSecretName(principal)
	secret, err := secrets.Get(ctx, secretName, metav1.GetOptions{})
	previousKey := ""
	restartRequired := false
	if err == nil {
		previousKey = string(secret.Data["litellm-api-key"])
		restartRequired = secret.Annotations[liteLLMRestartAnnotation] == "true"
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("load employee LiteLLM credential: %w", err)
	}
	if previousKey != "" && previousKey != credential.Key {
		restartRequired = true
	}
	storeCredential := func(mutationCtx context.Context) error {
		current, getErr := secrets.Get(mutationCtx, secretName, metav1.GetOptions{})
		if apierrors.IsNotFound(getErr) {
			data := map[string][]byte{
				"litellm-user-id": []byte(credential.UserID), "litellm-api-key": []byte(credential.Key),
				"litellm-key-ready": []byte(boolString(credential.Ready)),
			}
			if credential.PreviousKey != "" {
				data["litellm-previous-api-key"] = []byte(credential.PreviousKey)
			}
			if defaultModelID := k.enabledDefaultModel(); defaultModelID != "" {
				data["provider"] = []byte("litellm")
				data["model-id"] = []byte(defaultModelID)
			}
			annotations := map[string]string{}
			if restartRequired {
				annotations[liteLLMRestartAnnotation] = "true"
			}
			_, createErr := secrets.Create(mutationCtx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretName, Labels: labels, Annotations: annotations}, Type: corev1.SecretTypeOpaque, Data: data}, metav1.CreateOptions{})
			return createErr
		}
		if getErr != nil {
			return getErr
		}
		current = current.DeepCopy()
		if current.Data == nil {
			current.Data = map[string][]byte{}
		}
		current.Data["litellm-user-id"] = []byte(credential.UserID)
		current.Data["litellm-api-key"] = []byte(credential.Key)
		current.Data["litellm-key-ready"] = []byte(boolString(credential.Ready))
		if defaultModelID := k.enabledDefaultModel(); defaultModelID != "" {
			_, allowed := k.effectiveSystemGateway()
			existingProvider := string(current.Data["provider"])
			existingModel := string(current.Data["model-id"])
			if existingProvider == "" || existingModel == "" || (existingProvider == "litellm" && !contains(allowed, existingModel)) {
				current.Data["provider"] = []byte("litellm")
				current.Data["model-id"] = []byte(defaultModelID)
			}
		}
		if credential.PreviousKey == "" {
			delete(current.Data, "litellm-previous-api-key")
		} else {
			current.Data["litellm-previous-api-key"] = []byte(credential.PreviousKey)
		}
		if current.Labels == nil {
			current.Labels = map[string]string{}
		}
		for key, value := range labels {
			current.Labels[key] = value
		}
		if restartRequired {
			if current.Annotations == nil {
				current.Annotations = map[string]string{}
			}
			current.Annotations[liteLLMRestartAnnotation] = "true"
		}
		_, updateErr := secrets.Update(mutationCtx, current, metav1.UpdateOptions{})
		return updateErr
	}
	// Secret-backed environment variables are captured when the Pod starts and
	// do not change in a running Runtime. If login provisioning recovered a
	// missing or expired remote key, keeping the existing Pod alive would leave
	// it using the rejected key even though the employee Secret is already
	// healthy. The unified stop flow refuses to interrupt an active Turn, saves
	// the latest DingTalk snapshot, and waits for the old Pod to disappear.
	if restartRequired {
		if err = k.stopIdleRuntime(ctx, runtimeName(principal), principal, "litellm_credential_rotation", storeCredential); err != nil {
			return fmt.Errorf("restart Runtime after employee LiteLLM credential replacement: %w", err)
		}
		if err = k.waitForRuntimePodsStopped(ctx, principal); err != nil {
			return fmt.Errorf("wait for Runtime after employee LiteLLM credential replacement: %w", err)
		}
		if err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
			current, getErr := secrets.Get(ctx, secretName, metav1.GetOptions{})
			if getErr != nil {
				return getErr
			}
			if current.Annotations == nil || current.Annotations[liteLLMRestartAnnotation] != "true" {
				return nil
			}
			delete(current.Annotations, liteLLMRestartAnnotation)
			_, updateErr := secrets.Update(ctx, current, metav1.UpdateOptions{})
			return updateErr
		}); err != nil {
			return fmt.Errorf("clear employee LiteLLM Runtime restart marker: %w", err)
		}
	} else if err = storeCredential(ctx); err != nil {
		return fmt.Errorf("store employee LiteLLM credential: %w", err)
	}
	return nil
}

func (k *Kubernetes) PrepareLiteLLMKeyRotation(ctx context.Context, principal string) error {
	name := runtimeName(principal)
	unlock, err := k.acquireControlLock(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	active, err := k.hasActivity(ctx, name)
	if err != nil {
		return err
	}
	if active {
		return ErrRuntimeBusy
	}
	if err = k.stopIdleRuntimeLocked(ctx, name, principal, "litellm_key_rotation", nil); err != nil {
		return err
	}
	return k.waitForRuntimePodsStopped(ctx, principal)
}

func boolString(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func (k *Kubernetes) GiteaAuthorization(ctx context.Context, principal string) (GiteaAuthSettings, error) {
	secret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return GiteaAuthSettings{State: "not_authorized"}, nil
	}
	if err != nil {
		return GiteaAuthSettings{}, err
	}
	username, token := string(secret.Data["gitea-username"]), string(secret.Data["gitea-token"])
	if username == "" && token == "" {
		return GiteaAuthSettings{State: "not_authorized"}, nil
	}
	if !validSCMCredential(username, token) {
		return GiteaAuthSettings{}, errors.New("stored Gitea authorization is invalid")
	}
	return GiteaAuthSettings{State: "authorized", Username: username}, nil
}

func (k *Kubernetes) GiteaCredentials(ctx context.Context, principal string) (string, string, error) {
	secret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil {
		return "", "", err
	}
	username, token := string(secret.Data["gitea-username"]), string(secret.Data["gitea-token"])
	if !validSCMCredential(username, token) {
		return "", "", errors.New("Gitea authorization is not configured")
	}
	return username, token, nil
}

func (k *Kubernetes) ConfigureGiteaAuthorization(ctx context.Context, principal, username, token string) error {
	if !validSCMCredential(username, token) {
		return errors.New("invalid Gitea authorization")
	}
	name := runtimeName(principal)
	unlock, err := k.acquireControlLock(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	active, err := k.hasActivity(ctx, name)
	if err != nil {
		return err
	}
	if active {
		return ErrRuntimeBusy
	}
	secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
	secret, err := secrets.Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil {
		return err
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	secret.Data["gitea-username"], secret.Data["gitea-token"] = []byte(username), []byte(token)
	if _, err = secrets.Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("store employee Gitea authorization: %w", err)
	}
	return nil
}

func (k *Kubernetes) AuthenticateSCMRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "scm-runtime-token")
}

func (k *Kubernetes) AuthenticateSCMGitTicket(ctx context.Context, value string) (SCMGitTicket, bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 6 {
		return SCMGitTicket{}, false
	}
	principalBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return SCMGitTicket{}, false
	}
	principal := string(principalBytes)
	secret, err := k.client.CoreV1().Secrets(k.cfg.Namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil {
		return SCMGitTicket{}, false
	}
	return validateSCMGitTicket(value, secret.Data["scm-runtime-token"], time.Now())
}

func (k *Kubernetes) waitForRuntimePodsStopped(ctx context.Context, principal string) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		pods, err := k.client.CoreV1().Pods(k.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: runtimePodSelector(principal)})
		if err != nil {
			return err
		}
		if len(pods.Items) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for runtime shutdown: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (k *Kubernetes) lock(name string) *contextlock.Mutex {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.locks[name] == nil {
		k.locks[name] = &contextlock.Mutex{}
	}
	return k.locks[name]
}

func (k *Kubernetes) beginActivity(ctx context.Context, name string) (func(), error) {
	k.mu.Lock()
	k.active[name]++
	k.last[name] = time.Now()
	k.mu.Unlock()
	leaseID := ""
	var stopRenewal context.CancelFunc
	var renewalDone chan struct{}
	if k.coordinator != nil {
		ttl := 2*k.cfg.RequestTimeout + time.Minute
		if ttl < 10*time.Minute {
			ttl = 10 * time.Minute
		}
		var err error
		leaseID, err = k.coordinator.BeginRuntimeActivity(ctx, name, ttl)
		if err != nil {
			k.mu.Lock()
			k.active[name]--
			k.last[name] = time.Now()
			k.mu.Unlock()
			return nil, fmt.Errorf("register runtime activity: %w", err)
		}
		renewCtx, stop := context.WithCancel(context.Background())
		stopRenewal = stop
		renewalDone = make(chan struct{})
		go func() {
			defer close(renewalDone)
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-renewCtx.Done():
					return
				case <-ticker.C:
					callCtx, cancel := context.WithTimeout(renewCtx, 5*time.Second)
					err := k.coordinator.RenewRuntimeActivity(callCtx, name, leaseID, ttl)
					cancel()
					if err != nil {
						slog.WarnContext(renewCtx, "renew runtime activity failed", "runtime", name)
					}
				}
			}
		}()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if stopRenewal != nil {
				stopRenewal()
				<-renewalDone
			}
			k.mu.Lock()
			k.active[name]--
			k.last[name] = time.Now()
			k.mu.Unlock()
			if k.coordinator != nil && leaseID != "" {
				cleanupRuntimeLease(ctx, "activity", func(cleanup context.Context) error { return k.coordinator.EndRuntimeActivity(cleanup, name, leaseID) })
			}
		})
	}, nil
}

func (k *Kubernetes) hasActivity(ctx context.Context, name string) (bool, error) {
	if k.coordinator != nil {
		return k.coordinator.RuntimeHasActivity(ctx, name)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.active[name] > 0, nil
}

func (k *Kubernetes) acquireControlLock(ctx context.Context, name string) (func(), error) {
	_, _, release, err := k.acquireControlLockWithLease(ctx, name)
	return release, err
}

func (k *Kubernetes) acquireControlLockWithLease(parent context.Context, name string) (context.Context, string, func(), error) {
	ctx, cancelOperation := context.WithCancel(parent)
	local := k.lock(name)
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
	observe := IsAttachmentQuery(parent) || strings.HasSuffix(name, "/navigation")
	waitCtx, waited := ctx, func(error) {}
	if observe {
		waitCtx, waited = observability.StartStage(ctx, "navigation_lock_wait", "layer", "kubernetes", "kind", "local", "lock_key", key)
	}
	lockErr := local.LockContext(waitCtx)
	waited(lockErr)
	if lockErr != nil {
		cancelOperation()
		return nil, "", nil, lockErr
	}
	holder := ""
	var stopRenewal context.CancelFunc
	var renewalDone chan struct{}
	if k.coordinator != nil {
		var err error
		leaseCtx, leased := ctx, func(error) {}
		if observe {
			leaseCtx, leased = observability.StartStage(ctx, "navigation_lock_wait", "layer", "kubernetes", "kind", "database", "lock_key", key)
		}
		holder, err = k.coordinator.AcquireControlLease(leaseCtx, name, controlLeaseTTL)
		leased(err)
		if err != nil {
			local.Unlock()
			cancelOperation()
			return nil, "", nil, fmt.Errorf("acquire control lease: %w", err)
		}
		var renewalCtx context.Context
		renewalCtx, stopRenewal = context.WithCancel(context.Background())
		renewalDone = make(chan struct{})
		go func() {
			defer close(renewalDone)
			interval := k.controlRenewInterval
			if interval <= 0 {
				interval = controlLeaseRenewInterval
			}
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-renewalCtx.Done():
					return
				case <-ticker.C:
					renewCtx, cancel := context.WithTimeout(renewalCtx, 5*time.Second)
					err := k.coordinator.RenewControlLease(renewCtx, name, holder, controlLeaseTTL)
					cancel()
					if renewalCtx.Err() != nil {
						return
					}
					if errors.Is(err, workspace.ErrControlLeaseLost) {
						cancelOperation()
						slog.ErrorContext(parent, "runtime control lease lost", "lock_key", key)
						return
					}
					if err != nil {
						cancelOperation()
						slog.WarnContext(parent, "renew runtime control lease failed", "lock_key", key)
						return
					}
				}
			}
		}()
	}
	var once sync.Once
	return ctx, holder, func() {
		once.Do(func() {
			cancelOperation()
			if stopRenewal != nil {
				stopRenewal()
				<-renewalDone
			}
			if k.coordinator != nil && holder != "" {
				cleanupRuntimeLease(parent, "control", func(cleanup context.Context) error { return k.coordinator.ReleaseControlLease(cleanup, name, holder) })
			}
			local.Unlock()
		})
	}, nil
}

func (k *Kubernetes) ensure(ctx context.Context, name, principal, engine string) error {
	// An active lifecycle stays on its applied template, even between Turns or
	// while Kubernetes is recovering a failed Pod. Releases take effect only
	// after scale-to-zero and complete Pod termination, on the next activation.
	current, getErr := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
	if getErr == nil {
		if current.Spec.Replicas == nil || *current.Spec.Replicas > 0 {
			if statefulSetEngine(current) != engine {
				return ErrRuntimeEngineMismatch
			}
			return nil
		}
		timeout := k.cfg.StartTimeout
		if timeout <= 0 {
			timeout = 3 * time.Minute
		}
		stopCtx, cancel := context.WithTimeout(ctx, timeout)
		err := k.waitForRuntimePodsStopped(stopCtx, principal)
		cancel()
		if err != nil {
			return err
		}
	} else if !apierrors.IsNotFound(getErr) {
		return getErr
	}
	runtimeImage, err := k.imageForEngine(engine)
	if err != nil {
		return err
	}
	if !k.cfg.PreprovisionedBridgeSecret {
		if err := k.ensureRuntimeTokens(ctx, principal); err != nil {
			return err
		}
	}
	restoreEnv := []corev1.EnvVar{}
	allocation := ""
	if storage, ok := k.storageCoordinator(); ok {
		lifecycle, storageErr := storage.RuntimeStorage(ctx, name)
		if storageErr != nil && !errors.Is(storageErr, sql.ErrNoRows) {
			return storageErr
		}
		if lifecycle.RestoreAttemptID != "" && lifecycle.State == workspace.RuntimeStorageRestoring {
			restoreEnv = append(restoreEnv, corev1.EnvVar{Name: "TUGANTRY_STORAGE_RESTORE_REQUIRED", Value: "1"})
			evidence, decodeErr := workspace.DecodeRuntimeRestoreEvidence(lifecycle.RestoreEvidence)
			if decodeErr != nil {
				return decodeErr
			}
			allocation = evidence.AllocationAttempt
		}
	}
	labels := map[string]string{appNameLabel: runtimeAppName, "app.kubernetes.io/part-of": "tugantry", "app.kubernetes.io/managed-by": "tugantry", ownerLabel: principal}
	serviceSelector := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName}
	service, err := k.client.CoreV1().Services(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = k.client.CoreV1().Services(k.cfg.Namespace).Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}, Spec: corev1.ServiceSpec{Selector: serviceSelector, Ports: []corev1.ServicePort{{Name: "bridge", Port: 8787, TargetPort: intstr.FromInt32(8787)}, {Name: "files", Port: 8081, TargetPort: intstr.FromInt32(8081)}}}}, metav1.CreateOptions{})
	} else if err == nil {
		filesPort := corev1.ServicePort{Name: "files", Port: 8081, TargetPort: intstr.FromInt32(8081)}
		selectorChanged := len(service.Spec.Selector) != len(serviceSelector) || service.Spec.Selector[ownerLabel] != principal || service.Spec.Selector[appNameLabel] != runtimeAppName
		if selectorChanged || !hasServicePort(service.Spec.Ports, filesPort) {
			service.Spec.Selector = serviceSelector
			service.Spec.Ports = upsertServicePort(service.Spec.Ports, filesPort)
			_, err = k.client.CoreV1().Services(k.cfg.Namespace).Update(ctx, service, metav1.UpdateOptions{})
		}
	}
	if err != nil {
		return fmt.Errorf("ensure runtime service: %w", err)
	}
	existing, err := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		// Recheck after preparation in case another controller activated it.
		if existing.Spec.Replicas == nil || *existing.Spec.Replicas > 0 {
			if statefulSetEngine(existing) != engine {
				return ErrRuntimeEngineMismatch
			}
			return nil
		}
		optional := true
		if existing.Annotations == nil {
			existing.Annotations = map[string]string{}
		}
		existing.Annotations[runtimeEngineAnnotation] = engine
		existing.Spec.Template.Spec.RuntimeClassName = nil
		existing.Spec.Template.Spec.HostUsers = nil
		existing.Spec.Template.Spec.Containers[0].Image = runtimeImage
		existing.Spec.Template.Spec.Containers[0].Env = append(k.runtimeEnv(principal, optional, engine), restoreEnv...)
		mounts := existing.Spec.Template.Spec.Containers[0].VolumeMounts
		authorMount := corev1.VolumeMount{Name: "git-author", MountPath: "/var/run/tugantry/git-author", ReadOnly: true}
		foundAuthorMount := false
		for i := range mounts {
			if mounts[i].Name == authorMount.Name {
				mounts[i] = authorMount
				foundAuthorMount = true
			}
		}
		if !foundAuthorMount {
			mounts = append(mounts, authorMount)
		}
		existing.Spec.Template.Spec.Containers[0].VolumeMounts = mounts
		existing.Spec.Template.Spec.Volumes = upsertVolume(existing.Spec.Template.Spec.Volumes, k.gitAuthorVolume(principal))
		existing.Spec.Template.Spec.Containers[0].Resources = runtimeAgentResources(k.cfg.ResourceProfile)
		existing.Spec.Template.Spec.Containers[0].ReadinessProbe = runtimeReadinessProbe()
		existing.Spec.Template.Spec.Containers = upsertContainer(existing.Spec.Template.Spec.Containers, k.fileBrowserContainer())
		existing.Spec.Template.Spec.InitContainers = append([]corev1.Container{k.dwsInitContainer(principal, optional, uidForRuntime(), runtimeImage), k.openAIAuthInitContainer(principal, optional, uidForRuntime(), runtimeImage)}, k.fileBrowserInitContainers(principal)...)
		existing.Spec.Template.Spec.Volumes = upsertVolume(existing.Spec.Template.Spec.Volumes, k.dwsAuthVolume(principal, optional))
		existing.Spec.Template.Spec.Volumes = upsertVolume(existing.Spec.Template.Spec.Volumes, k.openAIAuthVolume(principal, optional))
		existing.Spec.Template.Spec.Volumes = removeVolume(existing.Spec.Template.Spec.Volumes, "xhs-auth")
		existing.Spec.Template.Spec.Volumes = removeVolume(existing.Spec.Template.Spec.Volumes, "file-browser-data")
		applyRuntimeNodePreference(&existing.Spec.Template, existing.Annotations[runtimeLastNodeAnnotation])
		_, err = k.client.AppsV1().StatefulSets(k.cfg.Namespace).Update(ctx, existing, metav1.UpdateOptions{})
		return err
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	zero := int32(0)
	nonRoot := true
	uid := int64(10001)
	fsGroup := int64(10001)
	ro := true
	allowEsc := false
	optional := true
	grace := int64(30)
	seccomp := &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}
	var storageClass *string
	if strings.TrimSpace(k.cfg.StorageClass) != "" {
		storageClass = strptr(strings.TrimSpace(k.cfg.StorageClass))
	}
	workspaceClaim := corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "workspace", Labels: labels}, Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, StorageClassName: storageClass, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}}}}
	storage, storageErr := k.verifiedRestoreStore()
	if storageErr != nil {
		return storageErr
	}
	if storage != nil {
		lifecycle, restoring, restoreErr := storage.PrepareRuntimeRestore(ctx, name, time.Now())
		if restoreErr != nil {
			return fmt.Errorf("load workspace recovery point: %w", restoreErr)
		}
		if restoring && lifecycle.RestoreAttemptID != "" {
			snapshot, pointErr := storage.RuntimeRecoveryPoint(ctx, name)
			if pointErr != nil {
				return fmt.Errorf("load workspace recovery point: %w", pointErr)
			}
			applyRuntimeSnapshot(&workspaceClaim, snapshot)
			if allocation != "" {
				workspaceClaim.Labels = map[string]string{}
				for key, value := range labels {
					workspaceClaim.Labels[key] = value
				}
				workspaceClaim.Labels[restoreAllocationLabel] = allocation
			}
		}
	}

	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels, Annotations: map[string]string{runtimeEngineAnnotation: engine}}, Spec: appsv1.StatefulSetSpec{
		ServiceName: name, Replicas: &zero, Selector: &metav1.LabelSelector{MatchLabels: serviceSelector},
		PersistentVolumeClaimRetentionPolicy: &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{WhenDeleted: appsv1.RetainPersistentVolumeClaimRetentionPolicyType, WhenScaled: appsv1.RetainPersistentVolumeClaimRetentionPolicyType},
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{
			ServiceAccountName: "tugantry-runtime", TerminationGracePeriodSeconds: &grace,
			SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: &nonRoot, RunAsUser: &uid, FSGroup: &fsGroup, SeccompProfile: seccomp},
			InitContainers:  append([]corev1.Container{k.dwsInitContainer(principal, optional, uid, runtimeImage), k.openAIAuthInitContainer(principal, optional, uid, runtimeImage)}, k.fileBrowserInitContainers(principal)...),
			Containers:      []corev1.Container{{Name: "pi-agent", Image: runtimeImage, ImagePullPolicy: corev1.PullIfNotPresent, WorkingDir: "/workspace", Ports: []corev1.ContainerPort{{Name: "bridge", ContainerPort: 8787}}, SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &allowEsc, ReadOnlyRootFilesystem: &ro, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}, Env: append(k.runtimeEnv(principal, optional, engine), restoreEnv...), VolumeMounts: []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}, {Name: "home", MountPath: "/home/tugantry"}, {Name: "tmp", MountPath: "/tmp"}, {Name: "git-author", MountPath: "/var/run/tugantry/git-author", ReadOnly: true}}, Resources: runtimeAgentResources(k.cfg.ResourceProfile), ReadinessProbe: runtimeReadinessProbe(), LivenessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromString("bridge")}}, InitialDelaySeconds: 10, PeriodSeconds: 10}}, k.fileBrowserContainer()},
			Volumes:         []corev1.Volume{{Name: "home", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}, {Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}, k.dwsAuthVolume(principal, optional), k.openAIAuthVolume(principal, optional), k.gitAuthorVolume(principal)},
		}},
		VolumeClaimTemplates: []corev1.PersistentVolumeClaim{workspaceClaim},
	}}
	_, err = k.client.AppsV1().StatefulSets(k.cfg.Namespace).Create(ctx, sts, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

func applyRuntimeSnapshot(claim *corev1.PersistentVolumeClaim, snapshot workspace.RuntimeVolumeSnapshot) {
	apiGroup := "snapshot.storage.k8s.io"
	claim.Spec.DataSource = &corev1.TypedLocalObjectReference{APIGroup: &apiGroup, Kind: "VolumeSnapshot", Name: snapshot.SnapshotName}
	if snapshot.RestoreSize > 10*1024*1024*1024 {
		claim.Spec.Resources.Requests[corev1.ResourceStorage] = *resource.NewQuantity(snapshot.RestoreSize, resource.BinarySI)
	}
}

func (k *Kubernetes) runtimeEnv(principal string, optional bool, engine string) []corev1.EnvVar {
	baseURL, models := k.effectiveSystemGateway()
	if k.cfg.RuntimeModelProxy {
		baseURL = k.backendServiceURL("/internal/v1/model-proxy")
	}
	bridgeSecretName := modelSecretName(principal)
	if k.cfg.PreprovisionedBridgeSecret && strings.TrimSpace(k.cfg.BridgeSecret) != "" {
		bridgeSecretName = strings.TrimSpace(k.cfg.BridgeSecret)
	}
	providerVar := corev1.EnvVar{Name: "TUGANTRY_MODEL_PROVIDER", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "provider", Optional: &optional}}}
	modelIDVar := corev1.EnvVar{Name: "TUGANTRY_MODEL_ID", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "model-id", Optional: &optional}}}
	if k.cfg.PreprovisionedBridgeSecret {
		providerVar = corev1.EnvVar{Name: "TUGANTRY_MODEL_PROVIDER", Value: k.systemProvider()}
		modelIDVar = corev1.EnvVar{Name: "TUGANTRY_MODEL_ID", Value: k.effectiveSystemDefaultModel()}
	}
	env := []corev1.EnvVar{
		{Name: "RESOURCE_KEY", Value: principal},
		{Name: "GIT_CONFIG_GLOBAL", Value: "/var/run/tugantry/git-author/config"},
		{Name: "TUGANTRY_GIT_AUTHOR_FILE", Value: "/var/run/tugantry/git-author/author.json"},
		{Name: "BRIDGE_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: bridgeSecretName}, Key: "bridge-runtime-token"}}},
		providerVar,
		modelIDVar,
		{Name: "TUGANTRY_LITELLM_BASE_URL", Value: baseURL},
		{Name: "TUGANTRY_LITELLM_MODELS", Value: strings.Join(models, ",")},
		{Name: "TUGANTRY_WORKSPACE_FS_AUTHORITATIVE", Value: "1"},
	}
	if k.cfg.RuntimeModelProxy {
		env = append(env, corev1.EnvVar{Name: "TUGANTRY_MODEL_PROXY_MODE", Value: "1"})
	} else if engine == "codex" {
		codexRef := &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "litellm-api-key"}
		if k.cfg.DirectSystemLLM {
			codexRef.Optional = &optional
		}
		env = append(env,
			corev1.EnvVar{Name: "TUGANTRY_LITELLM_CODEX_API_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: codexRef}},
		)
		if k.cfg.DirectSystemLLM {
			env = append(env,
				corev1.EnvVar{Name: "TUGANTRY_PLATFORM_LITELLM_API_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: k.cfg.ModelSecret}, Key: "litellm-api-key", Optional: &optional}}},
			)
		}
	} else {
		deepseekRef := &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: k.cfg.ModelSecret}, Key: "deepseek-api-key"}
		liteLLMRef := &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "litellm-api-key"}
		if k.cfg.DirectSystemLLM {
			deepseekRef.Optional = &optional
			liteLLMRef.Optional = &optional
		}
		env = append(env,
			corev1.EnvVar{Name: "TUGANTRY_MODEL_API_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "api-key", Optional: &optional}}},
			corev1.EnvVar{Name: "TUGANTRY_DEEPSEEK_API_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: deepseekRef}},
			corev1.EnvVar{Name: "TUGANTRY_LITELLM_API_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: liteLLMRef}},
		)
		if k.cfg.DirectSystemLLM {
			env = append(env,
				corev1.EnvVar{Name: "TUGANTRY_PLATFORM_MODEL_API_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: k.cfg.ModelSecret}, Key: "api-key", Optional: &optional}}},
				corev1.EnvVar{Name: "TUGANTRY_PLATFORM_LITELLM_API_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: k.cfg.ModelSecret}, Key: "litellm-api-key", Optional: &optional}}},
			)
		}
	}
	if k.cfg.OTelTracesEndpoint != "" {
		serviceName := "tugantry-pi-runtime"
		if engine == "codex" {
			serviceName = "tugantry-" + engine + "-runtime"
		}
		env = append(env,
			corev1.EnvVar{Name: "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", Value: k.cfg.OTelTracesEndpoint},
			corev1.EnvVar{Name: "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", Value: "http/protobuf"},
			corev1.EnvVar{Name: "OTEL_SERVICE_NAME", Value: serviceName},
			corev1.EnvVar{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: "deployment.environment.name=" + k.cfg.Environment},
		)
	}
	env = append(env, []corev1.EnvVar{
		{Name: "TUGANTRY_QICHACHA_URL", Value: k.backendServiceURL("/internal/v1/qichacha/execute")},
		{Name: "TUGANTRY_QICHACHA_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_QICHACHA_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "qichacha-runtime-token"}}},
		{Name: "TUGANTRY_GCX_URL", Value: k.backendServiceURL("/internal/v1/gcx/execute")},
		{Name: "TUGANTRY_GCX_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_GCX_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "gcx-runtime-token"}}},
		{Name: "TUGANTRY_ZHIHU_URL", Value: k.backendServiceURL("/internal/v1/zhihu/execute")},
		{Name: "TUGANTRY_ZHIHU_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_ZHIHU_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "zhihu-runtime-token"}}},
		{Name: "TUGANTRY_WECOM_URL", Value: k.backendServiceURL("/internal/v1/wecom/execute")},
		{Name: "TUGANTRY_WECOM_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_WECOM_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "wecom-runtime-token"}}},
		{Name: "TUGANTRY_DREAMINA_URL", Value: k.cfg.DreaminaBackendURL},
		{Name: "TUGANTRY_DREAMINA_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_DREAMINA_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "dreamina-runtime-token"}}},
		{Name: "TUGANTRY_NIUFLUX_CHAT_ENABLED", Value: strconv.FormatBool(k.cfg.NiuFluxChatEnabled)},
		{Name: "TUGANTRY_BROWSER_URL", Value: k.cfg.BrowserBackendURL},
		{Name: "TUGANTRY_BROWSER_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_BROWSER_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "browser-runtime-token"}}},
		{Name: "TUGANTRY_OCR_URL", Value: k.backendServiceURL("/internal/v1/ocr/recognize")},
		{Name: "TUGANTRY_OCR_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_OCR_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "ocr-runtime-token"}}},
		{Name: "TUGANTRY_MEDIA_URL", Value: k.backendServiceURL("/internal/v1/media/process")},
		{Name: "TUGANTRY_MEDIA_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_MEDIA_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "media-runtime-token"}}},
		{Name: "TUGANTRY_MARKITDOWN_URL", Value: k.backendServiceURL("/internal/v1/markitdown/convert")},
		{Name: "TUGANTRY_MARKITDOWN_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_MARKITDOWN_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "markitdown-runtime-token"}}},
		{Name: "TUGANTRY_MARKITDOWN_LOCAL_FALLBACK", Value: "1"},
		{Name: "TUGANTRY_CHART_URL", Value: k.backendServiceURL("/internal/v1/charts/render")},
		{Name: "TUGANTRY_CHART_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_CHART_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "chart-runtime-token"}}},
		{Name: "TUGANTRY_CHART_INLINE_FALLBACK", Value: "1"},
		{Name: "TUGANTRY_XHS_URL", Value: k.backendServiceURL("/internal/v1/xiaohongshu/execute")},
		{Name: "TUGANTRY_XHS_PRINCIPAL", Value: principal},
		{Name: "TUGANTRY_XHS_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "xiaohongshu-runtime-token"}}},
		{Name: "TUGANTRY_TASK_ADMIN_URL", Value: k.cfg.TaskAdminBackendURL},
		{Name: "TUGANTRY_TASK_ADMIN_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "task-admin-runtime-token"}}},
		{Name: "TUGANTRY_GITEA_GIT_URL", Value: k.cfg.GiteaGitURL},
		{Name: "TUGANTRY_SCM_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "scm-runtime-token"}}},
		{Name: "TUGANTRY_RUNTIME_ENGINE", Value: engine},
	}...)
	if k.cfg.Plugins != nil && k.cfg.Plugins.Count() > 0 {
		if manifest := k.cfg.Plugins.RuntimeEnvManifestJSON(64 * 1024); manifest != "" {
			env = append(env,
				corev1.EnvVar{Name: "TUGANTRY_PLUGINS", Value: manifest},
				corev1.EnvVar{Name: "TUGANTRY_PLUGIN_BACKEND_URL", Value: k.backendServiceURL("/internal/v1/plugins")},
				corev1.EnvVar{Name: "TUGANTRY_PLUGIN_PRINCIPAL", Value: principal},
				corev1.EnvVar{Name: "TUGANTRY_PLUGIN_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "plugins-runtime-token"}}},
			)
		}
	}
	if k.cfg.PreprovisionedBridgeSecret {
		empSecret := modelSecretName(principal)
		for i := range env {
			if env[i].ValueFrom != nil && env[i].ValueFrom.SecretKeyRef != nil && env[i].ValueFrom.SecretKeyRef.Name == empSecret && env[i].Name != "BRIDGE_TOKEN" {
				env[i].ValueFrom.SecretKeyRef.Optional = &optional
			}
		}
	}
	return env
}

var employeeRuntimeTokenKeys = []string{
	"dreamina-runtime-token",
	"browser-runtime-token",
	"ocr-runtime-token",
	"media-runtime-token",
	"markitdown-runtime-token",
	"chart-runtime-token",
	"xiaohongshu-runtime-token",
	"qichacha-runtime-token",
	"gcx-runtime-token",
	"zhihu-runtime-token",
	"wecom-runtime-token",
	"scm-runtime-token",
	"task-admin-runtime-token",
	"plugins-runtime-token",
}

func (k *Kubernetes) ensureRuntimeTokens(ctx context.Context, principal string) error {
	secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
	name := modelSecretName(principal)
	secret, err := secrets.Get(ctx, name, metav1.GetOptions{})
	create := apierrors.IsNotFound(err)
	if create {
		secret = &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name: name,
				Labels: map[string]string{
					"app.kubernetes.io/name":       "pi-runtime-model",
					"app.kubernetes.io/part-of":    "tugantry",
					"app.kubernetes.io/managed-by": "tugantry",
					ownerLabel:                     principal,
				},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				"provider": []byte(k.systemProvider()),
				"model-id": []byte(k.effectiveSystemDefaultModel()),
			},
		}
	} else if err != nil {
		return err
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	changed := false
	bridgeToken := k.employeeBridgeToken(runtimeName(principal))
	if string(secret.Data["bridge-runtime-token"]) != bridgeToken {
		secret.Data["bridge-runtime-token"] = []byte(bridgeToken)
		changed = true
	}
	for _, key := range employeeRuntimeTokenKeys {
		if len(secret.Data[key]) >= 32 {
			continue
		}
		token := make([]byte, 32)
		if _, err = rand.Read(token); err != nil {
			return err
		}
		secret.Data[key] = []byte(base64.RawURLEncoding.EncodeToString(token))
		changed = true
	}
	if create {
		_, err = secrets.Create(ctx, secret, metav1.CreateOptions{})
		return err
	}
	if !changed {
		return nil
	}
	_, err = secrets.Update(ctx, secret, metav1.UpdateOptions{})
	return err
}

func (k *Kubernetes) ensureDreaminaRuntimeToken(ctx context.Context, principal string) error {
	return k.ensureRuntimeTokens(ctx, principal)
}

func (k *Kubernetes) AuthenticateDreaminaRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "dreamina-runtime-token")
}

func (k *Kubernetes) AuthenticateOCRRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "ocr-runtime-token")
}

func (k *Kubernetes) AuthenticateMediaRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "media-runtime-token")
}

func (k *Kubernetes) AuthenticateMarkItDownRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "markitdown-runtime-token")
}

func (k *Kubernetes) AuthenticateChartRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "chart-runtime-token")
}

func (k *Kubernetes) dwsInitContainer(principal string, optional bool, uid int64, runtimeImage string) corev1.Container {
	ro, allowEsc := true, false
	return corev1.Container{
		Name: "restore-dingtalk-auth", Image: runtimeImage, ImagePullPolicy: corev1.PullIfNotPresent,
		Command: []string{"/opt/tugantry/runtime/init-dws-auth.sh"}, WorkingDir: "/tmp",
		Env:             []corev1.EnvVar{{Name: "TUGANTRY_MODEL_PROVIDER", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: modelSecretName(principal)}, Key: "provider", Optional: &optional}}}},
		SecurityContext: &corev1.SecurityContext{RunAsNonRoot: boolptr(true), RunAsUser: &uid, AllowPrivilegeEscalation: &allowEsc, ReadOnlyRootFilesystem: &ro, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
		VolumeMounts:    []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}, {Name: "home", MountPath: "/home/tugantry"}, {Name: "tmp", MountPath: "/tmp"}, {Name: "dws-auth", MountPath: "/var/run/secrets/tugantry/dws", ReadOnly: true}},
		Resources:       corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("32Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("128Mi")}},
	}
}

func (k *Kubernetes) openAIAuthInitContainer(principal string, optional bool, uid int64, runtimeImage string) corev1.Container {
	ro, allowEsc := true, false
	return corev1.Container{
		Name: "restore-openai-auth", Image: runtimeImage, ImagePullPolicy: corev1.PullIfNotPresent,
		Command: []string{"/bin/sh", "-c"}, Args: []string{"set -eu\nhome=/home/tugantry/.codex-openai-tugantry\nmkdir -p \"$home\"\nif [ -s /var/run/secrets/tugantry/openai/auth-bundle ]; then base64 -d /var/run/secrets/tugantry/openai/auth-bundle > \"$home/auth.json\"; chmod 600 \"$home/auth.json\"; fi\n"},
		SecurityContext: &corev1.SecurityContext{RunAsNonRoot: boolptr(true), RunAsUser: &uid, AllowPrivilegeEscalation: &allowEsc, ReadOnlyRootFilesystem: &ro, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
		VolumeMounts:    []corev1.VolumeMount{{Name: "home", MountPath: "/home/tugantry"}, {Name: "openai-auth", MountPath: "/var/run/secrets/tugantry/openai", ReadOnly: true}},
		Resources:       corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("5m"), corev1.ResourceMemory: resource.MustParse("16Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")}},
	}
}

func (k *Kubernetes) fileBrowserInitContainers(principal string) []corev1.Container {
	allowEsc, ro := false, true
	security := &corev1.SecurityContext{AllowPrivilegeEscalation: &allowEsc, ReadOnlyRootFilesystem: &ro, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}
	resources := corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("5m"), corev1.ResourceMemory: resource.MustParse("16Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")}}
	databaseMount := []corev1.VolumeMount{{Name: "workspace", MountPath: "/database", SubPath: ".tugantry/filebrowser"}}
	configure := "/bin/filebrowser config set --database /database/filebrowser.db --auth.method proxy --auth.header X-TuGantry-User --baseURL /api/v1/files --branding.name 'TuGantry Files' --branding.disableExternal --disableExec --locale zh-cn --perm.admin=false --perm.execute=false --perm.create=true --perm.rename=true --perm.modify=true --perm.delete=true --perm.share=false --perm.download=false --hideDotfiles=true\nif /bin/filebrowser users find \"$TUGANTRY_FILE_BROWSER_USER\" --database /database/filebrowser.db >/dev/null 2>&1; then\n  /bin/filebrowser users update \"$TUGANTRY_FILE_BROWSER_USER\" --database /database/filebrowser.db --perm.download=false\nfi\nif /bin/filebrowser users find \"$TUGANTRY_FILE_BROWSER_PREVIEW_USER\" --database /database/filebrowser.db >/dev/null 2>&1; then\n  /bin/filebrowser users update \"$TUGANTRY_FILE_BROWSER_PREVIEW_USER\" --database /database/filebrowser.db --scope . --lockPassword=true --perm.admin=false --perm.execute=false --perm.create=false --perm.rename=false --perm.modify=false --perm.delete=false --perm.share=false --perm.download=true\nelse\n  /bin/filebrowser users add \"$TUGANTRY_FILE_BROWSER_PREVIEW_USER\" \"$TUGANTRY_FILE_BROWSER_PREVIEW_USER\" --database /database/filebrowser.db --scope . --lockPassword=true --perm.admin=false --perm.execute=false --perm.create=false --perm.rename=false --perm.modify=false --perm.delete=false --perm.share=false --perm.download=true\nfi"
	return []corev1.Container{
		{Name: "initialize-file-browser", Image: k.cfg.FileBrowserImage, Command: []string{"/bin/sh", "-c"}, Args: []string{"set -eu\nif [ ! -f /database/filebrowser.db ]; then /bin/filebrowser config init --database /database/filebrowser.db; fi\n" + configure}, Env: []corev1.EnvVar{{Name: "TUGANTRY_FILE_BROWSER_USER", Value: principal}, {Name: "TUGANTRY_FILE_BROWSER_PREVIEW_USER", Value: "tugantry-preview-reader"}}, SecurityContext: security, VolumeMounts: databaseMount, Resources: resources},
	}
}

func (k *Kubernetes) fileBrowserContainer() corev1.Container {
	allowEsc, ro := false, true
	return corev1.Container{Name: "file-browser", Image: k.cfg.FileBrowserImage, Command: []string{"/bin/filebrowser"}, Args: []string{"--database", "/database/filebrowser.db", "--root", "/srv/projects/.tugantry-browser", "--address", "0.0.0.0", "--port", "8081", "--baseURL", "/api/v1/files", "--followExternalSymlinks"}, Ports: []corev1.ContainerPort{{Name: "files", ContainerPort: 8081}}, SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &allowEsc, ReadOnlyRootFilesystem: &ro, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}, VolumeMounts: []corev1.VolumeMount{{Name: "workspace", MountPath: "/srv/projects", SubPath: "projects"}, {Name: "workspace", MountPath: "/database", SubPath: ".tugantry/filebrowser"}}, Resources: runtimeFileBrowserResources(k.cfg.ResourceProfile), ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/api/v1/files/health", Port: intstr.FromString("files")}}, PeriodSeconds: 1}}
}

func runtimeAgentResources(profile string) corev1.ResourceRequirements {
	if profile == "compact" {
		return corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("256Mi")},
			Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("900m"), corev1.ResourceMemory: resource.MustParse("1Gi")},
		}
	}
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("175m"), corev1.ResourceMemory: resource.MustParse("512Mi")},
		Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1750m"), corev1.ResourceMemory: resource.MustParse("2Gi")},
	}
}

func runtimeFileBrowserResources(profile string) corev1.ResourceRequirements {
	if profile == "compact" {
		return corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("32Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("256Mi")}}
	}
	return corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("25m"), corev1.ResourceMemory: resource.MustParse("32Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("256Mi")}}
}

func runtimeReadinessProbe() *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler:  corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/readyz", Port: intstr.FromString("bridge")}},
		PeriodSeconds: 1,
	}
}

func (k *Kubernetes) dwsAuthVolume(principal string, optional bool) corev1.Volume {
	return corev1.Volume{Name: "dws-auth", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: modelSecretName(principal), Optional: &optional, Items: []corev1.KeyToPath{{Key: "dws-auth-bundle", Path: "auth-bundle", Mode: intptr(0400)}}}}}
}

func (k *Kubernetes) openAIAuthVolume(principal string, optional bool) corev1.Volume {
	return corev1.Volume{Name: "openai-auth", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: modelSecretName(principal), Optional: &optional, Items: []corev1.KeyToPath{{Key: "codex-openai-auth-bundle", Path: "auth-bundle", Mode: intptr(0400)}}}}}
}

func upsertVolume(volumes []corev1.Volume, volume corev1.Volume) []corev1.Volume {
	for i := range volumes {
		if volumes[i].Name == volume.Name {
			volumes[i] = volume
			return volumes
		}
	}
	return append(volumes, volume)
}

func removeVolume(volumes []corev1.Volume, name string) []corev1.Volume {
	result := volumes[:0]
	for _, volume := range volumes {
		if volume.Name != name {
			result = append(result, volume)
		}
	}
	return result
}

func upsertContainer(containers []corev1.Container, container corev1.Container) []corev1.Container {
	for i := range containers {
		if containers[i].Name == container.Name {
			containers[i] = container
			return containers
		}
	}
	return append(containers, container)
}

func upsertServicePort(ports []corev1.ServicePort, port corev1.ServicePort) []corev1.ServicePort {
	for i := range ports {
		if ports[i].Name == port.Name {
			ports[i] = port
			return ports
		}
	}
	return append(ports, port)
}

func hasServicePort(ports []corev1.ServicePort, expected corev1.ServicePort) bool {
	for _, port := range ports {
		if port.Name == expected.Name {
			return port.Port == expected.Port && port.TargetPort == expected.TargetPort
		}
	}
	return false
}

func uidForRuntime() int64      { return 10001 }
func boolptr(value bool) *bool  { return &value }
func intptr(value int32) *int32 { return &value }

func applyRuntimeNodePreference(template *corev1.PodTemplateSpec, node string) {
	if node == "" {
		return
	}
	if template.Annotations == nil {
		template.Annotations = map[string]string{}
	}
	previous := template.Annotations[runtimePreferredNodeAnnotation]
	affinity := template.Spec.Affinity.DeepCopy()
	if affinity == nil {
		affinity = &corev1.Affinity{}
	}
	if affinity.NodeAffinity == nil {
		affinity.NodeAffinity = &corev1.NodeAffinity{}
	}
	preferred := affinity.NodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution
	filtered := make([]corev1.PreferredSchedulingTerm, 0, len(preferred)+1)
	for _, term := range preferred {
		if previous != "" && runtimeNodePreferenceMatches(term, previous) {
			continue
		}
		filtered = append(filtered, term)
	}
	filtered = append(filtered, runtimeNodePreference(node))
	affinity.NodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution = filtered
	template.Spec.Affinity = affinity
	template.Annotations[runtimePreferredNodeAnnotation] = node
}

func runtimeNodePreference(node string) corev1.PreferredSchedulingTerm {
	return corev1.PreferredSchedulingTerm{
		Weight: 100,
		Preference: corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{{
			Key:      corev1.LabelHostname,
			Operator: corev1.NodeSelectorOpIn,
			Values:   []string{node},
		}}},
	}
}

func runtimeNodePreferenceMatches(term corev1.PreferredSchedulingTerm, node string) bool {
	if term.Weight != 100 || len(term.Preference.MatchExpressions) != 1 || len(term.Preference.MatchFields) != 0 {
		return false
	}
	expression := term.Preference.MatchExpressions[0]
	return expression.Key == corev1.LabelHostname &&
		expression.Operator == corev1.NodeSelectorOpIn &&
		len(expression.Values) == 1 &&
		expression.Values[0] == node
}

func (k *Kubernetes) rememberRuntimeNode(ctx context.Context, name string) error {
	pod, err := k.client.CoreV1().Pods(k.cfg.Namespace).Get(ctx, name+"-0", metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	node := pod.Spec.NodeName
	if node == "" {
		return nil
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		sts, getErr := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
		if getErr != nil {
			return getErr
		}
		if sts.Annotations == nil {
			sts.Annotations = map[string]string{}
		}
		if sts.Annotations[runtimeLastNodeAnnotation] == node {
			return nil
		}
		sts.Annotations[runtimeLastNodeAnnotation] = node
		_, updateErr := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Update(ctx, sts, metav1.UpdateOptions{})
		return updateErr
	})
}

type runtimeStopMutation func(context.Context) error

func (k *Kubernetes) stopIdleRuntime(ctx context.Context, name, principal, trigger string, beforeStop runtimeStopMutation) error {
	unlock, err := k.acquireControlLock(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	return k.stopIdleRuntimeLocked(ctx, name, principal, trigger, beforeStop)
}

func (k *Kubernetes) stopIdleRuntimeLocked(ctx context.Context, name, principal, trigger string, beforeStop runtimeStopMutation) (resultErr error) {
	active, err := k.hasActivity(ctx, name)
	if err != nil {
		return err
	}
	if active {
		return ErrRuntimeBusy
	}
	sts, err := k.getRuntimeStatefulSet(ctx, name)
	if apierrors.IsNotFound(err) {
		if beforeStop != nil {
			return beforeStop(ctx)
		}
		return nil
	}
	if err != nil {
		return err
	}
	owner := sts.Labels[ownerLabel]
	if principal != "" && owner != "" && principal != owner {
		return errors.New("runtime owner does not match")
	}
	if principal == "" {
		principal = owner
	}
	replicas := int32(0)
	if sts.Spec.Replicas != nil {
		replicas = *sts.Spec.Replicas
	}
	if replicas > 0 && principal == "" {
		return errors.New("runtime owner is missing")
	}
	if replicas > 0 {
		expectedImage, imageErr := k.appliedRuntimeImage(sts)
		if imageErr != nil {
			return imageErr
		}
		_, ready, statusErr := k.targetRuntimePodStatus(ctx, principal, expectedImage)
		if statusErr != nil {
			return statusErr
		}
		pendingRestore := false
		if ready && runtimeTemplateRequiresRestore(sts) {
			state, probeErr := k.probeRuntimeEngine(ctx, name)
			if probeErr != nil {
				return probeErr
			}
			if state.Active > 0 || state.Queued > 0 {
				return ErrRuntimeBusy
			}
			pendingRestore = state.RestoreProtocolVersion == 1 && state.RestoreRequired && !state.RestoreActivated
		}
		// A closed restore gate has accepted no authorization changes. Its HOME
		// came from the existing Secret; calling snapshot endpoints here would
		// either deadlock recovery or open the unverified navigation database.
		if ready && !pendingRestore {
			snapshot := func(snapshotCtx context.Context, snapshotPrincipal string) (bridgeDingTalkAuthSettings, error) {
				return k.dingTalkSnapshot(snapshotCtx, name, snapshotPrincipal)
			}
			if _, syncErr := k.syncDingTalkBundle(ctx, principal, trigger, snapshot); syncErr != nil {
				return fmt.Errorf("sync DingTalk authorization before Runtime stop: %w", syncErr)
			}
			if statefulSetEngine(sts) == "codex" {
				status, snapshotErr := k.runtimeBridge(name).SnapshotOpenAIAuthorization(ctx, principal)
				if snapshotErr == nil && status.State == "authorized" && status.Bundle != "" {
					if _, persistErr := k.persistOpenAIAuthBundle(ctx, principal, status.Bundle); persistErr != nil {
						slog.WarnContext(ctx, "OpenAI authorization snapshot before Runtime stop failed", "resource_key", principal)
					}
				}
			}
		}
	}
	active, err = k.hasActivity(ctx, name)
	if err != nil {
		return err
	}
	if active {
		return ErrRuntimeBusy
	}
	if beforeStop != nil {
		if err = beforeStop(ctx); err != nil {
			return err
		}
	}
	if replicas == 0 {
		return nil
	}
	if err = k.rememberRuntimeNode(ctx, name); err != nil {
		return fmt.Errorf("remember runtime node: %w", err)
	}
	return k.scaleReplicas(ctx, name, 0)
}

func (k *Kubernetes) scaleReplicas(ctx context.Context, name string, replicas int32) error {
	if replicas == 0 {
		k.mu.Lock()
		delete(k.syncedPluginHashes, name)
		k.mu.Unlock()
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		s, err := k.client.AppsV1().StatefulSets(k.cfg.Namespace).GetScale(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if s.Spec.Replicas == replicas {
			return nil
		}
		s.Spec.Replicas = replicas
		_, err = k.client.AppsV1().StatefulSets(k.cfg.Namespace).UpdateScale(ctx, name, s, metav1.UpdateOptions{})
		return err
	})
}
func (k *Kubernetes) reapLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		k.reap()
	}
}
func (k *Kubernetes) reap() {
	k.reapBrowsers()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	sets, err := k.client.AppsV1().StatefulSets(k.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/managed-by=tugantry,app.kubernetes.io/name=pi-runtime"})
	cancel()
	if err == nil && k.coordinator != nil {
		for _, set := range sets.Items {
			if set.Spec.Replicas == nil || *set.Spec.Replicas == 0 {
				continue
			}
			checkCtx, checkCancel := context.WithTimeout(context.Background(), 15*time.Second)
			idle, checkErr := k.coordinator.RuntimeIsIdle(checkCtx, set.Name, k.cfg.Idle)
			if checkErr == nil && idle {
				unlock, lockErr := k.acquireControlLock(checkCtx, set.Name)
				if lockErr == nil {
					stillIdle, idleErr := k.coordinator.RuntimeIsIdle(checkCtx, set.Name, k.cfg.Idle)
					if idleErr == nil && stillIdle {
						_ = k.stopIdleRuntimeLocked(checkCtx, set.Name, set.Labels[ownerLabel], "idle_reap", nil)
					}
					unlock()
				}
			}
			checkCancel()
		}
		return
	}
	if err == nil {
		k.mu.Lock()
		for _, set := range sets.Items {
			if set.Spec.Replicas != nil && *set.Spec.Replicas > 0 {
				if _, tracked := k.last[set.Name]; !tracked {
					k.last[set.Name] = time.Now()
				}
			}
		}
		k.mu.Unlock()
	}
	k.mu.Lock()
	var names []string
	for name, last := range k.last {
		if k.active[name] == 0 && time.Since(last) >= k.cfg.Idle {
			names = append(names, name)
		}
	}
	k.mu.Unlock()
	for _, name := range names {
		lock := k.lock(name)
		lockCtx, cancelLock := context.WithTimeout(context.Background(), 15*time.Second)
		if err := lock.LockContext(lockCtx); err != nil {
			cancelLock()
			continue
		}
		k.mu.Lock()
		safe := k.active[name] == 0 && time.Since(k.last[name]) >= k.cfg.Idle
		k.mu.Unlock()
		if safe {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := k.stopIdleRuntimeLocked(ctx, name, "", "idle_reap", nil)
			cancel()
			if err == nil {
				k.mu.Lock()
				delete(k.last, name)
				k.mu.Unlock()
			}
		}
		lock.Unlock()
		cancelLock()
	}
}
func runtimeName(principal string) string {
	sum := sha256.Sum256([]byte(principal))
	return "pi-" + hex.EncodeToString(sum[:10])
}
func runtimePodSelector(principal string) string {
	return ownerLabel + "=" + principal + "," + appNameLabel + "=" + runtimeAppName
}
func modelSecretName(principal string) string   { return runtimeName(principal) + "-model" }
func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func strptr(s string) *string { return &s }

var _ Agent = (*Kubernetes)(nil)
var _ RuntimeRequestGate = (*Kubernetes)(nil)
var _ SystemLLMConfigurer = (*Kubernetes)(nil)
var _ workspace.Navigator = (*Kubernetes)(nil)
var _ workspace.NavigationMigrator = (*Kubernetes)(nil)

func (k *Kubernetes) backendServiceURL(path string) string {
	svc := strings.TrimSpace(k.cfg.BackendServiceName)
	if svc == "" {
		svc = "tugantry-backend"
	}
	return "http://" + svc + "." + k.cfg.Namespace + ".svc:8080" + path
}

func (k *Kubernetes) systemProvider() string {
	k.mu.Lock()
	sys := k.systemLLM
	k.mu.Unlock()
	if sys != nil && strings.TrimSpace(sys.Provider) != "" {
		return strings.TrimSpace(sys.Provider)
	}
	if p := strings.TrimSpace(k.cfg.LLMProvider); p != "" {
		return p
	}
	return "deepseek"
}

func (k *Kubernetes) effectiveSystemDefaultModel() string {
	k.mu.Lock()
	sys := k.systemLLM
	k.mu.Unlock()
	if sys != nil && strings.TrimSpace(sys.ModelID) != "" {
		return strings.TrimSpace(sys.ModelID)
	}
	return k.companyDefaultModel()
}

func (k *Kubernetes) effectiveSystemGateway() (string, []string) {
	k.mu.Lock()
	sys := k.systemLLM
	k.mu.Unlock()
	baseURL := k.cfg.LiteLLMBaseURL
	models := k.cfg.LiteLLMModels
	if sys != nil {
		if b := strings.TrimSpace(sys.BaseURL); b != "" {
			baseURL = b
		}
		if len(sys.Models) > 0 {
			models = sys.Models
		}
	}
	return baseURL, models
}

// ConfigureSystemLLM stores system LLM defaults for newly provisioned Kubernetes Pods and syncs direct platform keys when not using LiteLLM virtual keys.
func (k *Kubernetes) ConfigureSystemLLM(ctx context.Context, cfg SystemLLMConfig) error {
	copied := cfg
	copied.Models = append([]string(nil), cfg.Models...)
	k.mu.Lock()
	k.systemLLM = &copied
	k.mu.Unlock()
	if !k.cfg.DirectSystemLLM || k.cfg.RuntimeModelProxy || k.client == nil {
		return nil
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil
	}
	secretName := k.cfg.ModelSecret
	if secretName == "" {
		secretName = "tugantry-model-secrets"
	}
	secrets := k.client.CoreV1().Secrets(k.cfg.Namespace)
	existing, err := secrets.Get(ctx, secretName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		data := map[string][]byte{"api-key": []byte(apiKey)}
		if strings.EqualFold(strings.TrimSpace(cfg.Provider), "deepseek") {
			data["deepseek-api-key"] = []byte(apiKey)
		} else if strings.EqualFold(strings.TrimSpace(cfg.Provider), "litellm") {
			data["litellm-api-key"] = []byte(apiKey)
		}
		_, createErr := secrets.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: secretName},
			Type:       corev1.SecretTypeOpaque,
			Data:       data,
		}, metav1.CreateOptions{})
		return createErr
	}
	if err != nil {
		return err
	}
	updated := existing.DeepCopy()
	if updated.Data == nil {
		updated.Data = map[string][]byte{}
	}
	changed := string(updated.Data["api-key"]) != apiKey
	updated.Data["api-key"] = []byte(apiKey)
	if strings.EqualFold(strings.TrimSpace(cfg.Provider), "deepseek") {
		if string(updated.Data["deepseek-api-key"]) != apiKey {
			changed = true
		}
		updated.Data["deepseek-api-key"] = []byte(apiKey)
	} else if strings.EqualFold(strings.TrimSpace(cfg.Provider), "litellm") {
		if string(updated.Data["litellm-api-key"]) != apiKey {
			changed = true
		}
		updated.Data["litellm-api-key"] = []byte(apiKey)
	}
	if _, err = secrets.Update(ctx, updated, metav1.UpdateOptions{}); err != nil {
		return err
	}
	if changed {
		pods, listErr := k.client.CoreV1().Pods(k.cfg.Namespace).List(ctx, metav1.ListOptions{
			LabelSelector: appNameLabel + "=" + runtimeAppName,
		})
		if listErr != nil {
			return fmt.Errorf("list runtime pods after system llm update: %w", listErr)
		}
		for i := range pods.Items {
			delErr := k.client.CoreV1().Pods(k.cfg.Namespace).Delete(ctx, pods.Items[i].Name, metav1.DeleteOptions{})
			if delErr != nil && !apierrors.IsNotFound(delErr) {
				return fmt.Errorf("restart runtime pod %s after system llm update: %w", pods.Items[i].Name, delErr)
			}
		}
	}
	return nil
}

// EmployeeBridgeToken returns the domain-separated runtime bridge token derived
// for principal's runtime StatefulSet name.
func EmployeeBridgeToken(rootBridgeToken, principal string) string {
	return deriveEmployeeBridgeToken(rootBridgeToken, runtimeName(principal))
}

// The platform root key never enters an employee Pod by default. When
// PreprovisionedBridgeSecret is enabled (zero per-user Secrets RBAC mode),
// runtime pods share the pre-provisioned BridgeSecret token validated alongside
// backend session & proxy controls.
func (k *Kubernetes) employeeBridgeToken(name string) string {
	if k.cfg.PreprovisionedBridgeSecret {
		return k.cfg.BridgeToken
	}
	return deriveEmployeeBridgeToken(k.cfg.BridgeToken, name)
}

func deriveEmployeeBridgeToken(rootBridgeToken, name string) string {
	if rootBridgeToken == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(rootBridgeToken))
	mac.Write([]byte("tugantry/runtime-bridge/v1\x00" + name))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (k *Kubernetes) AuthenticateTaskAdminRuntime(ctx context.Context, principal, token string) bool {
	return k.authenticateEmployeeRuntimeToken(ctx, principal, token, "task-admin-runtime-token")
}

// ObserveTaskRun only reads the current Pod journal. It must never restore PVC,
// switch engines, extend activity or start an idle runtime to send a notification.
func (k *Kubernetes) ObserveTaskRun(ctx context.Context, principal string, task TaskRef, emit func(Event) error) error {
	return k.runtimeBridge(runtimeName(principal)).ObserveTaskRun(ctx, principal, task, emit)
}

func (k *Kubernetes) ResolveNotificationTask(ctx context.Context, principal, taskID string) (workspace.Task, error) {
	return k.runtimeBridge(runtimeName(principal)).ResolveNotificationTask(ctx, principal, taskID)
}

func (k *Kubernetes) ResolveNotificationProjectName(ctx context.Context, principal, projectID string) (string, error) {
	return k.runtimeBridge(runtimeName(principal)).ResolveNotificationProjectName(ctx, principal, projectID)
}

func (k *Kubernetes) ExtendRuntimeActivity(ctx context.Context, principal string, ttl time.Duration) error {
	if strings.TrimSpace(principal) == "" || ttl <= 0 {
		return nil
	}
	if ttl > 35*time.Minute {
		ttl = 35 * time.Minute
	}
	name := runtimeName(principal)
	k.mu.Lock()
	if until := time.Now().Add(ttl); k.last[name].Before(until) {
		k.last[name] = until
	}
	k.mu.Unlock()
	if k.coordinator == nil {
		return nil
	}
	_, err := k.coordinator.BeginRuntimeActivity(ctx, name, ttl)
	return err
}
