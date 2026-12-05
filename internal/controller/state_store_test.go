package controller

import (
	"context"
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Ssaiyajin/k8s-resilops-go/internal/resilops"
)

func newStore() *ConfigMapStore {
	c := fake.NewClientBuilder().Build()
	return &ConfigMapStore{
		Reader:        c,
		Writer:        c,
		Namespace:     "resilops-system",
		Name:          "resilops-state",
		Cooldown:      5 * time.Minute,
		RestartWindow: 10 * time.Minute,
	}
}

func TestLoadWithoutConfigMapReturnsEmptyState(t *testing.T) {
	got, err := newStore().Load(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Cooldowns) != 0 || len(got.RestartObservations) != 0 {
		t.Errorf("want an empty state, got %v", got)
	}
}

func TestSaveCreatesThenUpdates(t *testing.T) {
	store := newStore()
	ctx := context.Background()
	now := time.Now()

	state := resilops.EmptyState()
	state.Cooldowns["a"] = now
	state.RestartObservations["pod-1.app"] = resilops.RestartObservation{
		Count:      5,
		Timestamps: []time.Time{now},
	}
	if err := store.Save(ctx, state); err != nil {
		t.Fatalf("first save should create the ConfigMap: %v", err)
	}
	state.Cooldowns["b"] = now
	if err := store.Save(ctx, state); err != nil {
		t.Fatalf("second save should update it: %v", err)
	}

	got, err := store.Load(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Cooldowns) != 2 || len(got.RestartObservations) != 1 {
		t.Errorf("want 2 cooldowns and 1 observation, got %v", got)
	}
}

func TestSaveLoadsResourceVersionBeforeUpdatingConfigMap(t *testing.T) {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "resilops-state",
			Namespace:       "resilops-system",
			ResourceVersion: "1",
		},
	}
	c := fake.NewClientBuilder().WithObjects(cm).Build()
	writer := &resourceVersionWriter{Writer: c}
	store := &ConfigMapStore{
		Reader:        c,
		Writer:        writer,
		Namespace:     "resilops-system",
		Name:          "resilops-state",
		Cooldown:      5 * time.Minute,
		RestartWindow: 10 * time.Minute,
	}

	if err := store.Save(context.Background(), resilops.EmptyState()); err != nil {
		t.Fatal(err)
	}
	if !writer.sawResourceVersion {
		t.Fatal("ConfigMap updates must include the resource version read from Kubernetes")
	}
}

type resourceVersionWriter struct {
	client.Writer
	sawResourceVersion bool
}

func (w *resourceVersionWriter) Update(ctx context.Context, object client.Object, options ...client.UpdateOption) error {
	w.sawResourceVersion = object.GetResourceVersion() != ""
	if !w.sawResourceVersion {
		return fmt.Errorf("update called without resource version")
	}
	return w.Writer.Update(ctx, object, options...)
}

func TestLoadDropsExpiredEntries(t *testing.T) {
	store := newStore()
	ctx := context.Background()
	now := time.Now()

	state := resilops.EmptyState()
	state.Cooldowns["fresh"] = now.Add(-time.Minute)
	state.Cooldowns["old"] = now.Add(-10 * time.Minute)
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}

	got, err := store.Load(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Cooldowns) != 1 || got.Cooldowns["fresh"].IsZero() {
		t.Errorf("want only the fresh owner, got %v", got)
	}
}

func TestCooldownSurvivesControllerRestart(t *testing.T) {
	firstPod, secondPod := crashingPod("a", "pod-a"), crashingPod("b", "pod-b")
	c := fake.NewClientBuilder().
		WithStatusSubresource(&corev1.Pod{}).
		WithObjects(deploymentFixtures(firstPod, secondPod)...).
		Build()
	store := &ConfigMapStore{
		Reader:        c,
		Writer:        c,
		Namespace:     "resilops-system",
		Name:          "resilops-state",
		Cooldown:      5 * time.Minute,
		RestartWindow: 10 * time.Minute,
	}

	first := NewPodReconciler(c, resilops.DefaultConfig(), false)
	first.Store = store
	reconcile(t, first, "a")
	setRestarts(t, first, "a", 5)
	reconcile(t, first, "a")
	restartedAt := getDeployment(t, first).Spec.Template.Annotations[resilops.RestartAnnotation]
	if restartedAt == "" {
		t.Fatal("the first controller should trigger the Deployment rollout")
	}
	reconcile(t, first, "b")
	setRestarts(t, first, "b", 5)

	second := NewPodReconciler(c, resilops.DefaultConfig(), false)
	second.Store = store
	reconcile(t, second, "b")

	if got := getDeployment(t, second).Spec.Template.Annotations[resilops.RestartAnnotation]; got != restartedAt {
		t.Errorf("restored cooldown should prevent another rollout: got timestamp %q, want %q", got, restartedAt)
	}
}
