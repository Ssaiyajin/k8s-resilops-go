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

// StateStore keeps the cooldown map somewhere that survives a restart.
type StateStore interface {
	Load(ctx context.Context, now time.Time) (map[string]time.Time, error)
	Save(ctx context.Context, state map[string]time.Time) error
}

// ConfigMapStore keeps the cooldown map in one ConfigMap.
type ConfigMapStore struct {
	Reader    client.Reader // should read straight from the API server, not a cache
	Writer    client.Writer
	Namespace string
	Name      string
	Cooldown  time.Duration
}

// Load returns the saved entries whose cooldown is still running. A missing
// ConfigMap is not an error, it just means nothing was saved yet.
func (s *ConfigMapStore) Load(ctx context.Context, now time.Time) (map[string]time.Time, error) {
	var cm corev1.ConfigMap
	key := types.NamespacedName{Namespace: s.Namespace, Name: s.Name}
	if err := s.Reader.Get(ctx, key, &cm); err != nil {
		if apierrors.IsNotFound(err) {
			return map[string]time.Time{}, nil
		}
		return nil, err
	}
	return resilops.PruneState(resilops.ParseState(cm.Data), now, s.Cooldown), nil
}

// Save replaces the ConfigMap's contents, and creates the ConfigMap if it
// does not exist yet.
func (s *ConfigMapStore) Save(ctx context.Context, state map[string]time.Time) error {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: s.Name, Namespace: s.Namespace},
		Data:       resilops.FormatState(state),
	}
	err := s.Writer.Update(ctx, cm)
	if apierrors.IsNotFound(err) {
		return s.Writer.Create(ctx, cm)
	}
	return err
}
