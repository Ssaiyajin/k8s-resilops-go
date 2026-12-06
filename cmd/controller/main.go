package main

import (
	"fmt"
	"net/http"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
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
	dryRun, err := resilops.DryRunFromEnv()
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

	watchedNamespaces := make(map[string]cache.Config, len(cfg.TargetNamespaces))
	for namespace := range cfg.TargetNamespaces {
		if !cfg.IgnoredNamespaces[namespace] {
			watchedNamespaces[namespace] = cache.Config{}
		}
	}
	if len(watchedNamespaces) == 0 {
		log.Error(fmt.Errorf("no target namespaces are configured"), "controller has no namespaces to watch")
		os.Exit(1)
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Cache:                         cache.Options{DefaultNamespaces: watchedNamespaces},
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

	reconciler := controller.NewPodReconciler(mgr.GetClient(), cfg, dryRun)
	reconciler.Reader = mgr.GetAPIReader()
	reconciler.Recorder = mgr.GetEventRecorderFor("resilops-controller")
	// State and owner lookups use the API reader to avoid opening extra caches.
	reconciler.Store = &controller.ConfigMapStore{
		Reader:        mgr.GetAPIReader(),
		Writer:        mgr.GetClient(),
		Namespace:     stateNamespace,
		Name:          "resilops-state",
		Cooldown:      cfg.Cooldown,
		RestartWindow: cfg.RestartWindow,
	}

	if err := reconciler.SetupWithManager(mgr); err != nil {
		log.Error(err, "could not set up the pod controller")
		os.Exit(1)
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		log.Error(err, "could not add the health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("cache", func(request *http.Request) error {
		if !mgr.GetCache().WaitForCacheSync(request.Context()) {
			return fmt.Errorf("controller cache has not synchronized")
		}
		return nil
	}); err != nil {
		log.Error(err, "could not add the readiness check")
		os.Exit(1)
	}

	log.Info(
		"starting",
		"targetNamespaces", cfg.TargetNamespaces,
		"restartThreshold", cfg.RestartThreshold,
		"restartWindow", cfg.RestartWindow.String(),
		"cooldown", cfg.Cooldown.String(),
	)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		log.Error(err, "the manager stopped with an error")
		os.Exit(1)
	}
}
