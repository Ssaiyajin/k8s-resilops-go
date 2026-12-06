package resilops

import (
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Action is what the controller should do with a pod.
type Action string

const (
	// ActionIgnore leaves the pod unchanged without reporting it.
	ActionIgnore Action = "ignore"
	// ActionSkip leaves the pod unchanged because recovery is not safe.
	ActionSkip Action = "skip"
	// ActionReport records a problem that recovery cannot resolve.
	ActionReport Action = "report"
	// ActionRestart triggers a rollout of the pod's owning Deployment.
	ActionRestart Action = "restart"
)

const (
	// OptInAnnotation enables recovery for a workload's pod template.
	OptInAnnotation = "resilops.io/enabled"
	// RestartAnnotation records a controller-triggered Deployment rollout.
	RestartAnnotation = "resilops.io/restarted-at"
)

// Decision is the verdict for one pod.
type Decision struct {
	Action    Action
	Reason    string
	Container string
	Restarts  int32
}

// Config contains the controller's namespace and recovery policy.
type Config struct {
	TargetNamespaces  map[string]bool
	IgnoredNamespaces map[string]bool
	RestartThreshold  int32
	RestartWindow     time.Duration
	Cooldown          time.Duration
}

// DefaultConfig returns the controller's default recovery settings.
func DefaultConfig() Config {
	return Config{
		TargetNamespaces: map[string]bool{
			"default": true,
		},
		IgnoredNamespaces: map[string]bool{
			"kube-system":        true,
			"local-path-storage": true,
		},
		RestartThreshold: 5,
		RestartWindow:    10 * time.Minute,
		Cooldown:         5 * time.Minute,
	}
}

// Pods stuck on these reasons are reported, never restarted, because a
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

// ControllerOwner returns the pod owner reference marked as its controller.
func ControllerOwner(pod *corev1.Pod) *metav1.OwnerReference {
	if len(pod.OwnerReferences) == 0 {
		return nil
	}
	for i := range pod.OwnerReferences {
		if pod.OwnerReferences[i].Controller != nil && *pod.OwnerReferences[i].Controller {
			return &pod.OwnerReferences[i]
		}
	}
	return nil
}

// IsOptedIn reports whether the workload explicitly enables recovery.
func IsOptedIn(annotations map[string]string) bool {
	return strings.EqualFold(annotations[OptInAnnotation], "true")
}

// Decide applies the pod-level policy without making Kubernetes API calls.
func Decide(pod *corev1.Pod, cfg Config, recentRestarts map[string]int) Decision {
	if !cfg.TargetNamespaces[pod.Namespace] || cfg.IgnoredNamespaces[pod.Namespace] ||
		pod.DeletionTimestamp != nil || !IsOptedIn(pod.Annotations) {
		return Decision{Action: ActionIgnore}
	}

	if container, reason, ok := findStuck(pod); ok {
		return Decision{Action: ActionReport, Reason: reason, Container: container}
	}

	for _, status := range pod.Status.ContainerStatuses {
		if waitingReason(status) != "CrashLoopBackOff" ||
			recentRestarts[status.Name] < int(cfg.RestartThreshold) {
			continue
		}
		owner := ControllerOwner(pod)
		if owner == nil || owner.Kind != "ReplicaSet" {
			return Decision{
				Action:    ActionSkip,
				Reason:    "crash-looping pod is not owned by a ReplicaSet",
				Container: status.Name,
				Restarts:  int32(recentRestarts[status.Name]),
			}
		}
		return Decision{
			Action:    ActionRestart,
			Container: status.Name,
			Restarts:  int32(recentRestarts[status.Name]),
		}
	}
	return Decision{Action: ActionIgnore}
}
