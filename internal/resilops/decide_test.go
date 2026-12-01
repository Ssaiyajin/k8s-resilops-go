package resilops

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// podWith builds a pod in the default namespace with one owner and one
// container. An empty reason means the container is running.
func podWith(reason string, restarts int32) *corev1.Pod {
	state := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	if reason != "" {
		state = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: types.UID("owner-1")}},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", RestartCount: restarts, State: state},
			},
		},
	}
}

func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	cfg := DefaultConfig()

	tests := []struct {
		name     string
		reason   string
		restarts int32
		modify   func(*corev1.Pod)
		last     map[string]time.Time
		want     Action
	}{
		{
			name:     "crash loop with enough restarts is deleted",
			reason:   "CrashLoopBackOff",
			restarts: 4,
			want:     ActionDelete,
		},
		{
			name:     "crash loop below the threshold is ignored",
			reason:   "CrashLoopBackOff",
			restarts: 2,
			want:     ActionIgnore,
		},
		{
			name:   "running pod is ignored",
			reason: "",
			want:   ActionIgnore,
		},
		{
			name:     "ignored namespace is ignored",
			reason:   "CrashLoopBackOff",
			restarts: 10,
			modify:   func(p *corev1.Pod) { p.Namespace = "kube-system" },
			want:     ActionIgnore,
		},
		{
			name:     "terminating pod is ignored",
			reason:   "CrashLoopBackOff",
			restarts: 10,
			modify: func(p *corev1.Pod) {
				p.DeletionTimestamp = &metav1.Time{Time: now}
			},
			want: ActionIgnore,
		},
		{
			name:     "pod without an owner is skipped",
			reason:   "CrashLoopBackOff",
			restarts: 5,
			modify:   func(p *corev1.Pod) { p.OwnerReferences = nil },
			want:     ActionSkip,
		},
		{
			name:     "owner in cooldown is skipped",
			reason:   "CrashLoopBackOff",
			restarts: 5,
			last:     map[string]time.Time{"owner-1": now.Add(-1 * time.Minute)},
			want:     ActionSkip,
		},
		{
			name:     "expired cooldown allows a delete",
			reason:   "CrashLoopBackOff",
			restarts: 5,
			last:     map[string]time.Time{"owner-1": now.Add(-10 * time.Minute)},
			want:     ActionDelete,
		},
		{
			name:   "bad image is reported",
			reason: "ImagePullBackOff",
			want:   ActionReport,
		},
		{
			name:   "bad image without an owner is still reported",
			reason: "ErrImagePull",
			modify: func(p *corev1.Pod) { p.OwnerReferences = nil },
			want:   ActionReport,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pod := podWith(tc.reason, tc.restarts)
			if tc.modify != nil {
				tc.modify(pod)
			}
			got := Decide(pod, cfg, tc.last, now)
			if got.Action != tc.want {
				t.Errorf("got %q, want %q (reason: %q)", got.Action, tc.want, got.Reason)
			}
		})
	}
}

func TestDecideDeleteCarriesContainerAndRestarts(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	got := Decide(podWith("CrashLoopBackOff", 7), DefaultConfig(), nil, now)

	if got.Container != "app" || got.Restarts != 7 {
		t.Errorf("got container %q with %d restarts, want app with 7", got.Container, got.Restarts)
	}
}

func TestFindCrashLoopHandlesPodWithoutStatus(t *testing.T) {
	if _, _, ok := findCrashLoop(&corev1.Pod{}); ok {
		t.Error("an empty pod should not count as crash-looping")
	}
}
