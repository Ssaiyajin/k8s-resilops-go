# k8s-resilops-go

ResilOps is a Kubernetes self-healing controller implemented in Go. It watches opted-in pods, tracks observed restart-count increases, and triggers a normal Deployment rollout when repeated crash loops cross a configurable threshold. It does not delete individual pods.

## Recovery behavior

The controller considers a pod only when all of the following hold:

- Its namespace is in `RESILOPS_TARGET_NAMESPACES` (default: `default`) and not in `RESILOPS_IGNORED_NAMESPACES`.
- The pod template has `resilops.io/enabled: "true"`.
- A container is waiting with reason `CrashLoopBackOff`.
- At least five restart-count increases have been observed within the last ten minutes (both values are configurable).
- The pod is owned by a current ReplicaSet, which in turn is owned by a current Deployment.
- The Deployment template also has `resilops.io/enabled: "true"`.
- The Deployment is not in its five-minute cooldown.
- The pod is not terminating.

The controller patches `resilops.io/restarted-at` on the Deployment's pod template. Kubernetes then performs the rollout using the Deployment's normal strategy. Image and configuration failures (`ImagePullBackOff`, `ErrImagePull`, `InvalidImageName`, and `CreateContainerConfigError`) are reported with a Warning Event and are never restarted.

Restart counts are cumulative, so the first observation of each pod/container is a baseline. Only subsequent increases count toward the rolling window. If the controller misses an event, Kubernetes does not provide timestamps for individual restarts; the observation window is therefore best-effort. Restart observations and Deployment cooldowns are persisted in the `resilops-state` ConfigMap, including across controller restarts. A failed initial state read blocks recovery actions and is retried on the next pod event.

Dry-run logs a would-be rollout without patching the Deployment, recording a cooldown, or emitting a restart Event. The shipped Deployment manifest enables dry-run by default; set `RESILOPS_DRY_RUN` to `"false"` to activate recovery.

## Opt in a workload

Set the annotation on the Deployment's pod template (not only on the Deployment object):

```yaml
spec:
  template:
    metadata:
      annotations:
        resilops.io/enabled: "true"
```

The [crasher example](examples/crasher.yaml) is opted in and exits repeatedly. The [bad-image example](examples/bad-image.yaml) demonstrates a stuck pod that should be reported but not rolled out. These examples intentionally create unhealthy workloads; use a development cluster.

## Configuration

Configuration is supplied through environment variables:

| Variable | Default | Description |
| --- | --- | --- |
| `RESILOPS_TARGET_NAMESPACES` | `default` | Comma-separated namespaces to watch and evaluate. |
| `RESILOPS_IGNORED_NAMESPACES` | `kube-system,local-path-storage` | Comma-separated namespaces always skipped. |
| `RESILOPS_RESTART_THRESHOLD` | `5` | Observed restart-count increases required for recovery. |
| `RESILOPS_RESTART_WINDOW_SECONDS` | `600` | Rolling window for observed restart increases. |
| `RESILOPS_COOLDOWN_SECONDS` | `300` | Minimum time between rollouts of the same Deployment. |
| `RESILOPS_DRY_RUN` | `false` | Log would-be rollouts instead of changing Deployments. |
| `RESILOPS_NAMESPACE` | `resilops-system` | Namespace containing the state ConfigMap and leader-election Lease. |
| `RESILOPS_METRICS_PORT` | `8000` | Prometheus metrics port. |
| `RESILOPS_LEADER_ELECT` | `true` | Set to `false` only for isolated local development. |

Threshold and duration values must be positive integers. At least one target namespace must be configured.

The cache watches only configured target namespaces. RBAC is namespace-scoped: `deploy/10-rbac.yaml` grants access to the default workload namespace and state in `resilops-system`. For each additional target namespace, create an equivalent `resilops-workloads` Role and RoleBinding in that namespace, binding to the `resilops` ServiceAccount in `resilops-system`. The workload Role needs Pod `get/list/watch`, ReplicaSet `get`, Deployment `get/patch`, and Event `create/patch`. Do not replace these namespace-scoped grants with cluster-wide Deployment write access.

## Metrics and Events

Metrics are exposed at `:8000/metrics`; health is exposed at `:8080/healthz`.

| Metric | Type | Meaning |
| --- | --- | --- |
| `resilops_deployments_restarted_total{namespace}` | counter | Deployment rollout restarts triggered. |
| `resilops_rule_evaluations_total{result}` | counter | Evaluations by outcome: ignore, skip, report, error, cooldown, dry_run, restart, or state_error. |
| `resilops_errors_total{operation}` | counter | Failed state load/save, owner resolution, or rollout operations. |
| `resilops_pods_stuck_reported_total{reason}` | counter | Pods reported as stuck, once per pod while the controller is running. |
| `resilops_cooldown_owners` | gauge | Deployment cooldowns currently active. |

The Grafana dashboard JSON is at [dashboards/grafana-dashboard.json](dashboards/grafana-dashboard.json). Kubernetes Warning Events use reasons `PodStuck` and `DeploymentRestarted`.

## Run locally with kind

You need Docker, [kind](https://kind.sigs.k8s.io/), and kubectl.

```sh
kind create cluster --name resilops
docker build -t resilops:dev .
kind load docker-image resilops:dev --name resilops
kubectl apply -f deploy/
kubectl -n resilops-system set image deployment/resilops controller=resilops:dev
kubectl -n resilops-system patch deployment resilops --type=json -p='[{"op":"add","path":"/spec/template/spec/containers/0/imagePullPolicy","value":"IfNotPresent"}]'
kubectl -n resilops-system rollout status deployment/resilops
```

To test recovery, disable dry-run and apply the example workloads:

```sh
kubectl -n resilops-system set env deployment/resilops RESILOPS_DRY_RUN=false
kubectl apply -f examples/crasher.yaml
kubectl apply -f examples/bad-image.yaml
kubectl -n resilops-system logs deployment/resilops -f
kubectl get events -A --field-selector reason=DeploymentRestarted
kubectl get events -A --field-selector reason=PodStuck
```

The crash-looping workload must first establish its baseline and then observe the configured number of additional restarts within the window. Verify the rollout by checking the Deployment's `resilops.io/restarted-at` pod-template annotation. Check cooldown persistence by confirming `resilops-state` contains the Deployment cooldown before restarting the controller, then restart the controller and verify a second qualifying pod for the same Deployment does not trigger a rollout before cooldown expiry.

Clean up with:

```sh
kubectl delete -f examples/crasher.yaml --ignore-not-found
kubectl delete -f examples/bad-image.yaml --ignore-not-found
kubectl delete -f deploy/
kind delete cluster --name resilops
```

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
```

The Go implementation includes unit tests for policy decisions, rolling restart observations, ConfigMap migration/update behavior, Deployment ownership validation, dry-run, cooldown, and state restoration. The GitHub Actions smoke workflow exercises the controller on kind.
