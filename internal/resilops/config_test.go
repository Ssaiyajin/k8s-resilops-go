package resilops

import (
	"os"
	"testing"
	"time"
)

var envNames = []string{
	"RESILOPS_IGNORED_NAMESPACES",
	"RESILOPS_TARGET_NAMESPACES",
	"RESILOPS_RESTART_THRESHOLD",
	"RESILOPS_RESTART_WINDOW_SECONDS",
	"RESILOPS_COOLDOWN_SECONDS",
	"RESILOPS_DRY_RUN",
}

// clearEnv unsets the settings for one test. t.Setenv restores the old
// values when the test ends.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, name := range envNames {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
}

func TestConfigFromEnvDefaults(t *testing.T) {
	clearEnv(t)

	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RestartThreshold != 5 || cfg.RestartWindow != 10*time.Minute || cfg.Cooldown != 5*time.Minute {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	if !cfg.TargetNamespaces["default"] {
		t.Errorf("default target namespace missing: %v", cfg.TargetNamespaces)
	}
	if !cfg.IgnoredNamespaces["kube-system"] || !cfg.IgnoredNamespaces["local-path-storage"] {
		t.Errorf("default namespaces missing: %v", cfg.IgnoredNamespaces)
	}
}

func TestConfigFromEnvOverrides(t *testing.T) {
	clearEnv(t)
	t.Setenv("RESILOPS_IGNORED_NAMESPACES", "a, b ,,c")
	t.Setenv("RESILOPS_TARGET_NAMESPACES", "team-a, team-b")
	t.Setenv("RESILOPS_RESTART_THRESHOLD", "5")
	t.Setenv("RESILOPS_RESTART_WINDOW_SECONDS", "120")
	t.Setenv("RESILOPS_COOLDOWN_SECONDS", "60")

	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RestartThreshold != 5 || cfg.RestartWindow != 2*time.Minute || cfg.Cooldown != time.Minute {
		t.Errorf("unexpected values: %+v", cfg)
	}
	if len(cfg.TargetNamespaces) != 2 || !cfg.TargetNamespaces["team-a"] {
		t.Errorf("unexpected target namespaces: %v", cfg.TargetNamespaces)
	}
	if len(cfg.IgnoredNamespaces) != 3 || !cfg.IgnoredNamespaces["b"] {
		t.Errorf("unexpected namespaces: %v", cfg.IgnoredNamespaces)
	}
}

func TestConfigFromEnvRejectsNonPositiveThreshold(t *testing.T) {
	clearEnv(t)
	t.Setenv("RESILOPS_RESTART_THRESHOLD", "0")

	if _, err := ConfigFromEnv(); err == nil {
		t.Error("expected an error for a non-positive threshold")
	}
}

func TestConfigFromEnvRejectsBadNumber(t *testing.T) {
	clearEnv(t)
	t.Setenv("RESILOPS_RESTART_THRESHOLD", "three")

	if _, err := ConfigFromEnv(); err == nil {
		t.Error("expected an error for a non-numeric threshold")
	}
}

func TestDryRunFromEnv(t *testing.T) {
	clearEnv(t)
	dryRun, err := DryRunFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if dryRun {
		t.Error("dry run should be off by default")
	}
	t.Setenv("RESILOPS_DRY_RUN", "True")
	dryRun, err = DryRunFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !dryRun {
		t.Error("dry run should be on")
	}
}

func TestDryRunFromEnvRejectsInvalidValue(t *testing.T) {
	clearEnv(t)
	t.Setenv("RESILOPS_DRY_RUN", "sometimes")

	if _, err := DryRunFromEnv(); err == nil {
		t.Fatal("expected invalid dry-run configuration to return an error")
	}
}
