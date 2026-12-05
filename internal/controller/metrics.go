package controller

import (
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

// podActions counts what the reconciler decided, by action.
var podActions = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Name: "resilops_pod_actions_total",
		Help: "Decisions made by the pod controller, by action.",
	},
	[]string{"action"},
)

func init() {
	metrics.Registry.MustRegister(podActions)
}
