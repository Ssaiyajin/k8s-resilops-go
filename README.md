# k8s-resilops-go

A small Kubernetes controller written in Go. It watches pods, decides what to do with each one, and can delete pods that are stuck so their owner recreates them. It is a Go port of my Python k8s-resilops project.

## How it works

For every pod event the reconciler calls `Decide`, which returns one of three actions:

- `report`: the pod is stuck, the controller logs it and leaves it alone
- `skip`: the pod is crash-looping, the controller logs it and leaves it alone
- `delete`: the controller deletes the pod so its owner (Deployment, ReplicaSet and so on) creates a fresh one

After a delete, the owner goes on a cooldown so one workload is not deleted over and over. The cooldown is stored in a ConfigMap (`resilops-state` in the controller's namespace), so it survives a controller restart.

Dry run is on by default in the shipped manifests. In dry run the controller only logs what it would have deleted.

## Decision rules

For each pod, in this order:

1. Ignored: the pod is in an ignored namespace (default `kube-system` and `local-path-storage`) or is already being deleted.
2. Report: a container is waiting on `ImagePullBackOff`, `ErrImagePull`, `InvalidImageName` or `CreateContainerConfigError`. A replacement pod would fail the same way, so the pod is never deleted.
3. Ignored: no container is in `CrashLoopBackOff`, or its restart count is below the threshold (default 3).
4. Skip: the pod is crash-looping but has no owner, or its owner was acted on within the cooldown (default 5 minutes).
5. Delete: crash-looping at or above the threshold, has an owner, and the owner is not in cooldown. The owner recreates the pod.


## Configuration

All settings are environment variables.

| Variable | Meaning |
| --- | --- |
| `RESILOPS_DRY_RUN` | `true` logs deletes without doing them |
| `RESILOPS_RESTART_THRESHOLD` | restart count used by the decision logic |
| `RESILOPS_COOLDOWN_SECONDS` | how long an owner is left alone after a delete |
| `RESILOPS_IGNORED_NAMESPACES` | namespaces the controller never touches |
| `RESILOPS_NAMESPACE` | namespace for the state ConfigMap, default `resilops-system` |
| `RESILOPS_METRICS_PORT` | metrics port, default `8000` |

## Metrics

Metrics are served on port 8000 at `/metrics`. Besides the standard controller-runtime metrics there is one custom counter:

A Grafana dashboard is in `dashboards/grafana-dashboard.json`. Import it and pick your Prometheus data source.

- `resilops_pod_actions_total{action}` with the values `report`, `skip`, `delete` and `delete_dry_run`

Health is served on port 8080 at `/healthz`.

## Run it on kind

You need Docker, kind and kubectl.

```
kind create cluster --name resilops
docker build -t resilops:dev .
kind load docker-image resilops:dev --name resilops
kubectl apply -f deploy/
kubectl -n resilops-system set image deployment/resilops controller=resilops:dev
kubectl -n resilops-system patch deployment resilops --type=json -p '[{"op":"add","path":"/spec/template/spec/containers/0/imagePullPolicy","value":"IfNotPresent"}]'
kubectl -n resilops-system rollout status deployment/resilops
kubectl -n resilops-system logs deployment/resilops -f
```
To remove everything when you're done:

```
kind delete cluster --name resilops
```

The manifests in `deploy/` create the namespace, a service account, and RBAC. The controller can get, list, watch and delete pods cluster-wide, and can read and write ConfigMaps only in its own namespace. Leader election is on, so only one replica acts at a time. Set `RESILOPS_LEADER_ELECT` to `false` to turn it off for local runs.

To let it delete for real, set `RESILOPS_DRY_RUN` to `"false"` in `deploy/20-deployment.yaml`.

## Development

```
go vet ./...
go test ./...
```

GitHub Actions runs gofmt, `go mod tidy`, vet and tests on every push. It also builds the image and scans it with Trivy, and publishes to GHCR from `main`.

## Status

Done: decision logic, reconciler, persistent cooldown, metrics,end-to-end test on kind, deploy manifests, CI and image build.
