package controller

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Ssaiyajin/k8s-resilops-go/internal/resilops"
)

// StateStore keeps recovery state somewhere that survives a restart.
type StateStore interface {
	// Load returns persisted state with expired entries removed.
	Load(ctx context.Context, now time.Time) (resilops.ControllerState, error)
	// Save persists the current controller state.
	Save(ctx context.Context, state resilops.ControllerState) error
}

// ConfigMapStore keeps cooldowns and restart observations in one ConfigMap.
type ConfigMapStore struct {
	Reader        client.Reader // Must read directly from the API server, not a cache.
	Writer        client.Writer
	Namespace     string
	Name          string
	Cooldown      time.Duration
	RestartWindow time.Duration
}

// Load returns saved cooldowns and restart observations that are still valid.
func (s *ConfigMapStore) Load(ctx context.Context, now time.Time) (resilops.ControllerState, error) {
	var cm corev1.ConfigMap
	key := types.NamespacedName{Namespace: s.Namespace, Name: s.Name}
	if err := s.Reader.Get(ctx, key, &cm); err != nil {
		if apierrors.IsNotFound(err) {
			return resilops.EmptyState(), nil
		}
		return resilops.ControllerState{}, err
	}
	state, err := resilops.ParseControllerState(cm.Data)
	if err != nil {
		return resilops.ControllerState{}, err
	}
	return resilops.PruneControllerState(state, now, s.Cooldown, s.RestartWindow), nil
}

// Save writes state with the current resource version, creating the ConfigMap
// when it has not been created yet.
func (s *ConfigMapStore) Save(ctx context.Context, state resilops.ControllerState) error {
	data, err := resilops.FormatControllerState(state)
	if err != nil {
		return err
	}
	key := types.NamespacedName{Namespace: s.Namespace, Name: s.Name}
	cm := &corev1.ConfigMap{}
	if err := s.Reader.Get(ctx, key, cm); err != nil {
		if !apierrors.IsNotFound(err) {
			return err
		}
		cm = &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: s.Name, Namespace: s.Namespace},
			Data:       data,
		}
		return s.Writer.Create(ctx, cm)
	}
	cm.Data = data
	return s.Writer.Update(ctx, cm)
}
