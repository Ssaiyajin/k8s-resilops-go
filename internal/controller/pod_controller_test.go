package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Ssaiyajin/k8s-resilops-go/internal/resilops"
)

func crashingPod(name string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "rs", UID: types.UID("owner-1")},
			},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "app",
				RestartCount: 5,
				State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
				},
			}},
		},
	}
}

func newReconciler(dryRun bool, pods ...*corev1.Pod) *PodReconciler {
	builder := fake.NewClientBuilder()
	for _, p := range pods {
		builder = builder.WithObjects(p)
	}
	return NewPodReconciler(builder.Build(), resilops.DefaultConfig(), dryRun)
}

func key(name string) types.NamespacedName {
	return types.NamespacedName{Namespace: "default", Name: name}
}

func reconcile(t *testing.T, r *PodReconciler, name string) {
	t.Helper()
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key(name)}); err != nil {
		t.Fatalf("reconcile %s: %v", name, err)
	}
}

func podExists(t *testing.T, r *PodReconciler, name string) bool {
	t.Helper()
	err := r.Get(context.Background(), key(name), &corev1.Pod{})
	if apierrors.IsNotFound(err) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true
}

func TestDeletesCrashLoopingPod(t *testing.T) {
	r := newReconciler(false, crashingPod("a"))
	reconcile(t, r, "a")
	if podExists(t, r, "a") {
		t.Error("the crash-looping pod should have been deleted")
	}
}

func TestDryRunLeavesPodAlone(t *testing.T) {
	r := newReconciler(true, crashingPod("a"))
	reconcile(t, r, "a")
	if !podExists(t, r, "a") {
		t.Error("dry run must not delete the pod")
	}
}

func TestPodWithoutOwnerIsLeftAlone(t *testing.T) {
	pod := crashingPod("a")
	pod.OwnerReferences = nil
	r := newReconciler(false, pod)
	reconcile(t, r, "a")
	if !podExists(t, r, "a") {
		t.Error("a pod without an owner must not be deleted")
	}
}

func TestCooldownStopsSecondDeleteForSameOwner(t *testing.T) {
	r := newReconciler(false, crashingPod("a"), crashingPod("b"))
	reconcile(t, r, "a")
	reconcile(t, r, "b")
	if podExists(t, r, "a") {
		t.Error("pod a should have been deleted")
	}
	if !podExists(t, r, "b") {
		t.Error("pod b shares the owner, so the cooldown should have protected it")
	}
}

func TestMissingPodIsNotAnError(t *testing.T) {
	r := newReconciler(false)
	reconcile(t, r, "does-not-exist")
}
