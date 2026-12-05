package main

import (
	"fmt"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/Ssaiyajin/k8s-resilops-go/internal/controller"
	"github.com/Ssaiyajin/k8s-resilops-go/internal/resilops"
)

func main() {
	ctrl.SetLogger(zap.New())
	log := ctrl.Log.WithName("setup")

	cfg, err := resilops.ConfigFromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		os.Exit(1)
	}

	metricsPort := os.Getenv("RESILOPS_METRICS_PORT")
	if metricsPort == "" {
		metricsPort = "8000"
	}

	stateNamespace := os.Getenv("RESILOPS_NAMESPACE")
	if stateNamespace == "" {
		stateNamespace = "resilops-system"
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Metrics:                       metricsserver.Options{BindAddress: ":" + metricsPort},
		HealthProbeBindAddress:        ":8080",
		LeaderElection:                os.Getenv("RESILOPS_LEADER_ELECT") != "false",
		LeaderElectionID:              "resilops-leader",
		LeaderElectionNamespace:       stateNamespace,
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		log.Error(err, "could not create the manager")
		os.Exit(1)
	}

	reconciler := controller.NewPodReconciler(mgr.GetClient(), cfg, resilops.DryRunFromEnv())
	// The state is read straight from the API server, because the cached client
	// would need permission to list and watch ConfigMaps in every namespace.
	reconciler.Store = &controller.ConfigMapStore{
		Reader:    mgr.GetAPIReader(),
		Writer:    mgr.GetClient(),
		Namespace: stateNamespace,
		Name:      "resilops-state",
		Cooldown:  cfg.Cooldown,
	}

	if err := reconciler.SetupWithManager(mgr); err != nil {
		log.Error(err, "could not set up the pod controller")
		os.Exit(1)
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		log.Error(err, "could not add the health check")
		os.Exit(1)
	}

	log.Info("starting", "restartThreshold", cfg.RestartThreshold, "cooldown", cfg.Cooldown.String())
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		log.Error(err, "the manager stopped with an error")
		os.Exit(1)
	}
}
