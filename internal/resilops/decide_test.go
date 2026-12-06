package resilops

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func boolPtr(value bool) *bool { return &value }

func podWith(reason string) *corev1.Pod {
	state := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	if reason != "" {
		state = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   "default",
			Annotations: map[string]string{OptInAnnotation: "true"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "ReplicaSet",
				Name:       "app-rs",
				UID:        types.UID("rs-1"),
				Controller: boolPtr(true),
			}},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", RestartCount: 9, State: state},
			},
		},
	}
}

func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	cfg := DefaultConfig()
	tests := []struct {
		name   string
		reason string
		modify func(*corev1.Pod)
		recent map[string]int
		want   Action
	}{
		{
			name:   "observed threshold triggers rollout",
			reason: "CrashLoopBackOff",
			recent: map[string]int{"app": 5},
			want:   ActionRestart,
		},
		{
			name:   "below observed threshold is ignored",
			reason: "CrashLoopBackOff",
			recent: map[string]int{"app": 4},
			want:   ActionIgnore,
		},
		{
			name:   "cumulative restart count is not used",
			reason: "CrashLoopBackOff",
			recent: map[string]int{"app": 0},
			want:   ActionIgnore,
		},
		{
			name:   "running pod is ignored",
			reason: "",
			recent: map[string]int{"app": 5},
			want:   ActionIgnore,
		},
		{
			name:   "ignored namespace is ignored",
			reason: "CrashLoopBackOff",
			modify: func(p *corev1.Pod) { p.Namespace = "kube-system" },
			recent: map[string]int{"app": 5},
			want:   ActionIgnore,
		},
		{
			name:   "namespace outside configured targets is ignored",
			reason: "CrashLoopBackOff",
			modify: func(p *corev1.Pod) { p.Namespace = "other" },
			recent: map[string]int{"app": 5},
			want:   ActionIgnore,
		},
		{
			name:   "pod without opt in is ignored",
			reason: "CrashLoopBackOff",
			modify: func(p *corev1.Pod) { p.Annotations = nil },
			recent: map[string]int{"app": 5},
			want:   ActionIgnore,
		},
		{
			name:   "terminating pod is ignored",
			reason: "CrashLoopBackOff",
			modify: func(p *corev1.Pod) {
				p.DeletionTimestamp = &metav1.Time{Time: now}
			},
			recent: map[string]int{"app": 5},
			want:   ActionIgnore,
		},
		{
			name:   "pod without ReplicaSet owner is skipped",
			reason: "CrashLoopBackOff",
			modify: func(p *corev1.Pod) { p.OwnerReferences = nil },
			recent: map[string]int{"app": 5},
			want:   ActionSkip,
		},
		{
			name:   "non-controller ReplicaSet owner is skipped",
			reason: "CrashLoopBackOff",
			modify: func(p *corev1.Pod) { p.OwnerReferences[0].Controller = boolPtr(false) },
			recent: map[string]int{"app": 5},
			want:   ActionSkip,
		},
		{
			name:   "non ReplicaSet owner is skipped",
			reason: "CrashLoopBackOff",
			modify: func(p *corev1.Pod) { p.OwnerReferences[0].Kind = "StatefulSet" },
			recent: map[string]int{"app": 5},
			want:   ActionSkip,
		},
		{
			name:   "image failure is reported before restart logic",
			reason: "ImagePullBackOff",
			recent: map[string]int{"app": 5},
			want:   ActionReport,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pod := podWith(tc.reason)
			if tc.modify != nil {
				tc.modify(pod)
			}
			got := Decide(pod, cfg, tc.recent)
			if got.Action != tc.want {
				t.Errorf("got %q, want %q (reason: %q)", got.Action, tc.want, got.Reason)
			}
		})
	}
}

func TestDecideFindsFirstQualifyingContainer(t *testing.T) {
	pod := podWith("CrashLoopBackOff")
	pod.Status.ContainerStatuses = append(
		[]corev1.ContainerStatus{{
			Name: "sidecar",
			State: corev1.ContainerState{
				Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
			},
		}},
		pod.Status.ContainerStatuses...,
	)
	got := Decide(pod, DefaultConfig(), map[string]int{"sidecar": 2, "app": 5})
	if got.Action != ActionRestart || got.Container != "app" || got.Restarts != 5 {
		t.Errorf("got %+v, want restart for app at 5 observed restarts", got)
	}
}

func TestFindCrashLoopHandlesPodWithoutStatus(t *testing.T) {
	if _, _, ok := findCrashLoop(&corev1.Pod{}); ok {
		t.Error("an empty pod should not count as crash-looping")
	}
}
