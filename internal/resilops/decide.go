package resilops

import (
	"time"

	corev1 "k8s.io/api/core/v1"
)

// Action is what the controller should do with a pod.
type Action string

const (
	ActionIgnore Action = "ignore"
	ActionSkip   Action = "skip"
	ActionReport Action = "report"
	ActionDelete Action = "delete"
)

// Decision is the verdict for one pod.
type Decision struct {
	Action    Action
	Reason    string
	Container string
	Restarts  int32
}

// Config holds the settings that decide() reads.
type Config struct {
	IgnoredNamespaces map[string]bool
	RestartThreshold  int32
	Cooldown          time.Duration
}

func DefaultConfig() Config {
	return Config{
		IgnoredNamespaces: map[string]bool{
			"kube-system":        true,
			"local-path-storage": true,
		},
		RestartThreshold: 3,
		Cooldown:         5 * time.Minute,
	}
}

// Pods stuck on these reasons are reported, never deleted, because a
// replacement pod would fail the same way.
var stuckReasons = map[string]bool{
	"ImagePullBackOff":           true,
	"ErrImagePull":               true,
	"InvalidImageName":           true,
	"CreateContainerConfigError": true,
}

func waitingReason(cs corev1.ContainerStatus) string {
	if cs.State.Waiting == nil {
		return ""
	}
	return cs.State.Waiting.Reason
}

// findCrashLoop returns the container name and restart count of the first
// container in CrashLoopBackOff. The last value says whether one was found.
func findCrashLoop(pod *corev1.Pod) (string, int32, bool) {
	for _, cs := range pod.Status.ContainerStatuses {
		if waitingReason(cs) == "CrashLoopBackOff" {
			return cs.Name, cs.RestartCount, true
		}
	}
	return "", 0, false
}

// findStuck returns the container name and reason of the first container
// stuck on an image or configuration problem.
func findStuck(pod *corev1.Pod) (string, string, bool) {
	for _, cs := range pod.Status.ContainerStatuses {
		reason := waitingReason(cs)
		if stuckReasons[reason] {
			return cs.Name, reason, true
		}
	}
	return "", "", false
}

func ownerUID(pod *corev1.Pod) (string, bool) {
	if len(pod.OwnerReferences) == 0 {
		return "", false
	}
	return string(pod.OwnerReferences[0].UID), true
}

func inCooldown(uid string, lastAction map[string]time.Time, now time.Time, cooldown time.Duration) bool {
	last, ok := lastAction[uid]
	return ok && now.Sub(last) < cooldown
}

// Decide says what to do with a pod. It never talks to the cluster, and it
// takes the current time as an argument so tests do not depend on the clock.
func Decide(pod *corev1.Pod, cfg Config, lastAction map[string]time.Time, now time.Time) Decision {
	if cfg.IgnoredNamespaces[pod.Namespace] || pod.DeletionTimestamp != nil {
		return Decision{Action: ActionIgnore}
	}

	if container, reason, ok := findStuck(pod); ok {
		return Decision{Action: ActionReport, Reason: reason, Container: container}
	}

	container, restarts, ok := findCrashLoop(pod)
	if !ok || restarts < cfg.RestartThreshold {
		return Decision{Action: ActionIgnore}
	}

	uid, hasOwner := ownerUID(pod)
	if !hasOwner {
		return Decision{
			Action:    ActionSkip,
			Reason:    "crash-looping but has no owner, leaving it alone",
			Container: container,
			Restarts:  restarts,
		}
	}
	if inCooldown(uid, lastAction, now, cfg.Cooldown) {
		return Decision{
			Action:    ActionSkip,
			Reason:    "crash-looping, owner is in cooldown",
			Container: container,
			Restarts:  restarts,
		}
	}
	return Decision{Action: ActionDelete, Container: container, Restarts: restarts}
}
