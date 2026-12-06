# ResilOps for Kubernetes (Go)

[![CI status for dev](https://github.com/Ssaiyajin/k8s-resilops-go/actions/workflows/pipeline.yml/badge.svg?branch=dev)](https://github.com/Ssaiyajin/k8s-resilops-go/actions/workflows/pipeline.yml)

CI runs on pushes to `main` and `dev`, and on pull requests to `main`. The badge shows the latest workflow status for `dev`.

ResilOps is a Kubernetes controller that observes opted-in workloads, reports persistent image and configuration failures, and triggers a normal Deployment rollout after repeated crash-loop restarts. It does not delete individual pods.

## Architecture

```mermaid
flowchart LR
    pod[Opted-in Pod] -->|watch and inspect status| controller[ResilOps controller]
    controller -->|validate owner and patch pod template| deployment[Deployment API]
    controller <-->|cooldowns and restart observations| state[resilops-state ConfigMap]
    controller -->|Warning Events| events[Kubernetes Events]
    controller -->|:8000/metrics| metrics[resilops-metrics Service]
    prometheus[Prometheus] -->|scrape| metrics
    grafana[Grafana dashboard] -->|query| prometheus
    controller -->|leader election| lease[resilops-leader Lease]
```

The controller watches only configured namespaces. Kubernetes RBAC grants workload permissions within each watched namespace and state/leader-election permissions in `resilops-system`; it does not use cluster-wide write access.

## Recovery behavior

A recovery action requires all of the following:

- The pod is in `RESILOPS_TARGET_NAMESPACES` (default: `default`) and not in `RESILOPS_IGNORED_NAMESPACES`.
- The pod template is opted in with `resilops.io/enabled: "true"`.
- A container is waiting with reason `CrashLoopBackOff`.
- At least five restart-count increases have been observed within ten minutes. The threshold and observation window are configurable.
- The pod belongs to a current ReplicaSet controlled by a current Deployment whose pod template is also opted in.
- The Deployment is not in its cooldown period, and the pod is not terminating.

The controller patches `resilops.io/restarted-at` on the Deployment's pod template. Kubernetes carries out the rollout using the Deployment's configured strategy. Image and configuration failures (`ImagePullBackOff`, `ErrImagePull`, `InvalidImageName`, and `CreateContainerConfigError`) produce a Warning Event and are not restarted.

The first observed restart count for each pod/container is a baseline; only later increases count. Kubernetes does not retain timestamps for individual restarts, so the rolling observation window is best-effort if the controller misses an event. Restart observations and cooldowns are persisted in the `resilops-state` ConfigMap across controller restarts. Restart observations expire after the configured window, keeping old pod records from accumulating indefinitely. A failed initial state read blocks recovery actions and is retried on a later pod event.

The shipped controller Deployment enables dry-run. In dry-run mode, the controller logs a proposed rollout but does not patch the Deployment, record a cooldown, or emit a restart Event.

## Opt in a workload

Add the annotation to the Deployment's pod template:

```yaml
spec:
  template:
    metadata:
      annotations:
        resilops.io/enabled: "true"
```

The [crasher example](examples/crasher.yaml) repeatedly exits. The [bad-image example](examples/bad-image.yaml) demonstrates a stuck pod that should be reported but not rolled out. These examples intentionally create unhealthy workloads; use a development cluster.

## Configuration

Configuration is supplied through environment variables:

| Variable | Application default | Description |
| --- | --- | --- |
| `RESILOPS_TARGET_NAMESPACES` | `default` | Comma-separated namespaces to watch. |
| `RESILOPS_IGNORED_NAMESPACES` | `kube-system,local-path-storage` | Namespaces that are always skipped. |
| `RESILOPS_RESTART_THRESHOLD` | `5` | Observed restart-count increases needed for recovery. |
| `RESILOPS_RESTART_WINDOW_SECONDS` | `600` | Rolling observation window for restart increases. |
| `RESILOPS_COOLDOWN_SECONDS` | `300` | Minimum time between rollouts of one Deployment. |
| `RESILOPS_DRY_RUN` | `false` | Log proposed rollouts without changing Deployments. |
| `RESILOPS_NAMESPACE` | `resilops-system` | Namespace for the state ConfigMap and leader-election Lease. |
| `RESILOPS_METRICS_PORT` | `8000` | Prometheus metrics listener port. |
| `RESILOPS_LEADER_ELECT` | `true` | Set to `false` only for isolated local development. |

The deployment manifest overrides `RESILOPS_DRY_RUN` to `true`. The controller exits on an invalid boolean value rather than silently treating a typo as permission to perform recovery actions. Thresholds and durations must be positive integers, and at least one target namespace must be configured.

The included RBAC covers workloads in `default` and controller state in `resilops-system`. For each additional target namespace, create an equivalent `resilops-workloads` Role and RoleBinding in that namespace, bound to the `resilops` ServiceAccount in `resilops-system`. Grant only Pod `get/list/watch`, ReplicaSet `get`, Deployment `get/patch`, and Event `create/patch` permissions there. Do not replace these namespace-scoped grants with cluster-wide Deployment write access.

## Metrics and dashboard

Metrics are exposed on port `8000` at `/metrics`. Liveness and readiness are exposed on port `8080` at `/healthz` and `/readyz`.

| Metric | Type | Meaning |
| --- | --- | --- |
| `resilops_deployments_restarted_total{namespace}` | counter | Deployment rollouts triggered by the controller. |
| `resilops_rule_evaluations_total{result}` | counter | Evaluations by outcome: ignore, skip, report, error, cooldown, dry_run, restart, or state_error. |
| `resilops_errors_total{operation}` | counter | Failed state load/save, owner resolution, or rollout operations. |
| `resilops_pods_stuck_reported_total{reason}` | counter | Pods reported with an image or configuration failure. |
| `resilops_cooldown_owners` | gauge | Deployment cooldowns currently active. |

![ResilOps Grafana dashboard](dashboards/grafana-dashboard-screenshot.png)

*Captured from a local Grafana deployment; metric values reflect the time of capture.*

The dashboard source is [grafana-dashboard.json](dashboards/grafana-dashboard.json). The root Kustomize configuration generates a ConfigMap from this file, so edits to the dashboard are reflected on the next deployment.

## Install

The supplied Kustomize configuration deploys the controller, Prometheus, and Grafana. The Grafana image is built from pinned upstream Grafana source, updates the OpenFGA dependency, applies a compatibility patch for OpenFGA's logger interface, and uses the upstream Ubuntu slim image; the dashboard only requires Grafana's built-in Prometheus datasource. The Grafana admin username is `resilops-admin`.

For a local Kind installation, follow [Run locally with kind](#run-locally-with-kind). CI scans the custom Grafana image and publishes it to `ghcr.io/ssaiyajin/k8s-resilops-go-grafana` on pushes to `main`.

### Grafana password and access

```powershell
kubectl apply -f deploy/00-namespace.yaml
.\scripts\set-grafana-admin-password.ps1
```

The helper defaults to the `kind-resilops` context, checks that the context and namespace exist, and prompts for a hidden password of at least 12 characters. Override the context explicitly when needed, for example `.\scripts\set-grafana-admin-password.ps1 -Context kind-dev`. It stores the password in the `grafana-admin` Secret and restarts Grafana if it is already deployed. Never pass the password on the command line or commit a Secret manifest containing it.

Kubernetes Secrets are base64-encoded, not encrypted by default. Configure encryption at rest and restrict Secret access in production. The sample Grafana and Prometheus services are `ClusterIP` only; Grafana is not exposed through an Ingress or LoadBalancer.

Grafana and Prometheus are internal `ClusterIP` services. Access Grafana locally with:

```powershell
kubectl -n resilops-monitoring port-forward service/grafana 3000:3000
```

Open `http://localhost:3000` and sign in as `resilops-admin` with the password entered in PowerShell. Press Ctrl+C in the terminal to stop port-forwarding.

The controller ships in dry-run mode. Only turn recovery on after verifying the opt-in annotations, namespace-scoped RBAC, restart threshold, and cooldown:

```powershell
kubectl -n resilops-system set env deployment/resilops RESILOPS_DRY_RUN=false
```

Prometheus data and Grafana's local database use `emptyDir` volumes and are lost when their pods are replaced. The provisioned dashboard and datasource are recreated from manifests. The sample manifests are a self-contained starting point; production deployments should use durable storage, set an appropriate retention policy, pin images by digest, and manage image updates and credentials through the cluster's release process.

## Security

- The dedicated `resilops-system` and `resilops-monitoring` namespaces enforce the Kubernetes `restricted` Pod Security Standard.
- Workloads run as non-root with a runtime-default seccomp profile, read-only root filesystem, no privilege escalation, and all Linux capabilities dropped.
- The controller ServiceAccount is limited to namespace-scoped workload access plus state and leader-election access in `resilops-system`. Prometheus and Grafana do not mount ServiceAccount tokens.
- NetworkPolicies restrict controller metrics ingress to Prometheus and Prometheus UI ingress to Grafana. Health probes remain reachable. NetworkPolicies require a CNI that enforces them.
- Grafana requires a separately managed admin Secret, disables anonymous access and sign-up, and is not exposed through an Ingress or LoadBalancer. Do not expose it without TLS and an appropriate authentication layer.
- Prometheus and Grafana base images are pinned by version and digest, and the Grafana source revision is pinned in `Dockerfile.grafana`. The sample manifests use published `latest` image tags for convenient installation; production releases should replace them with immutable image digests.
- The local password helper targets the named Kind context by default, validates Kubernetes object names before generating a Secret manifest, and rejects passwords shorter than 12 characters.
- CI runs `govulncheck`, Go tests and vet, and Trivy scans for the controller, Prometheus, and custom minimal Grafana image.

For production, review these manifests against your cluster's security policies, storage requirements, and network setup.

## Run locally with kind

You need Docker, [kind](https://kind.sigs.k8s.io/), kubectl, and PowerShell.

For a fresh cluster, create it once. If `resilops` already appears in `kind get clusters`, skip only the creation command below. If the controller and monitoring stack are already installed, use the update steps instead.

```powershell
kind create cluster --name resilops
kubectl config use-context kind-resilops
docker build -t resilops:dev .
docker build -f Dockerfile.grafana -t resilops-grafana:local .
kind load docker-image resilops:dev --name resilops
kind load docker-image resilops-grafana:local --name resilops
kubectl apply -f deploy/00-namespace.yaml
.\scripts\set-grafana-admin-password.ps1
kubectl apply -k .
kubectl -n resilops-system patch deployment resilops --type=json -p='[{"op":"replace","path":"/spec/template/spec/containers/0/imagePullPolicy","value":"IfNotPresent"}]'
kubectl -n resilops-system set image deployment/resilops controller=resilops:dev
kubectl -n resilops-monitoring set image deployment/grafana grafana=resilops-grafana:local
kubectl -n resilops-system rollout status deployment/resilops --timeout=180s
kubectl -n resilops-monitoring rollout status deployment/grafana --timeout=180s
kubectl -n resilops-monitoring rollout status deployment/prometheus --timeout=180s
```

The commands assume the `kind-resilops` context is active. The local controller image is built and loaded into Kind so the cluster does not try to pull `resilops:dev` from a remote registry. Grafana's custom image build compiles Grafana from source and may take several minutes on the first run. The controller deployment defaults to dry-run; the image update commands above do not enable recovery.

### Apply code and dashboard changes to an existing Kind cluster

Rebuild and load only the image that changed. After a controller change:

```powershell
docker build -t resilops:dev .
kind load docker-image resilops:dev --name resilops
kubectl -n resilops-system patch deployment resilops --type=json -p='[{"op":"replace","path":"/spec/template/spec/containers/0/imagePullPolicy","value":"IfNotPresent"}]'
kubectl -n resilops-system set image deployment/resilops controller=resilops:dev
kubectl -n resilops-system rollout restart deployment/resilops
kubectl -n resilops-system rollout status deployment/resilops --timeout=180s
```

After a Grafana image change, rebuild/load the custom image and restart Grafana. A dashboard JSON-only change does not require rebuilding Grafana; applying Kustomize generates a new dashboard ConfigMap and updates the Deployment:

```powershell
docker build -f Dockerfile.grafana -t resilops-grafana:local .
kind load docker-image resilops-grafana:local --name resilops
kubectl -n resilops-monitoring set image deployment/grafana grafana=resilops-grafana:local
kubectl apply -k .
kubectl -n resilops-monitoring rollout restart deployment/grafana
kubectl -n resilops-monitoring rollout status deployment/grafana --timeout=180s
```

When only the dashboard JSON changes, run `kubectl apply -k .` and wait for the Grafana rollout. When only the admin password changes, run the password helper; it updates the Secret and restarts Grafana itself. Replacing Grafana loses its `emptyDir` database, but the dashboard is reprovisioned.

### Troubleshoot a local rollout

Check the selected context, node, pods, and logs before deleting anything:

```powershell
kubectl config current-context
kubectl get nodes
kubectl -n resilops-monitoring get pods -o wide
kubectl -n resilops-monitoring describe deployment grafana
kubectl -n resilops-monitoring logs deployment/grafana --tail=100
```

If `kubectl` reports API timeouts or a lost watch connection, first check `docker ps` and retry `kubectl get --raw=/readyz`. As a last resort on this local Kind cluster, restart the control-plane container, then wait for the node and API to recover. This interrupts all workloads in the local cluster:

```powershell
docker restart --timeout 30 resilops-control-plane
kubectl wait --for=condition=Ready node/resilops-control-plane --timeout=180s
kubectl get --raw=/readyz
```

Once the API is responsive, `kubectl rollout status` will show whether the Deployment has created a ready replacement. If an old pod remains stuck terminating after the new pod is ready, inspect its owner/ReplicaSet and delete only that specific old pod; the Deployment manages the replacement. Avoid force-deleting all Grafana pods.

To test recovery:

```powershell
kubectl -n resilops-system set env deployment/resilops RESILOPS_DRY_RUN=false
kubectl apply -f examples/crasher.yaml
kubectl apply -f examples/bad-image.yaml
kubectl -n resilops-system logs deployment/resilops -f
kubectl get events -A --field-selector reason=DeploymentRestarted
kubectl get events -A --field-selector reason=PodStuck
```

The crash-looping workload must first establish its baseline and then observe the configured number of additional restarts within the window. Verify a rollout by checking the Deployment's `resilops.io/restarted-at` pod-template annotation. To verify persistence, confirm `resilops-state` contains the Deployment cooldown, restart the controller, and confirm a second qualifying pod for the same Deployment does not trigger a rollout before cooldown expiry.

After testing, restore dry-run and remove the intentionally unhealthy examples. Delete the cluster only if it is dedicated to this test:

```powershell
kubectl -n resilops-system set env deployment/resilops RESILOPS_DRY_RUN=true
kubectl delete -f examples/crasher.yaml --ignore-not-found
kubectl delete -f examples/bad-image.yaml --ignore-not-found
kind delete cluster --name resilops
```

## Development

```sh
go test ./...
go test -race -cover ./...
go vet ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
kubectl kustomize .
```

The race detector requires CGO and a C compiler on Windows; the GitHub Actions Linux runner executes this command. Unit tests cover policy decisions, rolling restart observations and expiry, ConfigMap migration and update behavior, Deployment ownership validation, dry-run, cooldown, and state restoration. The GitHub Actions Kind workflow exercises recovery, cooldown persistence, Prometheus scraping, and Grafana dashboard provisioning.

## Author ✨

[](https://github.com/Ssaiyajin/careerops/tree/dev#author-)

**Nihar Sawant** – DevOps & Software Engineer, interested in **automation, cloud, and machine learning**.
