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

	mu         sync.Mutex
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

func (r *PodReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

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
		log.Info("pod is stuck, leaving it alone",
			"pod", req.NamespacedName, "container", d.Container, "reason", d.Reason)

	case resilops.ActionSkip:
		log.Info("skipping crash-looping pod",
			"pod", req.NamespacedName, "container", d.Container, "restarts", d.Restarts, "reason", d.Reason)

	case resilops.ActionDelete:
		if r.DryRun {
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
		uid := string(pod.OwnerReferences[0].UID)
		r.mu.Lock()
		r.lastAction[uid] = time.Now()
		r.mu.Unlock()

		log.Info("deleted pod",
			"pod", req.NamespacedName, "container", d.Container, "restarts", d.Restarts)
	}

	return ctrl.Result{}, nil
}
