# APEX Load on Azure AKS — deployment & on-prem migration guide

## Overview

Production-grade manifests for running APEX Load on AKS with the full Azure
data platform: PostgreSQL Flexible Server, Azure Managed Redis (or legacy
Azure Cache for Redis), Blob Storage archives, Key Vault script secrets
(workload identity — no static tokens), a
KEDA-autoscaled generator fleet, and DNS-based fleet discovery.

Controller-loss fencing is mandatory. Follow the maintenance-window rollout
gate and acceptance drill in [Generator run supervision](../../../docs/ENTERPRISE_FLEET_AND_CAPACITY.md#generator-run-supervision)
when upgrading from a tokenless release.

The matching infrastructure lives in `deployments/azure/terraform` (see [Azure Terraform](#azure-terraform)).

```
                        ┌─ AKS (apexload namespace) ─────────────────────┐
  users ── Ingress ──▶  │  controller ×1 active (Deployment)             │
  (see lifecycle note)  │     │ gRPC, dns:// discovery of headless svc   │
                        │  generator ×2–50 (StatefulSet + KEDA)          │
                        │     └ dedicated "loadgen" node pool            │
                        └──────┬───────────┬───────────┬───────────┬─────┘
                               ▼           ▼           ▼           ▼
                          PostgreSQL    Redis     Blob Storage  Key Vault
                          (system of  (live state, (run         ({{secret.*}},
                           record)     WS fanout)   archives)    workload identity)
```

## How the Azure pieces map to APEX Load config

| Azure service | Env vars (set in ConfigMap/Secret here) | Auth |
|---|---|---|
| PostgreSQL Flexible Server | `APEXLOAD_STORE=postgres`, `APEXLOAD_DATABASE_URL` | password in Secret |
| Azure Managed Redis (default; or legacy Azure Cache for Redis retiring 2028-09-30) | `APEXLOAD_CACHE_BACKEND=redis`, `APEXLOAD_REDIS_URL` (`rediss://`, port `10000` for Managed Redis / `6380` for legacy Cache) | access key in Secret |
| Blob Storage | `APEXLOAD_ARCHIVE_BACKEND=azure_blob`, `APEXLOAD_ARCHIVE_CONTAINER`, `AZURE_STORAGE_ACCOUNT` | controller workload identity |
| Key Vault | `APEXLOAD_AZURE_KEY_VAULT_URL`, `APEXLOAD_AZURE_KEY_VAULT_AUTH=azure_identity`, controller-only `APEXLOAD_AZURE_KEY_VAULT_WRITE_ENABLED=true` | controller Secrets Officer; generator Secrets User |
| AKS headless DNS | `APEXLOAD_GENERATORS=dns://apexload-generator.apexload.svc.cluster.local:9090` | n/a |

The `dns://` scheme (also usable on-prem) makes the controller re-resolve the
headless service every `APEXLOAD_GENERATOR_DISCOVERY_INTERVAL` (default 15s),
so generators that KEDA adds or removes join/leave the fleet automatically —
no static pod list, no controller restart.

Audited Kubernetes restart controls are enabled by default through
`restart-controls.yaml`. Only the controller mounts a
default Kubernetes API token. Generator pods receive no Kubernetes API token or
restart RBAC; the workload-identity webhook separately injects its cloud-audience
token for Azure APIs. See
[Kubernetes restart controls](../../../docs/CLUSTERS_AND_CLOUD.md#kubernetes-restart-controls).

## Fresh deployment

1. **Provision** — `terraform apply` in `deployments/azure/terraform`, then
   `$(terraform output -raw kubeconfig_command)`.
2. **Images** — choose one image tag and use it for both the push and the
   render in step 5. The default make tag contains the build date, so it does
   not match the commit tag and can differ from one day to the next.
   ```bash
   TAG="$(git rev-parse --short HEAD)"
   make docker-push-acr ACR_NAME=<registry> VERSION="$TAG"
   ```
   This builds the controller and generator on this machine with BuildKit for
   `linux/amd64` and pushes them (or let CI do it; see
   `.github/workflows/deploy-aks.yml`). It needs Docker with buildx, the Azure
   CLI, and push permission on the registry. `az acr build` cannot build these
   Dockerfiles, because it does not use BuildKit. To build through private
   mirrors, see `deployments/ARTIFACTORY_BUILDS.md`. `VERSION`
   is also the version the product displays; the full commit is recorded
   separately.
3. **Configure** — prefer the render script below. If you edit manifests
   directly, replace the `CHANGE-ME` values in `configmap.yaml`,
   `kustomization.yaml` (ACR login server), and `controller-ingress.yaml`
   (hostname), using the Terraform outputs.
4. **Secrets** —
   ```bash
   kubectl create namespace apexload --dry-run=client -o yaml | kubectl apply -f -
   kubectl -n apexload create secret generic apexload-data-platform \
     --from-literal=APEXLOAD_DATABASE_URL="$(terraform output -raw apexload_database_url)" \
     --from-literal=APEXLOAD_REDIS_URL="$(terraform output -raw apexload_redis_url)" \
     --from-literal=APEXLOAD_GRPC_AUTH_TOKEN="$(openssl rand -hex 32)"
   ```
5. **Render + apply** — with the same `TAG` as step 2, and an installation ID
   that is unique to this deployment and stays the same on every later render:
   ```bash
   export APEXLOAD_FLEET_ID=aks-production-1
   scripts/render-aks-manifests.sh --output /tmp/apexload-aks.yaml --image-tag "$TAG"
   kubectl apply -f /tmp/apexload-aks.yaml
   ```
6. **Prometheus for KEDA** — the ScaledObject queries
   `http://prometheus-operated.monitoring.svc:9090`. Install
   kube-prometheus-stack (same as on-prem), then apply
   `kubectl apply -k deployments/k8s/aks-prometheus` if you want the
   Prometheus Operator `ServiceMonitor`. To use Azure Monitor managed
   Prometheus instead, set the workspace query endpoint and
   `keda_workload_identity_client_id` in `deployments/k8s/aks-azure-monitor`
   and apply that overlay.
7. **Smoke test** —
   ```bash
   kubectl -n apexload port-forward svc/apexload-controller 18080:8080 &
   ./deployments/k8s/smoke-test.sh   # runs a 20s two-group test end-to-end
   ```
   The script needs `curl` and `jq`. It uploads a one-request HTTP script,
   runs it on two groups until the run ends on its own, and passes only when
   the run ends `COMPLETE`, each group recorded transactions, and there were
   no errors. A run that ends `COMPLETE` with no transactions fails: the
   generators could not reach the target. The two groups are not pinned to
   different generator pods, so a pass does not prove every pod has egress.

   - **Target** — the default script requests `https://httpbin.org/get`. On a
     network where generators may not reach the public internet, point the
     smoke test at a URL the firewall or proxy allows:
     ```bash
     APEXLOAD_SMOKE_TARGET_URL=https://app.corp.example/healthz ./deployments/k8s/smoke-test.sh
     ```
     Set `APEXLOAD_SMOKE_EXPECT_STATUS` when that URL does not return 200.
     The URL must not carry a user name or password, and it must answer
     within the script's 5-second response-time limit.
   - **Secured controller** — set `APEXLOAD_BEARER_TOKEN` or `APEXLOAD_API_KEY`
     (the variables `apexctl` reads) for an account that may create and run
     tests, and `APEXLOAD_SMOKE_PROJECT_ID` for its project.
   - **HA or scale-out** — a port-forward to `svc/apexload-controller` can land
     on a controller that is not the execution leader, which answers 503. Set
     `APEXLOAD_CONTROLLER_URL` to the ingress URL so the request reaches the
     active controller.
   - `APEXLOAD_SMOKE_DURATION`, `APEXLOAD_SMOKE_TIMEOUT`,
     `APEXLOAD_SMOKE_MIN_TRANSACTIONS` and `APEXLOAD_SMOKE_MAX_ERRORS` adjust
     the run length, the wait, and the pass thresholds. Keep the timeout
     (180 seconds by default) longer than the duration.

## Migrating from on-prem Kubernetes

The on-prem manifests (`deployments/k8s/onprem`, `onprem-ha`) and these AKS manifests
run the same images with the same env contract, so migration is configuration
+ data movement, not a re-platform.

### 1. Stand up AKS alongside on-prem (no cutover yet)

Run the fresh-deployment steps above. Both environments can run concurrently;
nothing in APEX Load assumes a single installation.

### 2. Migrate the database

* **On-prem PostgreSQL → Azure PostgreSQL** (typical enterprise setup). The
  on-prem database must already be at this release's baseline schema (a
  database this release created): a database an earlier build created is not
  upgraded, and the AKS controller refuses a restore of it at startup without
  changing it (see
  [Upgrade And Migration Policy](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#upgrade-and-migration-policy)).
  Run the same build on both sides.
  ```bash
  pg_dump --no-owner --no-privileges -Fc "$ONPREM_DSN" -f apexload.dump
  pg_restore --no-owner --no-privileges -d "$(terraform output -raw apexload_database_url)" apexload.dump
  ```
  Scale the controller to 0 replicas first (`kubectl scale deploy/apexload-controller --replicas=0`
  on-prem) so no writes land mid-dump. The Azure connection requires
  `sslmode=require` (already in the DSN output).
* **On-prem SQLite → Azure PostgreSQL**: there is no automated converter.
  Recommended: start the AKS controller against the empty PostgreSQL database
  (it builds the schema on first boot) and move scripts across via
  the API (`GET /api/v1/scripts/{id}/download` → `POST /api/v1/scripts`) or
  the GitHub integration (push from on-prem, import on AKS). Historical run
  rows can stay on the on-prem instance until its retention window lapses.

### 3. Migrate run-evidence archives

On-prem archives live under `APEXLOAD_ARCHIVE_DIR` (filesystem backend).
Upload them into the Blob container under the configured prefix:

```bash
azcopy login --login-type=azcli
azcopy copy "$ONPREM_ARCHIVE_DIR/*" \
  "https://$(terraform output -raw storage_account_name).blob.core.windows.net/apexload-archives/production/run-evidence/" \
  --recursive
```

The controller materializes archives from Blob on demand. After copying,
open one historical run's report on AKS to confirm evidence resolves before
deleting the on-prem copies.

### 4. Migrate script secrets

Use Shared assets → Project secrets (`#/shared-assets?section=secrets`) to create or rotate
logical values. The controller writes them through workload identity; values
are never returned to the browser. Existing values can still be provisioned
out of band with `az keyvault secret set`.

Workload identity replaces any on-prem `APEXLOAD_SECRET_*` env plumbing — no
token rotation to manage. (`APEXLOAD_AZURE_KEY_VAULT_TOKEN` still works for
non-Azure-identity setups; `APEXLOAD_AZURE_KEY_VAULT_AUTH` selects
`token` / `azure_identity` / `auto`, and `APEXLOAD_AZURE_KEY_VAULT_SCOPE`
overrides the token audience for sovereign clouds.)

### 5. Cutover checklist

- [ ] AKS smoke test green (`deployments/k8s/smoke-test.sh`; set `APEXLOAD_SMOKE_TARGET_URL` to an allowed URL when generators may not reach the public internet)
- [ ] KEDA scaling observed: queue a large test, watch `kubectl -n apexload get scaledobject,pods -w`
- [ ] Fleet discovery: `GET /api/v1/system/services` lists all generator pods after a scale event
- [ ] Project Secrets reports a writable `azure_key_vault` provider and the
      controller identity has `Key Vault Secrets Officer`
- [ ] Auth: OIDC redirect URIs updated to the new ingress hostname (`APEXLOAD_ENV=production` refuses bypass auth)
- [ ] GitHub integration (if used): GHES webhook + OAuth callback URLs point at the new hostname
- [ ] CI pipelines (`apexctl run --api ...`) repointed at the new URL
- [ ] Dashboards/alerts scraping the new Prometheus
- [ ] DNS flipped; on-prem controller scaled to 0 (keep it for rollback until retention lapses)

### Rollback

Nothing destructive happens to the on-prem environment during migration. To
roll back, flip DNS back and scale the on-prem controller up; re-run the
database dump in the opposite direction if writes happened on AKS.

## Operational notes

- **Controller pods are disposable**: durable state is PostgreSQL + Blob +
  Redis; `/var/lib/apexload` is an emptyDir used for staging/exports only.
- **Controller replicas**: the AKS base keeps one controller. Use the `aks-ha`
  overlay only with shared PostgreSQL and Redis (and use `aks-scaleout` on top
  of `aks-ha` for opt-in horizontal multi-controller scale-out with
  `slot-controller-endpoints.yaml`, `slot-generators.yaml`,
  `slot-keda-scaledobjects.yaml`, `peer-secret.example.yaml`, and
  `peer-tls-secret.example.yaml` for the peer TLS Secret
  `apexload-controller-peer-tls`). The HA overlay creates a
  selectorless `apexload-controller-active` Service whose EndpointSlice is
  fenced by the durable execution-lease owner and generation. CI run mutations,
  execution-readiness and every other leader-only route (test, script, fleet,
  project, archive-retention and restart controls) go through that Service;
  `deployments/k8s/leader_routes_test.go` derives the leader-only set from the
  controller source and checks each ingress covers it. OIDC exchange,
  dashboard assets, and other read traffic remain on the all-replica
  controller Service.
  The leader does not publish itself until its HTTP listener has bound.
- **mTLS certificates**: use cert-manager with
  `certificates.cert-manager.yaml`, or sync `apexload-controller-grpc-tls` and
  `apexload-generator-grpc-tls` from Key Vault CSI. The base overlay assumes
  those Kubernetes Secrets exist before pods start.
- **Generators run on a tainted node pool** (`apexload.io/node-pool=generators`)
  so load spikes never starve the controller; the cluster autoscaler grows the
  pool as KEDA adds pods. Remove the nodeSelector/toleration from
  `generator-statefulset.yaml` if you don't create the dedicated pool.
- **Restricted egress, proxies, private endpoints, and customer ingress**: see
  [AKS network requirements](../../../docs/AKS_NETWORK_REQUIREMENTS.md) for
  the complete traffic matrix, private endpoint/DNS/NSG tables, UDR firewall
  and explicit HTTP proxy allowlists, TLS-inspection CA setup, JFrog/ACR
  registry options, and external vs. in-cluster NGINX ingress patterns
  (including the November 2026 end-of-patch lifecycle caveat for AKS managed
  Web App Routing and March 2026 retirement of upstream `kubernetes/ingress-nginx`).
- **Browser VUsers**: the generator image bundles Alpine Chromium plus the
  Playwright driver and drives the system browser via
  `APEXLOAD_BROWSER_EXECUTABLE` — browser runs work under the hardened
  securityContext (verified with read-only root, uid 65532, drop-ALL).
  Security trade-off: Chromium runs with `--no-sandbox` because the
  restricted profile cannot start its sandbox, so a malicious page rendered
  by a browser VUser executes as the generator process. Point browser tests
  only at trusted targets, or isolate browser generators in a dedicated pool
  with a gVisor/Kata RuntimeClass; where unprivileged user namespaces are
  available, `APEXLOAD_BROWSER_SANDBOX=true` re-enables the Chromium sandbox.
  Also watch generator memory limits (8 Gi default here). For observer pools,
  deploy the `apexload-browser-generator` image instead: it runs Playwright's
  own Chromium, the build the driver was tested with (see
  [Browser generator for observer pools](../../README.md#browser-generator-for-observer-pools)).

## Integration readiness

APEX Load has enough AKS plumbing for a pilot deployment and an enterprise
migration rehearsal, but it is not yet a hands-off production migration target.
The repository contains an opt-in, single-execution-owner HA implementation;
that is a code/configuration capability, not evidence that controller failover
has passed a production AKS disruption test.

### Verified Baseline

The following checks verify the AKS overlay and Terraform configuration:

| Check | Result |
| --- | --- |
| `kubectl kustomize deployments/k8s/aks` | Passed; the overlay renders. |
| `terraform fmt -check -diff` in `deployments/azure/terraform` | Passed. |
| `terraform init -backend=false` + `terraform validate` | Passed from a temporary copy with `azurerm v4.77.0` and `random v3.9.0`. |
| `go test ./deployments/k8s ./pkg/api ./pkg/engine ./pkg/distributed/generatorrpc ./pkg/kubeops ./pkg/config ./pkg/storage` | Passed. |

### Integration Matrix

| Area | Current state | AKS migration need |
| --- | --- | --- |
| Controller/runtime | Production env posture, readiness endpoint, dashboard embed, optional dedicated metrics port. | Keep readiness as the traffic gate and add dependency details for AKS operators. |
| Generator fleet | StatefulSet, headless service, DNS discovery, KEDA scale-out, mTLS/token gRPC. | Verify scale-out/scale-in under AKS and keep cert provisioning automated. |
| Metadata | SQLite default, PostgreSQL backend implemented and Terraform-provisioned. | Use PostgreSQL Flexible Server for shared environments; SQLite stays local-only. |
| Live state | Redis/Valkey backend for live snapshots, idempotency, rate limits, and WebSocket fanout. | Use Azure Managed Redis (or legacy Azure Cache for Redis, retiring 2028-09-30) for multi-controller or HA deployments. |
| Archives | Filesystem plus object backends, including Azure Blob through Go CDK. | Use Blob Storage with workload identity; keep local staging disposable. |
| Secrets | Env resolver plus Azure Key Vault resolver using static token or DefaultAzureCredential. | Use AKS workload identity for `{{secret.*}}`; avoid static vault tokens. |
| Observability | Prometheus metrics, ServiceMonitor, KEDA Prometheus scaler, remote-write examples. | Support either kube-prometheus-stack or Azure Monitor managed Prometheus. |
| Identity | Workload identity enabled in Terraform and service accounts. | Split controller and generator identities for least privilege. |
| Packaging | Kustomize overlays and the Helm chart are both present. | Treat Helm values as the enterprise install interface while preserving Kustomize; validate with `helm lint`, `helm template`, and schema checks. |
| HA control plane | Opt-in multi-replica API with one execution owner: PostgreSQL-backed lease generations, transactional write fencing, takeover reconciliation before admission, loss-time runtime teardown, leader-gated execution/scheduling/recovery work, and a generation-fenced active EndpointSlice are implemented. | Keep one controller by default. Enable multiple replicas only with shared PostgreSQL and Redis, the HA active Service/EndpointSlice, durable generator state, and environment-specific failover evidence. Do not describe this as production-validated active-active execution; execution remains single-owner. |

### Production Migration Gates

An AKS environment is ready for cutover only when all gates below pass:

1. `scripts/render-aks-manifests.sh` renders without placeholders.
2. Terraform validates with the committed lockfile and the selected network mode.
3. `kubectl kustomize`, `helm lint`, `helm template`, and schema validation pass.
4. `/api/v1/system/readiness` is `ready` or has only approved `degraded` checks.
5. The controller reports `metadata_store=postgres`, `cache_backend=redis`, Azure Blob archive details, Key Vault resolver details, and a secured `grpc_transport`.
6. A smoke test creates a script, queues a distributed run, streams metrics, writes an archive, and downloads the report.
7. KEDA scale-out and scale-in are observed while the controller tracks generators through `dns://` discovery.
8. OIDC or trusted-header auth is configured before exposing the ingress outside the platform network.
9. With HA disabled, one controller replica is active. With HA enabled, all
   replicas use shared PostgreSQL and Redis, only the admitted lease holder can
   mutate execution state, and the active EndpointSlice owner/generation matches
   the durable lease term.
10. A failover exercise terminates or isolates the admitted controller during a
    distributed run and proves: one execution start, no stale-owner mutation,
    a strictly newer successor lease generation, one terminal test outcome, and
    one terminal archive with no pending finalization intent.

### HA Failover Evidence Harness

The opt-in local harness creates two real `api.Server` instances with independent
connections to one durable store. It alternates leadership while runs are
durably `RUNNING`, verifies follower mutation rejection, checks monotonic lease
generations and a single backend owner/start, lets the successor reconcile the
terminal row, and repeats orphan-archive recovery to prove idempotent publication
of one terminal manifest/catalog record.

Dependency-free transactional simulation (SQLite is intentionally local-only):

```bash
APEXLOAD_RUN_HA_FAILOVER_SOAK=1 \
APEXLOAD_HA_SOAK_ITERATIONS=25 \
go test ./pkg/api -run '^TestHAControllerFailoverSoak$' -count=1 -timeout=10m
```

PostgreSQL metadata path (the database must be isolated, disposable, and empty;
the harness refuses a database that already contains test rows):

```bash
APEXLOAD_RUN_HA_FAILOVER_SOAK=1 \
APEXLOAD_HA_SOAK_ITERATIONS=100 \
APEXLOAD_HA_SOAK_DATABASE_URL='postgres://user:password@host:5432/apexload_ha_soak?sslmode=require' \
go test ./pkg/api -run '^TestHAControllerFailoverSoak$' -count=1 -timeout=30m
```

This is deterministic process-loss simulation. It uses local filesystem archive
staging and an in-memory cache so it can run without external infrastructure.
It does not validate Kubernetes pod termination, network partitions, Azure
Database for PostgreSQL, Azure Managed Redis / Azure Cache for Redis, workload identity, Blob Storage,
or a live generator fleet.

Before production cutover, run a separate AKS disruption exercise with at least
two controller pods, shared PostgreSQL/Redis, Azure Blob archives, retained
generator state, and a distributed run long enough to observe multiple lease
renewals. Delete the admitted pod during steady state and retain the lease row,
EndpointSlice transitions, controller/generator logs, test row, archive manifest
and finalization-outbox query as release evidence. A graceful relinquish alone
does not satisfy that production gate.

### Known Limitations

- The Kustomize overlay still contains operator-owned values by design; use the render script or Helm values to stamp environment-specific values.
- The first migration does not require a Kubernetes operator or CRDs. Add those only if Kubernetes users need first-class `LoadTest` or `GeneratorPool` resources.
- Public Azure endpoints remain available for evaluation mode. Production should use private endpoints/private DNS and restricted API server access.
- Browser VUser isolation: see the Browser VUsers note under Operational notes.
- No production AKS controller-failover evidence is committed. The local SQLite mode validates transactional handoff semantics, not a supported shared deployment; the optional PostgreSQL mode still does not exercise Redis, Blob, Kubernetes routing, or generators.

### Evidence Locations

- AKS Kustomize: `deployments/k8s/aks`
- Azure Terraform: `deployments/azure/terraform`
- Helm chart: `deployments/helm/apexload`
- HA Kustomize overlay: `deployments/k8s/aks-ha`
- Render script: `scripts/render-aks-manifests.sh`
- Runtime readiness: `GET /api/v1/system/readiness`
- Lease/fencing implementation: `pkg/api/execution_leadership.go`, `pkg/storage/sqlite_schedules.go`
- Opt-in failover soak: `pkg/api/ha_failover_soak_test.go`

## Customer network Kustomize components

Opt-in components under `deployments/k8s/components/` compose with `deployments/k8s/aks` for customer-controlled networks (see [AKS network requirements](../../../docs/AKS_NETWORK_REQUIREMENTS.md)):

- `../components/image-pull-secrets`: adds `imagePullSecrets` (`apexload-registry-pull`) to both ServiceAccounts, the controller Deployment, and every generator StatefulSet (including `aks-scaleout` slot workers) for JFrog Artifactory or private registries.
- `../components/trusted-ca`: mounts ConfigMap `apexload-extra-ca` (`ca.crt`) read-only at `/etc/apexload/extra-ca` with `SSL_CERT_DIR` and `NODE_EXTRA_CA_CERTS` on the controller and every generator StatefulSet (Chromium browser VUsers use their own NSS database; Java Vusers use their JVM `trustStore`).
- `../components/proxy`: injects pod-level `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` (upper and lower case) plus `APEXLOAD_HTTP_PROXY_MODE_DEFAULT=none` on the controller and every generator StatefulSet and `APEXLOAD_INTEGRATION_PROXY=env` on the controller, leaving AKS node-level `http_proxy_config` disabled so node/OS binary pulls stay on the Bastion UDR.
- `../components/ingress-class`: switches `Ingress/apexload-controller` to `ingressClassName: nginx` and combines `kube-system` `namespaceSelector` + NGINX `podSelector` on the same `NetworkPolicy` `from` peer entry (AND semantics).
- `../components/ingress-external-nginx`: deletes the `Ingress`, switches `Service/apexload-controller` to an internal Azure `LoadBalancer` exposing only port `8080`, adds a separate `ClusterIP` `Service/apexload-controller-metrics` on `9091`, and replaces the controller ingress `NetworkPolicy` peer with an `ipBlock`. In non-scale-out HA mode (`aks-ha` without `aks-scaleout`), `Service/apexload-controller` balances across all replicas while `apexload-controller-active` remains `ClusterIP` only; use a single controller or route leader-only paths separately to `apexload-controller-active`. In `aks-scaleout` mode with the `Ingress` deleted, peer forwarding does **not** cover `/api/v1/generator-gateway` or `/api/v1/generator-gateway/slots/{slot}` and the Ingress `/internal` block is gone — expose `apexload-controller-active` and each active `apexload-controller-slot-<n>` (`1..maxSlots-1`) via separate internal LB Services with `externalTrafficPolicy: Cluster` (using segment-bounded slot matching), block `/internal` in external NGINX, and satisfy the mixed `Local`+`Cluster` NetworkPolicy/NSG requirements in [AKS network requirements](../../../docs/AKS_NETWORK_REQUIREMENTS.md#ingress-options).

- `../components/azurefile-private-endpoint`: for `aks-ha` / `aks-scaleout`, adds `StorageClass/apexload-azurefile-private` (`networkEndpointType: privateEndpoint`) and points the shared `apexload-controller-import-assets` PVC at it, so the share is reached over a Private Endpoint instead of the public account the built-in `azurefile-csi` class creates. The AKS cluster identity needs `Network Contributor` on the resource group that holds the VNet (the driver creates the Private Endpoint there; a VNet- or subnet-scoped role is not enough) and `Private DNS Zone Contributor` on `privatelink.file.core.windows.net`. If the zone is already linked to the VNet, set `vnetLinkName` in the StorageClass to the existing link's name. Apply it before the PVC exists; `storageClassName` is immutable.

For Helm deployments, see `deployments/helm/apexload/examples/aks-egress-locked.yaml` (HTTP(S) load traffic through the proxy, except targets matching `noProxy`) and the `aks-egress-locked-direct-targets.yaml` overlay applied after it (generators reach listed internal targets directly).

## Azure Monitor managed Prometheus overlay

The `deployments/k8s/aks-azure-monitor` overlay switches the AKS KEDA scaler from an in-cluster
kube-prometheus-stack endpoint to an Azure Monitor managed Prometheus query
endpoint.

Before applying:

1. Replace the `CHANGE-ME` server address in
   `generator-keda-azure-monitor-patch.yaml` with the workspace query endpoint.
2. Replace `${KEDA_WORKLOAD_IDENTITY_CLIENT_ID}` in
   `triggerauthentication.yaml` with
   `terraform output -raw keda_workload_identity_client_id`.

```bash
kubectl kustomize deployments/k8s/aks-azure-monitor
```

The `TriggerAuthentication` uses the dedicated KEDA scaler workload identity.
Terraform grants that identity `Monitoring Reader` at the resource-group scope;
scope it more tightly if your managed Prometheus workspace lives elsewhere.

The checked-in overlay is a template: it needs a cluster-specific workspace query endpoint and KEDA authentication before it works.

## Azure Terraform

Provisions the Azure data platform and the selected APEX Load compute roles. Set
`controller_compute` (`aks`, `container_apps`, or `external`) and
`generator_compute` (`aks`, `container_apps`, `container_instances`, or
`external`) independently; AKS is omitted when neither role selects it.

| Resource | Purpose | Maps to |
|---|---|---|
| `aks-ha` | Multi-replica controller HA (single active execution leader + standbys). | `deployments/k8s/aks-ha` |
| `aks-scaleout` | Opt-in horizontal multi-controller scale-out (`APEXLOAD_CONTROLLER_SCALE_OUT=true`) layered on `aks-ha`: adds per-slot generator StatefulSets (`slot-generators.yaml`), slot Services/EndpointSlice RBAC (`slot-controller-endpoints.yaml`), KEDA ScaledObjects (`slot-keda-scaledobjects.yaml`), `peer-secret.example.yaml` for controller peer HMAC authentication, and `peer-tls-secret.example.yaml` for the peer TLS Secret `apexload-controller-peer-tls` (required in production unless a service mesh provides mutual TLS). See [its README](../aks-scaleout/README.md). | `deployments/k8s/aks-scaleout` |
| AKS cluster | Optional controller and/or generator Kubernetes runtime. | `deployments/k8s/aks` |
| Azure Container Apps + Jobs | Optional PaaS controller, warm generators, and burst generators. | `containerapps.tf` |
| Azure Container Instances (template) | Optional burst-only load generator container-group template (`generator_compute = "container_instances"`): direct private-IP dialing when `network_mode=private`, or reverse-connect over HTTPS `controller_public_url`; emits `container_instances_registration_manifest`. | `aci.tf` |
| `loadgen` node pool | Dedicated autoscaling pool for generators (taint/label `apexload.io/...=generators`). | `generator-statefulset.yaml` nodeSelector |
| ACR | Container images. Kubelet and managed identities get `AcrPull` — no pull secrets. | `kustomization.yaml` images |
| PostgreSQL Flexible Server 16 | Enterprise persistence (`APEXLOAD_STORE=postgres`). Required for App Service topology (SQLite is unsafe on the CIFS `/home` share). | Secret `APEXLOAD_DATABASE_URL` / App Service app setting |
| Azure Managed Redis | Default live-run state + WebSocket fanout cache. Legacy Azure Cache remains an explicit migration bridge. | Secret `APEXLOAD_REDIS_URL` / controller environment |
| Storage account + `apexload-archives` container | Run-evidence archives (`APEXLOAD_ARCHIVE_BACKEND=azure_blob`). Account keys disabled — workload identity / managed identity only. | ConfigMap `AZURE_STORAGE_ACCOUNT`, `APEXLOAD_ARCHIVE_CONTAINER` |
| Key Vault (RBAC) | `{{secret.*}}` script secrets and gRPC TLS PEM blobs (App Service topology). | ConfigMap `APEXLOAD_AZURE_KEY_VAULT_URL`; App Service Key Vault references |
| Azure Event Hubs (opt-in) | Optional namespace + event hub (`eventhubs_enabled = true`) with split `apexload-send` (producer) and `apexload-listen` (observer probe) SAS rules stored in Key Vault plus AAD `Azure Event Hubs Data Sender` / `Receiver` workload-identity role assignments. | `eventhubs.tf` |
| User-assigned identities + federated credentials | Split workload identities for `apexload-controller` and `apexload-generator`. Controller gets Blob + Key Vault secret-management access; generators retain read-only Key Vault access. | `serviceaccounts.yaml` client-id annotations; App Service system-assigned identity needs controller-equivalent roles |
| Private networking | Production default private endpoints/private DNS for PostgreSQL, Redis, Blob, Azure Files (`file`, default `true`), and Key Vault. | `network_mode=private` |

### Usage

```bash
cd deployments/azure/terraform
cp terraform.tfvars.example terraform.tfvars   # edit
terraform init \
  -backend-config=resource_group_name=<tfstate-rg> \
  -backend-config=storage_account_name=<tfstateaccount> \
  -backend-config=container_name=tfstate \
  -backend-config=key=apexload.terraform.tfstate
terraform plan
terraform apply
```

New deployments use Azure Managed Redis. Existing state that contains
`azurerm_redis_cache.main` must first set
`redis_service = "azure_cache_legacy"`. Then migrate application cache state
(or schedule a cache-safe outage), switch to `managed_redis`, review the
replacement plan, and apply. Redis contains live coordination state rather than
durable run evidence, so do not switch while tests or provisioning operations
are active.

### Wiring the outputs into the manifests

```bash
# Cluster credentials
$(terraform output -raw kubeconfig_command)

# Service accounts: workload identity client IDs
export CONTROLLER_WORKLOAD_IDENTITY_CLIENT_ID=$(terraform output -raw controller_workload_identity_client_id)
export GENERATOR_WORKLOAD_IDENTITY_CLIENT_ID=$(terraform output -raw generator_workload_identity_client_id)
terraform output -raw keda_workload_identity_client_id # → KEDA Azure Monitor TriggerAuthentication identityId

# ConfigMap values (deployments/k8s/aks/configmap.yaml)
terraform output -raw storage_account_name   # → AZURE_STORAGE_ACCOUNT
terraform output -raw key_vault_url          # → APEXLOAD_AZURE_KEY_VAULT_URL

# Secret (never committed)
kubectl -n apexload create secret generic apexload-data-platform \
  --from-literal=APEXLOAD_DATABASE_URL="$(terraform output -raw apexload_database_url)" \
  --from-literal=APEXLOAD_REDIS_URL="$(terraform output -raw apexload_redis_url)" \
  --from-literal=APEXLOAD_GRPC_AUTH_TOKEN="$(openssl rand -hex 32)"

# Images (deployments/k8s/aks/kustomization.yaml)
terraform output -raw acr_login_server       # → images newName prefix
```

Full migration steps (data, archives, cutover): [Migrating from on-prem Kubernetes](#migrating-from-on-prem-kubernetes).

For Kustomize deployments, prefer the render script so placeholders are checked
before anything is applied. `--image-tag` must be the tag the images were
pushed with (`TAG` in [Fresh deployment](#fresh-deployment)), and
`APEXLOAD_FLEET_ID` must be set to this installation's ID:

```bash
scripts/render-aks-manifests.sh --output /tmp/apexload-aks.yaml --image-tag "$TAG"
kubectl apply -f /tmp/apexload-aks.yaml
```

### Generator Capacity Guard

`terraform plan` validates that the autoscaling `loadgen` node pool can schedule
the configured KEDA generator ceiling. The check is intentionally parametric:
`generator_keda_max_replicas`, `generator_node_vm_size`,
`generator_node_max_count`, `generator_pod_cpu_millicores`,
`generator_pod_memory_mib`, and `generator_node_reserved_fraction` all feed the
precondition on the generator node pool. If you change the AKS generator manifest
requests or the KEDA `maxReplicaCount`, update the matching Terraform variables
in the same change.

### Wiring the outputs into App Service

If deploying the controller to Azure App Service instead of AKS, wire the same Terraform outputs as app settings:

```bash
# Get the outputs you need
DB_URL=$(terraform output -raw apexload_database_url)
REDIS_URL=$(terraform output -raw apexload_redis_url)
STORAGE_ACCOUNT=$(terraform output -raw storage_account_name)
KV_URL=$(terraform output -raw key_vault_url)

# Set app settings (use Key Vault references for secrets in production)
az webapp config appsettings set -g <resource-group> -n <app-name> --settings \
  APEXLOAD_STORE=postgres \
  APEXLOAD_DATABASE_URL="$DB_URL" \
  APEXLOAD_ARCHIVE_BACKEND=azure_blob \
  APEXLOAD_ARCHIVE_CONTAINER=apexload-archives \
  AZURE_STORAGE_ACCOUNT="$STORAGE_ACCOUNT" \
  APEXLOAD_AZURE_KEY_VAULT_URL="$KV_URL" \
  APEXLOAD_AZURE_KEY_VAULT_AUTH=azure_identity \
  APEXLOAD_AZURE_KEY_VAULT_WRITE_ENABLED=true \
  SCM_DO_BUILD_DURING_DEPLOYMENT=false
```

The App Service's system-assigned managed identity must have
`Storage Blob Data Contributor` on the storage account and
`Key Vault Secrets Officer` on the Key Vault—the same roles as the AKS
controller workload identity. Generator connectivity requires VNet integration
and static `APEXLOAD_GENERATORS` targets (see
`deployments/azure/appservice/README.md` and [CI/CD integration](../../../docs/CICD_INTEGRATION.md#deployment-pipelines)).

### Notes

- **State**: the module declares an `azurerm` backend. Use `terraform init
  -backend-config=...`; local state is only for throwaway experiments via
  `terraform init -backend=false`.
- **Networking**: `network_mode=private` is the production default and creates a
  VNet, AKS subnets, private endpoints, and private DNS for PostgreSQL, Redis,
  Blob Storage, Azure Files (`azure_files_private_endpoint_enabled`, default
  `true`), Key Vault, and optional Event Hubs / ACR (`acr_private_endpoint_enabled`).
  Customer-constrained landing zones (see [AKS network requirements](../../../docs/AKS_NETWORK_REQUIREMENTS.md)) can also configure:
  - `aks_outbound_type` (`loadBalancer`, `userDefinedRouting`, or `none`) with
    `egress_firewall_private_ip` for a `0.0.0.0/0 -> VirtualAppliance` route
    table on managed AKS subnets.
  - `aks_http_proxy_config` (leave `null` for the hybrid Bastion UDR +
    pod-level HTTP proxy architecture; raw PEM `trusted_ca` is auto-base64
    encoded).
  - `existing_vnet_id`, `existing_*_subnet_id`, `existing_private_dns_zone_ids`,
    and `private_dns_vnet_link_ids` for bring-your-own landing-zone networks
    and central DNS hubs.
  - `aks_private_cluster_enabled`, with `aks_private_dns_zone_id` set to
    `System` (default), `None` (also needs
    `aks_private_cluster_public_fqdn_enabled = true`) or the ID of your own
    zone (the module creates the identity and grants
    `Private DNS Zone Contributor`),
    `aks_web_app_routing_enabled`, `aks_bootstrap_artifact_source=Cache`
    (uses your Premium ACR in `aks_bootstrap_container_registry_id` with the
    cache rule `mcr.microsoft.com/*` to `aks-managed-repository/*`; the module
    creates a kubelet identity with the pull role and, with
    `acr_private_endpoint_enabled = true` and no central `acr` zone, the
    registry's private endpoint. Without a registry ID, AKS manages the
    registry, which requires `acr_private_endpoint_enabled = false`), and managed
    NSGs (`manage_nsgs` defaults to `true` for `userDefinedRouting`/`none`
    managed subnets and `false` for `loadBalancer`, `network_mode="public"`,
    or BYO subnets (explicit `manage_nsgs=true` is rejected for `public` mode
    and BYO VNets);
    `inbound_source_cidrs`, `inbound_destination_ports`,
    `inbound_allow_generator_subnet`,
    `application_proxy_cidrs`, `application_proxy_ports`,
    `private_endpoint_allowed_source_cidrs` — when `eventhubs_enabled=true` in
    `private` mode, run Terraform from a VNet runner allowed on TCP `443`).
  `network_mode=public` keeps the earlier evaluation posture with public
  data-plane endpoints plus PostgreSQL firewall rules; set
  `public_network_allowed_cidrs` to restrict Storage and Key Vault public
  endpoints in that mode.
- **Customer-network options: what the module does and where it stops:**
  - In the customer-network modes (`userDefinedRouting`/`none`,
    bring-your-own VNet, private cluster) the cluster uses a user-assigned
    identity with `Network Contributor` on the AKS subnets and route table.
    Default clusters keep the system-assigned identity without network roles,
    except when managed NGINX is `Internal` or `aks_load_balancer_subnet_ids`
    is set. For any other internal load balancer on a default cluster, set
    `aks_manage_network_role_assignments = true`. If you cannot assign roles,
    set it to `false` and have the owner grant the
    `aks_control_plane_required_role_assignments` output. With your own
    bootstrap registry these roles must exist before the cluster is created,
    so either supply identities that already hold them
    (`existing_aks_control_plane_identity_id` with its principal ID, and
    `existing_aks_kubelet_identity`), or work in two steps: run the command
    below, have the owner grant what the output lists, then run the full
    apply. Use all five targets, also on a bring-your-own VNet; otherwise
    Terraform does not update the output.

    ```bash
    terraform apply \
      -target=azurerm_user_assigned_identity.aks_control_plane \
      -target=azurerm_user_assigned_identity.aks_kubelet \
      -target=azurerm_subnet.aks_system \
      -target=azurerm_subnet.aks_generators \
      -target=azurerm_route_table.aks_egress
    ```
  - If internal load balancers use their own subnet
    (`azure-load-balancer-internal-subnet`), list it in
    `aks_load_balancer_subnet_ids`. Do not list the AKS subnets themselves.
  - A cluster created with the module's kubelet identity (the default with
    `aks_bootstrap_container_registry_id`) keeps it for life. **Before** you
    remove the registry or leave `Cache`, set
    `aks_bootstrap_kubelet_identity_enabled = true` explicitly; otherwise
    Terraform deletes an identity the nodes still use and all image pulls from
    ACR fail. To leave `Cache`, always set
    `aks_bootstrap_artifact_source = "Direct"` explicitly, then reimage every
    node pool right after the apply (`az aks upgrade --node-image-only`). Do
    not just remove the bootstrap variables: the cluster would stay on
    `Cache`, but Terraform would delete what `Cache` needs (the registry pull
    role, its private endpoint, and possibly the DNS zone), so new and
    reimaged nodes could not start. Terraform rejects a missing
    `aks_bootstrap_artifact_source` while the registry ID or a pre-created
    kubelet identity is still set, but it cannot detect that all of them were
    removed.
  - With a module-created VNet and `userDefinedRouting`, a firewall outside
    the VNet needs both halves of a peering before the cluster is created. Set
    `hub_vnet_id` and `hub_peering_create_reverse = true` (hub in the same
    subscription). If the hub owner creates their half: run
    `terraform apply -target=azurerm_virtual_network.main`, have them peer the
    hub to that VNet (allowing gateway transit if you set
    `hub_peering_use_remote_gateways`), then set
    `egress_firewall_connectivity_confirmed = true` and run the full apply.
  - A module-created VNet is linked to the zones in
    `existing_private_dns_zone_ids`. Set
    `existing_private_dns_zone_vnet_links_enabled = false` if the links
    already exist, are managed centrally, or a zone is in another
    subscription.
  - On managed node NSGs, `inbound_source_cidrs` also denies all other VNet,
    peered and on-premises sources, including SSH;
    `inbound_deny_unlisted_vnet_sources = false` turns that off. On default
    `loadBalancer` clusters without `manage_nsgs = true`, and on a
    bring-your-own VNet, `inbound_source_cidrs` has no effect and Terraform
    warns.
  - `aks_http_proxy_config.no_proxy` is applied only when the proxy is first
    configured; change it later with `az aks update`. `http_proxy` must be an
    `http://` URL, and proxy URLs must not contain credentials.
  - The module does not grant the roles the Azure Files CSI driver needs for
    the `azurefile-private-endpoint` component; see
    [Customer network Kustomize components](#customer-network-kustomize-components).
  - **Upgrading a cluster created with earlier versions of these options:**
    - Any existing cluster without a pre-created kubelet identity, including
      one that is only now adopting `aks_bootstrap_container_registry_id`,
      must set `aks_bootstrap_kubelet_identity_enabled = false` first;
      otherwise the new kubelet identity **replaces the cluster**. Before the
      apply, grant the cluster's own kubelet identity the pull role on the
      registry by hand, then import that assignment into
      `azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull[0]`.
      Terraform can grant it only after it has updated the cluster.
    - With `userDefinedRouting` and managed NGINX, the next apply moves NGINX
      to an internal load balancer and its address changes; set
      `aks_web_app_routing_default_nginx_controller = "AnnotationControlled"`
      to keep the current behaviour.
    - The switch to a user-assigned identity is in place, but AKS can keep
      using the old identity for several hours; set
      `aks_control_plane_identity_type = "SystemAssigned"` to avoid it (not
      possible with your own AKS private DNS zone).
    - `terraform apply` fails if a VNet link to a supplied zone already
      exists; import it or set
      `existing_private_dns_zone_vnet_links_enabled = false`.
    - `terraform apply` fails with `RoleAssignmentExists` (409) if one of the
      module's roles was already granted by hand. Import the assignment into
      the resource named in the error, delete the manual one, or set
      `aks_manage_network_role_assignments = false`.
    - If `aks_bootstrap_container_registry_id` is set without
      `aks_bootstrap_artifact_source`, Terraform now stops with an error (the
      registry was ignored before). Set `"Cache"` to use it, or `"Direct"`.
    - Resource IDs must use Azure's documented spelling, for example
      `resourceGroups`, not `resourcegroups`. Some IDs with other casing were
      accepted before.
  - With `aks_private_cluster_enabled = true`, `kubectl` and the render/apply
    steps need network line of sight to the private API server (a jump host
    or runner in the VNet), or `az aks command invoke`.
  - With `acr_private_endpoint_enabled = true`, image pushes must come from
    inside the network: run `make docker-push-acr` on a machine or self-hosted
    runner that can reach the private endpoint. GitHub-hosted runners cannot
    reach the registry. `az acr build` is not an alternative, because it
    cannot build Dockerfiles that use `RUN --mount`.
- **Observability**: a Log Analytics workspace and diagnostic settings are
  created for AKS, ACR, PostgreSQL, Redis, Storage, and Key Vault.
- **Prometheus**: the KEDA ScaledObject expects a Prometheus query endpoint.
  Installing kube-prometheus-stack in-cluster mirrors the on-prem setup; Azure
  Monitor managed Prometheus also works with a workload-identity
  TriggerAuthentication (see [Azure Monitor managed Prometheus overlay](#azure-monitor-managed-prometheus-overlay)).
- **Purge protection** is enabled on Key Vault; destroying the stack leaves the
  vault in soft-deleted state for 30 days.
