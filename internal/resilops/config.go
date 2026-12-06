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
	if v, ok := os.LookupEnv("RESILOPS_TARGET_NAMESPACES"); ok {
		cfg.TargetNamespaces = splitSet(v)
	}
	if v, ok := os.LookupEnv("RESILOPS_RESTART_THRESHOLD"); ok {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil || n <= 0 {
			if err == nil {
				err = fmt.Errorf("must be greater than zero")
			}
			return Config{}, fmt.Errorf("RESILOPS_RESTART_THRESHOLD: %w", err)
		}
		cfg.RestartThreshold = int32(n)
	}
	if v, ok := os.LookupEnv("RESILOPS_RESTART_WINDOW_SECONDS"); ok {
		duration, err := parsePositiveSeconds("RESILOPS_RESTART_WINDOW_SECONDS", v)
		if err != nil {
			return Config{}, err
		}
		cfg.RestartWindow = duration
	}
	if v, ok := os.LookupEnv("RESILOPS_COOLDOWN_SECONDS"); ok {
		duration, err := parsePositiveSeconds("RESILOPS_COOLDOWN_SECONDS", v)
		if err != nil {
			return Config{}, err
		}
		cfg.Cooldown = duration
	}
	if len(cfg.TargetNamespaces) == 0 {
		return Config{}, fmt.Errorf("RESILOPS_TARGET_NAMESPACES must contain at least one namespace")
	}
	return cfg, nil
}

func parsePositiveSeconds(name, value string) (time.Duration, error) {
	seconds, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	const maxSeconds = int64(1<<63-1) / int64(time.Second)
	if seconds <= 0 || seconds > maxSeconds {
		return 0, fmt.Errorf("%s: must be a positive duration representable by time.Duration", name)
	}
	return time.Duration(seconds) * time.Second, nil
}

// DryRunFromEnv parses RESILOPS_DRY_RUN without silently treating invalid
// values as permission to perform recovery actions.
func DryRunFromEnv() (bool, error) {
	value, ok := os.LookupEnv("RESILOPS_DRY_RUN")
	if !ok {
		return false, nil
	}
	dryRun, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("RESILOPS_DRY_RUN: %w", err)
	}
	return dryRun, nil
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
