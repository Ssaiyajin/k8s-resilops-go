package controller

import (
	"context"
	"fmt"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Ssaiyajin/k8s-resilops-go/internal/resilops"
)

// PodReconciler evaluates opted-in pods and triggers rollouts for their
// owning Deployments when the observed restart threshold is met.
type PodReconciler struct {
	client.Client
	Reader   client.Reader
	Config   resilops.Config
	DryRun   bool
	Store    StateStore
	Recorder record.EventRecorder

	mu       sync.Mutex
	loaded   bool
	state    resilops.ControllerState
	reported map[string]string
}

// NewPodReconciler creates a pod reconciler with the supplied policy.
func NewPodReconciler(c client.Client, cfg resilops.Config, dryRun bool) *PodReconciler {
	ruleEvaluations.WithLabelValues("ignore")
	for namespace := range cfg.TargetNamespaces {
		deploymentsRestarted.WithLabelValues(namespace)
	}
	updateCooldownMetricState(nil, cfg.Cooldown)
	return &PodReconciler{
		Client:   c,
		Config:   cfg,
		DryRun:   dryRun,
		state:    resilops.EmptyState(),
		reported: map[string]string{},
	}
}

// SetupWithManager registers pod events with the controller manager.
func (r *PodReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).For(&corev1.Pod{}).Complete(r)
}

func (r *PodReconciler) restoreState(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loaded {
		return nil
	}
	if r.Store == nil {
		r.loaded = true
		return nil
	}

	saved, err := r.Store.Load(ctx, time.Now())
	if err != nil {
		controllerErrors.WithLabelValues("load_state").Inc()
		ruleEvaluations.WithLabelValues("state_error").Inc()
		ctrl.LoggerFrom(ctx).Error(err, "could not load controller state; will retry on the next pod event")
		return fmt.Errorf("load controller state: %w", err)
	}
	r.state = saved
	r.loaded = true
	r.updateCooldownGaugeLocked()
	ctrl.LoggerFrom(ctx).Info(
		"restored controller state",
		"cooldownOwners", len(saved.Cooldowns),
		"restartObservations", len(saved.RestartObservations),
	)
	return nil
}

func (r *PodReconciler) snapshotState(now time.Time) resilops.ControllerState {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state = resilops.PruneControllerState(r.state, now, r.Config.Cooldown, r.Config.RestartWindow)
	r.updateCooldownGaugeLocked()
	return cloneState(r.state)
}

func (r *PodReconciler) persistState(ctx context.Context, now time.Time) {
	if r.Store == nil {
		return
	}
	if err := r.Store.Save(ctx, r.snapshotState(now)); err != nil {
		controllerErrors.WithLabelValues("save_state").Inc()
		ctrl.LoggerFrom(ctx).Error(err, "could not save controller state")
	}
}

func (r *PodReconciler) updateCooldownGaugeLocked() {
	updateCooldownMetricState(r.state.Cooldowns, r.Config.Cooldown)
}

func cloneState(state resilops.ControllerState) resilops.ControllerState {
	cloned := resilops.EmptyState()
	for uid, timestamp := range state.Cooldowns {
		cloned.Cooldowns[uid] = timestamp
	}
	for key, record := range state.RestartObservations {
		record.Timestamps = append([]time.Time(nil), record.Timestamps...)
		cloned.RestartObservations[key] = record
	}
	return cloned
}

func (r *PodReconciler) isInScope(pod *corev1.Pod) bool {
	return r.Config.TargetNamespaces[pod.Namespace] &&
		!r.Config.IgnoredNamespaces[pod.Namespace] &&
		pod.DeletionTimestamp == nil &&
		resilops.IsOptedIn(pod.Annotations)
}

func (r *PodReconciler) recordStuck(ctx context.Context, pod *corev1.Pod, decision resilops.Decision) {
	ruleEvaluations.WithLabelValues("report").Inc()
	key := client.ObjectKeyFromObject(pod).String()
	uid := string(pod.UID)
	r.mu.Lock()
	alreadyReported := r.reported[key] == uid
	r.reported[key] = uid
	r.mu.Unlock()
	if alreadyReported {
		return
	}

	podsStuckReported.WithLabelValues(decision.Reason).Inc()
	message := fmt.Sprintf(
		"Container %s is stuck with %s; a Deployment restart would not fix the image or configuration",
		decision.Container,
		decision.Reason,
	)
	ctrl.LoggerFrom(ctx).Info("pod is stuck", "pod", client.ObjectKeyFromObject(pod), "message", message)
	if r.Recorder != nil {
		r.Recorder.Event(pod, corev1.EventTypeWarning, "PodStuck", message)
	}
}

func (r *PodReconciler) resolveDeployment(ctx context.Context, pod *corev1.Pod) (*appsv1.Deployment, error) {
	reader := r.Reader
	if reader == nil {
		reader = r.Client
	}
	podOwner := resilops.ControllerOwner(pod)
	if podOwner == nil || podOwner.Kind != "ReplicaSet" {
		return nil, nil
	}
	if podOwner.APIVersion != "" && podOwner.APIVersion != "apps/v1" {
		return nil, nil
	}

	var replicaSet appsv1.ReplicaSet
	if err := reader.Get(ctx, client.ObjectKey{Namespace: pod.Namespace, Name: podOwner.Name}, &replicaSet); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if replicaSet.UID != podOwner.UID {
		return nil, nil
	}

	replicaSetOwner := controllerOwnerReference(replicaSet.OwnerReferences)
	if replicaSetOwner == nil || replicaSetOwner.Kind != "Deployment" ||
		(replicaSetOwner.APIVersion != "" && replicaSetOwner.APIVersion != "apps/v1") {
		return nil, nil
	}

	var deployment appsv1.Deployment
	if err := reader.Get(ctx, client.ObjectKey{Namespace: pod.Namespace, Name: replicaSetOwner.Name}, &deployment); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if deployment.UID != replicaSetOwner.UID ||
		!resilops.IsOptedIn(deployment.Spec.Template.Annotations) {
		return nil, nil
	}
	return &deployment, nil
}

func controllerOwnerReference(references []metav1.OwnerReference) *metav1.OwnerReference {
	if len(references) == 0 {
		return nil
	}
	for i := range references {
		if references[i].Controller != nil && *references[i].Controller {
			return &references[i]
		}
	}
	return nil
}

// Reconcile evaluates a pod and may trigger a rollout of its owning Deployment.
func (r *PodReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	var pod corev1.Pod
	if err := r.Get(ctx, req.NamespacedName, &pod); err != nil {
		if apierrors.IsNotFound(err) {
			r.clearReported(req.NamespacedName.String())
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !r.isInScope(&pod) {
		r.clearReported(req.NamespacedName.String())
		ruleEvaluations.WithLabelValues("ignore").Inc()
		return ctrl.Result{}, nil
	}
	if err := r.restoreState(ctx); err != nil {
		return ctrl.Result{}, err
	}

	now := time.Now()
	podKey := string(pod.UID)
	if podKey == "" {
		podKey = pod.Namespace + "/" + pod.Name
	}
	r.mu.Lock()
	recentRestarts, changed := resilops.ObserveRestarts(
		&r.state,
		podKey,
		pod.Status.ContainerStatuses,
		now,
		r.Config.RestartWindow,
		r.Config.RestartThreshold,
	)
	r.mu.Unlock()
	if changed {
		r.persistState(ctx, now)
	}

	decision := resilops.Decide(&pod, r.Config, recentRestarts)
	if decision.Action != resilops.ActionReport {
		r.clearReported(req.NamespacedName.String())
	}
	switch decision.Action {
	case resilops.ActionIgnore:
		ruleEvaluations.WithLabelValues("ignore").Inc()
		return ctrl.Result{}, nil
	case resilops.ActionSkip:
		ruleEvaluations.WithLabelValues("skip").Inc()
		log.Info("skipping crash-looping pod", "pod", req.NamespacedName, "reason", decision.Reason)
		return ctrl.Result{}, nil
	case resilops.ActionReport:
		r.recordStuck(ctx, &pod, decision)
		return ctrl.Result{}, nil
	case resilops.ActionRestart:
		return r.restartDeployment(ctx, &pod, decision, now)
	default:
		return ctrl.Result{}, fmt.Errorf("unknown decision action %q", decision.Action)
	}
}

func (r *PodReconciler) restartDeployment(ctx context.Context, pod *corev1.Pod, decision resilops.Decision, now time.Time) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	deployment, err := r.resolveDeployment(ctx, pod)
	if err != nil {
		ruleEvaluations.WithLabelValues("error").Inc()
		controllerErrors.WithLabelValues("resolve_deployment").Inc()
		log.Error(err, "could not resolve owning Deployment", "pod", client.ObjectKeyFromObject(pod))
		return ctrl.Result{}, err
	}

	if deployment == nil {
		ruleEvaluations.WithLabelValues("skip").Inc()
		log.Info("opted-in pod has no current opted-in Deployment owner", "pod", client.ObjectKeyFromObject(pod))
		return ctrl.Result{}, nil
	}

	r.mu.Lock()
	r.state = resilops.PruneControllerState(r.state, now, r.Config.Cooldown, r.Config.RestartWindow)
	lastAction, inCooldown := r.state.Cooldowns[string(deployment.UID)]
	r.updateCooldownGaugeLocked()
	r.mu.Unlock()
	if inCooldown && now.Sub(lastAction) < r.Config.Cooldown {
		ruleEvaluations.WithLabelValues("cooldown").Inc()
		log.Info("Deployment is in cooldown", "deployment", client.ObjectKeyFromObject(deployment))
		return ctrl.Result{}, nil
	}

	message := fmt.Sprintf(
		"%s/%s container %s restarted %d times in %d seconds",
		pod.Namespace,
		pod.Name,
		decision.Container,
		decision.Restarts,
		int(r.Config.RestartWindow.Seconds()),
	)
	if r.DryRun {
		ruleEvaluations.WithLabelValues("dry_run").Inc()
		log.Info("dry run: would restart Deployment", "deployment", client.ObjectKeyFromObject(deployment), "message", message)
		return ctrl.Result{}, nil
	}

	base := deployment.DeepCopy()
	if deployment.Spec.Template.Annotations == nil {
		deployment.Spec.Template.Annotations = map[string]string{}
	}
	deployment.Spec.Template.Annotations[resilops.RestartAnnotation] = now.UTC().Format(time.RFC3339Nano)
	if err := r.Patch(ctx, deployment, client.MergeFrom(base)); err != nil {
		ruleEvaluations.WithLabelValues("error").Inc()
		controllerErrors.WithLabelValues("restart_deployment").Inc()
		log.Error(err, "Deployment restart failed", "deployment", client.ObjectKeyFromObject(deployment))
		return ctrl.Result{}, err
	}

	ruleEvaluations.WithLabelValues("restart").Inc()
	deploymentsRestarted.WithLabelValues(pod.Namespace).Inc()
	r.mu.Lock()
	r.state.Cooldowns[string(deployment.UID)] = now
	r.updateCooldownGaugeLocked()
	r.mu.Unlock()
	r.persistState(ctx, now)

	restartMessage := fmt.Sprintf(
		"Restarted Deployment %s after %d container restarts in %d seconds",
		deployment.Name,
		decision.Restarts,
		int(r.Config.RestartWindow.Seconds()),
	)
	log.Info("restarted Deployment", "deployment", client.ObjectKeyFromObject(deployment), "message", message)
	if r.Recorder != nil {
		r.Recorder.Event(pod, corev1.EventTypeWarning, "DeploymentRestarted", restartMessage)
	}
	return ctrl.Result{}, nil
}

func (r *PodReconciler) clearReported(key string) {
	r.mu.Lock()
	delete(r.reported, key)
	r.mu.Unlock()
}
