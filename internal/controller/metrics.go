package controller

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

var cooldownMetricState = struct {
	sync.RWMutex
	entries  map[string]time.Time
	duration time.Duration
}{entries: map[string]time.Time{}}

var (
	ruleEvaluations = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "resilops_rule_evaluations_total",
			Help: "Pod events evaluated by the crash-loop rule.",
		},
		[]string{"result"},
	)
	deploymentsRestarted = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "resilops_deployments_restarted_total",
			Help: "Deployment rollout restarts triggered by the controller.",
		},
		[]string{"namespace"},
	)
	controllerErrors = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "resilops_errors_total",
			Help: "Controller operations that failed.",
		},
		[]string{"operation"},
	)
	podsStuckReported = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "resilops_pods_stuck_reported_total",
			Help: "Pods reported as stuck on an image or configuration problem.",
		},
		[]string{"reason"},
	)
	cooldownOwners = prometheus.NewGaugeFunc(
		prometheus.GaugeOpts{
			Name: "resilops_cooldown_owners",
			Help: "Deployments currently in cooldown.",
		},
		func() float64 {
			cooldownMetricState.RLock()
			defer cooldownMetricState.RUnlock()
			now := time.Now()
			active := 0
			for _, timestamp := range cooldownMetricState.entries {
				if now.Sub(timestamp) < cooldownMetricState.duration {
					active++
				}
			}
			return float64(active)
		},
	)
)

func updateCooldownMetricState(entries map[string]time.Time, duration time.Duration) {
	copy := make(map[string]time.Time, len(entries))
	for uid, timestamp := range entries {
		copy[uid] = timestamp
	}
	cooldownMetricState.Lock()
	cooldownMetricState.entries = copy
	cooldownMetricState.duration = duration
	cooldownMetricState.Unlock()
}

func init() {
	metrics.Registry.MustRegister(
		ruleEvaluations,
		deploymentsRestarted,
		controllerErrors,
		podsStuckReported,
		cooldownOwners,
	)
	for _, result := range []string{
		"ignore", "skip", "report", "error", "cooldown", "dry_run", "restart", "state_error",
	} {
		ruleEvaluations.WithLabelValues(result)
	}
	for _, operation := range []string{
		"load_state", "save_state", "resolve_deployment", "restart_deployment",
	} {
		controllerErrors.WithLabelValues(operation)
	}
	for _, reason := range []string{
		"ImagePullBackOff",
		"ErrImagePull",
		"InvalidImageName",
		"CreateContainerConfigError",
	} {
		podsStuckReported.WithLabelValues(reason)
	}
}
