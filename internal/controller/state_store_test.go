package controller

import (
	"context"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Ssaiyajin/k8s-resilops-go/internal/resilops"
)

func newStore() *ConfigMapStore {
	c := fake.NewClientBuilder().Build()
	return &ConfigMapStore{
		Reader:    c,
		Writer:    c,
		Namespace: "resilops-system",
		Name:      "resilops-state",
		Cooldown:  5 * time.Minute,
	}
}

func TestLoadWithoutConfigMapReturnsEmptyState(t *testing.T) {
	got, err := newStore().Load(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("want an empty state, got %v", got)
	}
}

func TestSaveCreatesThenUpdates(t *testing.T) {
	store := newStore()
	ctx := context.Background()
	now := time.Now()

	if err := store.Save(ctx, map[string]time.Time{"a": now}); err != nil {
		t.Fatalf("first save should create the ConfigMap: %v", err)
	}
	if err := store.Save(ctx, map[string]time.Time{"a": now, "b": now}); err != nil {
		t.Fatalf("second save should update it: %v", err)
	}

	got, err := store.Load(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("want 2 owners, got %v", got)
	}
}

func TestLoadDropsExpiredEntries(t *testing.T) {
	store := newStore()
	ctx := context.Background()
	now := time.Now()

	err := store.Save(ctx, map[string]time.Time{
		"fresh": now.Add(-1 * time.Minute),
		"old":   now.Add(-10 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := store.Load(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["fresh"].IsZero() {
		t.Errorf("want only the fresh owner, got %v", got)
	}
}

func TestCooldownSurvivesControllerRestart(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(crashingPod("a"), crashingPod("b")).Build()
	store := &ConfigMapStore{
		Reader:    c,
		Writer:    c,
		Namespace: "resilops-system",
		Name:      "resilops-state",
		Cooldown:  5 * time.Minute,
	}

	first := NewPodReconciler(c, resilops.DefaultConfig(), false)
	first.Store = store
	reconcile(t, first, "a")

	// A new reconciler with an empty memory stands in for a restarted controller.
	second := NewPodReconciler(c, resilops.DefaultConfig(), false)
	second.Store = store
	reconcile(t, second, "b")

	if podExists(t, second, "a") {
		t.Error("pod a should have been deleted by the first instance")
	}
	if !podExists(t, second, "b") {
		t.Error("the second instance should have restored the cooldown and left pod b alone")
	}
}
