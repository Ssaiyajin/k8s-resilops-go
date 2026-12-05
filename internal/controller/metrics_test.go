package controller

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

func TestCountersExposePrometheusTotalNames(t *testing.T) {
	deploymentsRestarted.WithLabelValues("default")

	families, err := metrics.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool, len(families))
	for _, family := range families {
		names[family.GetName()] = true
	}

	for _, name := range []string{
		"resilops_rule_evaluations_total",
		"resilops_deployments_restarted_total",
		"resilops_errors_total",
		"resilops_pods_stuck_reported_total",
	} {
		if !names[name] {
			t.Errorf("Prometheus counter %q is not exposed", name)
		}
	}
}
