package resilops

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// ConfigFromEnv starts from DefaultConfig and applies any RESILOPS_*
// environment variables on top.
func ConfigFromEnv() (Config, error) {
	cfg := DefaultConfig()

	if v, ok := os.LookupEnv("RESILOPS_IGNORED_NAMESPACES"); ok {
		cfg.IgnoredNamespaces = splitSet(v)
	}
	if v, ok := os.LookupEnv("RESILOPS_RESTART_THRESHOLD"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("RESILOPS_RESTART_THRESHOLD: %w", err)
		}
		cfg.RestartThreshold = int32(n)
	}
	if v, ok := os.LookupEnv("RESILOPS_COOLDOWN_SECONDS"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("RESILOPS_COOLDOWN_SECONDS: %w", err)
		}
		cfg.Cooldown = time.Duration(n) * time.Second
	}
	return cfg, nil
}

// DryRunFromEnv reports whether RESILOPS_DRY_RUN is set to "true".
func DryRunFromEnv() bool {
	return strings.EqualFold(os.Getenv("RESILOPS_DRY_RUN"), "true")
}

func splitSet(s string) map[string]bool {
	set := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			set[part] = true
		}
	}
	return set
}
