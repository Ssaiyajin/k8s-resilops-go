package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Ssaiyajin/k8s-resilops-go/internal/resilops"
)

func boolPtr(value bool) *bool { return &value }

func crashingPod(name, uid string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   "default",
			UID:         types.UID(uid),
			Annotations: map[string]string{resilops.OptInAnnotation: "true"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "ReplicaSet",
				Name:       "app-rs",
				UID:        types.UID("rs-1"),
				Controller: boolPtr(true),
			}},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app",
				State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
				},
			}},
		},
	}
}

func deploymentFixtures(pods ...*corev1.Pod) []client.Object {
	templateAnnotations := map[string]string{resilops.OptInAnnotation: "true"}
	objects := []client.Object{
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "app",
				Namespace: "default",
				UID:       types.UID("deployment-1"),
			},
			Spec: appsv1.DeploymentSpec{
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Annotations: templateAnnotations},
				},
			},
		},
		&appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "app-rs",
				Namespace: "default",
				UID:       types.UID("rs-1"),
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "app",
					UID:        types.UID("deployment-1"),
					Controller: boolPtr(true),
				}},
			},
		},
	}
	for _, pod := range pods {
		objects = append(objects, pod)
	}
	return objects
}

func newReconciler(dryRun bool, pods ...*corev1.Pod) *PodReconciler {
	builder := fake.NewClientBuilder().WithStatusSubresource(&corev1.Pod{})
	builder = builder.WithObjects(deploymentFixtures(pods...)...)
	r := NewPodReconciler(builder.Build(), resilops.DefaultConfig(), dryRun)
	r.Recorder = record.NewFakeRecorder(10)
	return r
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

func setRestarts(t *testing.T, r *PodReconciler, name string, restarts int32) {
	t.Helper()
	ctx := context.Background()
	pod := &corev1.Pod{}
	if err := r.Get(ctx, key(name), pod); err != nil {
		t.Fatal(err)
	}
	pod.Status.ContainerStatuses[0].RestartCount = restarts
	if err := r.Status().Update(ctx, pod); err != nil {
		t.Fatal(err)
	}
}

func getDeployment(t *testing.T, r *PodReconciler) *appsv1.Deployment {
	t.Helper()
	deployment := &appsv1.Deployment{}
	if err := r.Get(context.Background(), key("app"), deployment); err != nil {
		t.Fatal(err)
	}
	return deployment
}

func TestObservedCrashLoopTriggersDeploymentRollout(t *testing.T) {
	pod := crashingPod("a", "pod-a")
	r := newReconciler(false, pod)
	reconcile(t, r, "a")
	setRestarts(t, r, "a", 5)
	reconcile(t, r, "a")

	deployment := getDeployment(t, r)
	if deployment.Spec.Template.Annotations[resilops.RestartAnnotation] == "" {
		t.Fatal("the Deployment template should be patched to trigger a rollout")
	}
	if err := r.Get(context.Background(), key("a"), &corev1.Pod{}); err != nil {
		t.Fatalf("the controller must not delete individual pods: %v", err)
	}
	select {
	case event := <-r.Recorder.(*record.FakeRecorder).Events:
		if !strings.HasPrefix(event, "Warning DeploymentRestarted ") {
			t.Errorf("unexpected rollout event: %q", event)
		}
	default:
		t.Fatal("expected a DeploymentRestarted Warning Event")
	}
}

func TestDryRunDoesNotPatchDeployment(t *testing.T) {
	pod := crashingPod("a", "pod-a")
	r := newReconciler(true, pod)
	reconcile(t, r, "a")
	setRestarts(t, r, "a", 5)
	reconcile(t, r, "a")

	if got := getDeployment(t, r).Spec.Template.Annotations[resilops.RestartAnnotation]; got != "" {
		t.Errorf("dry run must not change the Deployment template, got %q", got)
	}
}

func TestRestartThresholdCountsObservedIncreasesNotCumulativeRestarts(t *testing.T) {
	pod := crashingPod("a", "pod-a")
	pod.Status.ContainerStatuses[0].RestartCount = 10
	r := newReconciler(false, pod)
	reconcile(t, r, "a")
	if got := getDeployment(t, r).Spec.Template.Annotations[resilops.RestartAnnotation]; got != "" {
		t.Errorf("the first observation must be a baseline, got rollout timestamp %q", got)
	}
}

func TestPodAndDeploymentBothRequireOptIn(t *testing.T) {
	pod := crashingPod("a", "pod-a")
	pod.Annotations = nil
	r := newReconciler(false, pod)
	reconcile(t, r, "a")
	if len(r.state.RestartObservations) != 0 {
		t.Error("non-opted-in pods should not load or record restart observations")
	}
}

func TestDeploymentTemplateMustAlsoOptIn(t *testing.T) {
	pod := crashingPod("a", "pod-a")
	objects := deploymentFixtures(pod)
	objects[0].(*appsv1.Deployment).Spec.Template.Annotations = nil
	c := fake.NewClientBuilder().
		WithStatusSubresource(&corev1.Pod{}).
		WithObjects(objects...).
		Build()
	r := NewPodReconciler(c, resilops.DefaultConfig(), false)
	reconcile(t, r, "a")
	setRestarts(t, r, "a", 5)
	reconcile(t, r, "a")

	if got := getDeployment(t, r).Spec.Template.Annotations[resilops.RestartAnnotation]; got != "" {
		t.Errorf("a Deployment without template opt-in must not be patched, got %q", got)
	}
}

func TestStuckPodIsReportedOnceWithWarningEvent(t *testing.T) {
	pod := crashingPod("stuck", "pod-stuck")
	pod.Status.ContainerStatuses[0].State.Waiting.Reason = "ImagePullBackOff"
	r := newReconciler(false, pod)

	reconcile(t, r, "stuck")
	reconcile(t, r, "stuck")

	recorder := r.Recorder.(*record.FakeRecorder)
	select {
	case event := <-recorder.Events:
		if !strings.HasPrefix(event, "Warning PodStuck ") {
			t.Errorf("unexpected event: %q", event)
		}
	default:
		t.Fatal("expected a PodStuck Warning Event")
	}
	select {
	case event := <-recorder.Events:
		t.Errorf("stuck pod should be reported only once, got extra event %q", event)
	default:
	}
}

func TestReportedPodEntryIsRemovedAfterPodDeletion(t *testing.T) {
	pod := crashingPod("stuck", "pod-stuck")
	pod.Status.ContainerStatuses[0].State.Waiting.Reason = "ImagePullBackOff"
	r := newReconciler(false, pod)
	reconcile(t, r, "stuck")

	if len(r.reported) != 1 {
		t.Fatalf("expected one report-tracking entry, got %d", len(r.reported))
	}
	if err := r.Delete(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r, "stuck")

	if len(r.reported) != 0 {
		t.Errorf("deleted pod report tracking should be cleared, got %v", r.reported)
	}
}

func TestCooldownStopsSecondDeploymentRollout(t *testing.T) {
	first, second := crashingPod("a", "pod-a"), crashingPod("b", "pod-b")
	r := newReconciler(false, first, second)
	for _, name := range []string{"a", "b"} {
		reconcile(t, r, name)
		setRestarts(t, r, name, 5)
	}

	reconcile(t, r, "a")
	restartedAt := getDeployment(t, r).Spec.Template.Annotations[resilops.RestartAnnotation]
	reconcile(t, r, "b")
	if restartedAt == "" {
		t.Fatal("the first qualifying pod should trigger a rollout")
	}
	if got := getDeployment(t, r).Spec.Template.Annotations[resilops.RestartAnnotation]; got != restartedAt {
		t.Errorf("cooldown should prevent a second rollout, got %q after %q", got, restartedAt)
	}
}

func TestRestoreStateFailureIsRetried(t *testing.T) {
	pod := crashingPod("a", "pod-a")
	r := newReconciler(false, pod)
	r.Store = failingStateStore{}
	request := ctrl.Request{NamespacedName: key("a")}
	if _, err := r.Reconcile(context.Background(), request); err == nil {
		t.Fatal("expected the initial state load failure")
	}
	if r.loaded {
		t.Fatal("failed state loads must not be marked as loaded")
	}

	r.Store = &memoryStateStore{state: resilops.EmptyState()}
	if _, err := r.Reconcile(context.Background(), request); err != nil {
		t.Fatalf("state load should be retried: %v", err)
	}
	if !r.loaded {
		t.Fatal("successful retry should mark state as loaded")
	}
}

type failingStateStore struct{}

func (failingStateStore) Load(context.Context, time.Time) (resilops.ControllerState, error) {
	return resilops.ControllerState{}, context.DeadlineExceeded
}

func (failingStateStore) Save(context.Context, resilops.ControllerState) error {
	return nil
}

type memoryStateStore struct {
	state resilops.ControllerState
}

func (m *memoryStateStore) Load(context.Context, time.Time) (resilops.ControllerState, error) {
	return m.state, nil
}

func (m *memoryStateStore) Save(_ context.Context, state resilops.ControllerState) error {
	m.state = state
	return nil
}
