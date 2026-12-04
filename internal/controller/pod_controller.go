package controller

import (
	"context"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Ssaiyajin/k8s-resilops-go/internal/resilops"
)

// PodReconciler looks at one pod at a time and acts on what Decide says.
type PodReconciler struct {
	client.Client
	Config resilops.Config
	DryRun bool

	// Store keeps the cooldown across restarts. It is optional: without it
	// the cooldown only lives in memory.
	Store StateStore

	mu         sync.Mutex
	loaded     bool
	lastAction map[string]time.Time // owner UID -> time of the last delete
}

func NewPodReconciler(c client.Client, cfg resilops.Config, dryRun bool) *PodReconciler {
	return &PodReconciler{
		Client:     c,
		Config:     cfg,
		DryRun:     dryRun,
		lastAction: map[string]time.Time{},
	}
}

func (r *PodReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).For(&corev1.Pod{}).Complete(r)
}

// restoreState loads the saved cooldown once, on the first reconcile.
func (r *PodReconciler) restoreState(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.loaded {
		return
	}
	r.loaded = true
	if r.Store == nil {
		return
	}

	log := ctrl.LoggerFrom(ctx)
	saved, err := r.Store.Load(ctx, time.Now())
	if err != nil {
		log.Error(err, "could not load cooldown state, starting empty")
		return
	}
	for uid, t := range saved {
		r.lastAction[uid] = t
	}
	log.Info("restored cooldown state", "owners", len(saved))
}

// recordDelete remembers that an owner's pod was just deleted and saves the
// cooldown map. A failed save is logged but does not fail the reconcile.
func (r *PodReconciler) recordDelete(ctx context.Context, uid string, now time.Time) {
	r.mu.Lock()
	r.lastAction[uid] = now
	r.lastAction = resilops.PruneState(r.lastAction, now, r.Config.Cooldown)
	snapshot := make(map[string]time.Time, len(r.lastAction))
	for k, v := range r.lastAction {
		snapshot[k] = v
	}
	r.mu.Unlock()

	if r.Store == nil {
		return
	}
	if err := r.Store.Save(ctx, snapshot); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "could not save cooldown state")
	}
}

func (r *PodReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	r.restoreState(ctx)

	var pod corev1.Pod
	if err := r.Get(ctx, req.NamespacedName, &pod); err != nil {
		// The pod is already gone, so there is nothing to do.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	r.mu.Lock()
	d := resilops.Decide(&pod, r.Config, r.lastAction, time.Now())
	r.mu.Unlock()

	switch d.Action {
	case resilops.ActionReport:
		podActions.WithLabelValues("report").Inc()
		log.Info("pod is stuck, leaving it alone",
			"pod", req.NamespacedName, "container", d.Container, "reason", d.Reason)

	case resilops.ActionSkip:
		podActions.WithLabelValues("skip").Inc()
		log.Info("skipping crash-looping pod",
			"pod", req.NamespacedName, "container", d.Container, "restarts", d.Restarts, "reason", d.Reason)

	case resilops.ActionDelete:
		if r.DryRun {
			podActions.WithLabelValues("delete_dry_run").Inc()
			log.Info("dry run: would delete pod",
				"pod", req.NamespacedName, "container", d.Container, "restarts", d.Restarts)
			return ctrl.Result{}, nil
		}
		if err := r.Delete(ctx, &pod); err != nil {
			if apierrors.IsNotFound(err) {
				return ctrl.Result{}, nil
			}
			log.Error(err, "could not delete pod", "pod", req.NamespacedName)
			return ctrl.Result{}, err
		}

		// Decide only returns delete when the pod has an owner.
		r.recordDelete(ctx, string(pod.OwnerReferences[0].UID), time.Now())
		podActions.WithLabelValues("delete").Inc()

		log.Info("deleted pod",
			"pod", req.NamespacedName, "container", d.Container, "restarts", d.Restarts)
	}

	return ctrl.Result{}, nil
}
