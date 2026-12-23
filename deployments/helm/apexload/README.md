# APEX Load Helm Chart

This chart mirrors the AKS Kustomize overlay and is the preferred enterprise
install interface once values are supplied by Terraform outputs or release
automation.

```bash
helm lint deployments/helm/apexload -f production-values.yaml
helm template apexload deployments/helm/apexload --namespace apexload -f production-values.yaml
```

The chart includes `values.schema.json` and fails on placeholder defaults such
as `changeme.azurecr.io`, `apexload.example.com`, and
`https://change-me.vault.azure.net`.

Audited Kubernetes restart controls are enabled by default. The chart grants
the controller ServiceAccount (`Role/apexload-restart-controls`) only
namespace-scoped pod read/delete, workload read/patch, ResourceQuota read, and
`keda.sh/scaledobjects` plus `autoscaling/horizontalpodautoscalers` `list`
permissions. Generator pods do not receive
the default Kubernetes API token or restart RBAC; an audience-specific Azure
Workload Identity token may still be injected for cloud API access. Set
`restartControls.enabled=false` to omit that RBAC and keep the restart token
unmounted. The controller renders
`APEXLOAD_K8S_RESTART_ENABLED=false` directly in its environment so a value from
the shared ConfigMap or Secret cannot re-enable the integration. An HA
controller still receives the separate projected token required for
EndpointSlice leadership, without restart permissions.
Registered remote clusters still require their own RBAC; see
[Kubernetes restart controls](../../../docs/CLUSTERS_AND_CLOUD.md#kubernetes-restart-controls).

| Value | Default | Purpose |
|---|---|---|
| `restartControls.enabled` | `true` | Enable the integration, controller API token, and scoped RBAC. |
| `restartControls.allowForce` | `true` | Allow explicitly confirmed forced restarts. |
| `restartControls.controllerDeployment` | `apexload-controller` | Controller Deployment restart target. |
| `restartControls.generatorStatefulSet` | `apexload-generator` | Generator StatefulSet restart target. |
| `restartControls.generatorSelector` | `app.kubernetes.io/name=apexload-generator` | Generator pod selector. The chart accepts one validated existence, equality, or canonical set requirement; see the linked runbook for the exact subset. |

**This release needs a new, empty database.** It starts from a fresh
database schema and refuses, at startup and without changing it, a database
an earlier release created (`database refused (pre_baseline): ...`). Point
`APEXLOAD_DATABASE_URL` at a new, empty PostgreSQL database or schema (or the
SQLite volume at a new file) and move every controller replica to this release
together; an in-place upgrade onto the old database, or a rolling upgrade, is
not possible. See [Upgrade And Migration Policy](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#upgrade-and-migration-policy).

Values that rendered on earlier chart versions and are now refused:

- `networkPolicy.ingressNamespace: kube-system` without
  `networkPolicy.ingressPodLabels` (the namespace alone would admit every
  `kube-system` pod).
- An empty `networkPolicy.ingressNamespace` without `networkPolicy.ingressFrom`.
- A `controller.publicURL` (or `ingress.host`) that does not form a clean
  `https://` URL.
- `controller.service.type: LoadBalancer` without `controller.service.internal`
  or the Azure internal annotation (and that annotation with any value other
  than `"true"` or `"false"`); a `LoadBalancer` Service (or a `NodePort`
  Service with `ingress.enabled: false`) behind the default ingress
  NetworkPolicy, one with `networkPolicy.ingressFrom` but no
  `externalTrafficPolicy`, or HA behind such a Service; and a proxy without
  `proxy.noProxy`. See
  [Customer network constraints](#customer-network-constraints-jfrog-extra-ca-proxy-nginx).

Run `helm template` with your values before `helm upgrade` to see the exact
message.

On an upgrade with `--reuse-values`, a legacy release whose stored values do
not contain `restartControls` receives the chart's current default: restart
controls become enabled and the controller receives the scoped RBAC and token.
Missing HTTP/3, archive-staging, and egress-profile settings also receive their
current defaults, with those optional features disabled. Partial settings
inherit only missing keys; explicit `false` values and empty target lists are
preserved. The chart tests upgrades using the September 15, 2026 values snapshot.
Use this upgrade command to remain opted out:

```bash
helm upgrade apexload deployments/helm/apexload \
  --namespace apexload \
  --reuse-values \
  --set restartControls.enabled=false
```

If `Role/apexload-restart-controls` or
`RoleBinding/apexload-restart-controls` was applied manually before Helm owned
it, an enabled upgrade cannot adopt the object automatically. Complete the
ownership preflight and adoption (or controlled deletion) in the linked
restart-controls runbook before upgrading.

Minimum production values:

- `image.registry`
- `image.tag`
- `dataPlatform.azureStorageAccount`
- `dataPlatform.keyVaultUrl`
- `dataPlatform.azureMessagingAllowedNamespaces` with exact namespace FQDNs when scripts use workload-identity Event Hubs or Service Bus auth
- `workloadIdentity.controllerClientId`
- `workloadIdentity.generatorClientId`
- `dataPlatform.secretName` pointing at a Secret with `APEXLOAD_DATABASE_URL`,
  `APEXLOAD_REDIS_URL`, `APEXLOAD_GRPC_AUTH_TOKEN`, and—when
  `projectSecrets.provider=database`—`APEXLOAD_WRAPPING_MASTER_KEY`
- `ingress.host`
- `controller.publicURL` when the externally reachable controller URL is not
  exactly `https://<ingress.host>`; this stable HTTPS URL defines the
  deployment-specific GitHub Actions OIDC audience
- `keda.azureMonitor.identityId` and `keda.azureMonitor.serverAddress` when
  `keda.azureMonitor.enabled=true`
- Pre-created Kubernetes Secret `controller.scaleOut.peerSecretName` (default
  `apexload-controller-peer`, key `peer.key` holding an HMAC-SHA256 peer key
  ring JSON (`{"active": "...", "previous": "..."}`) or a bare key of at least
  32 bytes) when `controller.scaleOut.enabled=true` — the chart
  does not generate it so all controller replicas share one HMAC keyring. Create
  or rotate this Secret out-of-band before `helm install` / `helm upgrade`
  (omitting `peerSecretName` or `peerSecretKey` fails template rendering closed
  to prevent `ContainerCreating` stalls):

  ```bash
  kubectl -n apexload create secret generic apexload-controller-peer \
    --from-literal=peer.key="$(openssl rand -hex 32)"
  ```

  Controllers reload the key file when the Secret changes, so rotation needs
  no restart. Rotate in three Secret updates, waiting after each until the
  kubelet has synced the file into every controller pod: stage (`previous` =
  new key, `active` unchanged), promote (`active` = new key, `previous` = old
  key), then retire (remove `previous`). Skipping the stage step refuses the
  promoted controllers' requests until every receiver has reloaded. See
  [Peer key rotation](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#multi-controller-horizontal-scale-out)
  for why each step is needed.

- Peer transport security when `controller.scaleOut.enabled=true`. The chart
  runs controllers with `APEXLOAD_ENV=production`, where a scale-out
  controller refuses a plain-HTTP peer hop, so rendering fails unless
  `controller.scaleOut.peerCASecretName` is set together with one TLS Secret,
  or `controller.scaleOut.peerMeshMTLS=true` when a service mesh enforces
  mutual TLS between controller pods. The TLS Secrets are pre-created with
  `tls.crt`/`tls.key` whose DNS SAN is `controller.scaleOut.peerTLSServerName`
  (default `apexload-controller.<namespace>.svc.cluster.local`); the CA Secret
  holds the CA that signed it, and one Secret can hold all three keys. Set one
  of:
  - `controller.scaleOut.peerListenerTLSSecretName` (recommended): the
    certificate is served by the dedicated peer port only; the public API
    port, its probes and the ingress backend stay plain HTTP.
  - `controller.scaleOut.peerTLSSecretName`: controller-wide TLS, as in
    earlier releases. The API port serves HTTPS (the probes use HTTPS and an
    NGINX ingress gets `backend-protocol: HTTPS`), and the peer port serves the
    same certificate.

  Setting both fails rendering. See
  [Controller peer transport security](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#controller-peer-transport-security)
  for `openssl` and cert-manager recipes.

  Upgrading a scale-out release that ran the peer hop over plain HTTP (or on
  the API port) to peer TLS: during a rolling update, old controllers send
  plain-HTTP forwards, with users' credentials, to new ones. Set
  `controller_scaling.max_slots = 1`, drain every worker slot and wait until
  `GET /api/v1/system/controllers` shows `scale_state.desired_slots` at `1`,
  empty `draining_slots`, `manual_drain_slots` and `retired_slots`, and no
  controller holding a worker slot. Scale the controller Deployment to one
  replica (pause the controller `ScaledObject` with
  `autoscaling.keda.sh/paused-replicas: "1"` when autoscaling) and run
  `helm upgrade`. In fixed mode the upgrade restores the replica count; with
  autoscaling the chart sets no replica count, so KEDA keeps the paused
  count until you remove the annotation. When every replica runs the new
  release and is ready, remove the pause and restore `max_slots`. Until the last old pod is
  replaced, new controllers' forwards to it get retryable `503`s and its
  internal commands to them are refused; scale to zero instead of one
  replica for no window at all (with autoscaling, set the pause annotation
  to `"0"` instead, then to `"1"` once the upgrade is applied). The runbook section above has the full
  procedure, and
  [Upgrading an existing install to this release](../../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md#upgrading-an-existing-install-to-this-release)
  puts it in order with the schema migrations and the rollback.

  For Kustomize deployments, `deployments/k8s/*-scaleout`
  ([`aks-scaleout`](../../k8s/aks-scaleout/README.md),
  [`eks-scaleout`](../../k8s/eks-scaleout/README.md),
  [`onprem-scaleout`](../../k8s/onprem-scaleout/README.md)) are fixed-mode
  reference overlays (controller autoscaling stays off): operators must
  likewise create the referenced peer Secret and the peer TLS Secret
  `apexload-controller-peer-tls` (see each overlay's
  `peer-tls-secret.example.yaml`) out-of-band before applying. `aks-scaleout`
  and `eks-scaleout` scale each worker slot's generators with KEDA;
  `onprem-scaleout` ships no KEDA `ScaledObject`s, with
  `apexload-generator-slot-1` at `replicas: 2` and slots 2 to 7 at
  `replicas: 0`, so on-prem teams size static worker fleets explicitly.

Set `controller.ciOIDCAudience` only when an explicit fixed audience is required
by policy. Production and HA controllers fail CI discovery/exchange closed when
neither that value nor a valid `controller.publicURL`/`APEXLOAD_PUBLIC_URL` is
available; a process-unique controller pod ID is never used as the audience.

OpenTelemetry trace export is disabled by default. To enable it, set
`tracing.enabled=true`, `tracing.endpoint`, and the desired protocol/sampling
values. For an authenticated collector, create a Kubernetes Secret whose data
contains the OpenTelemetry header string (for example under
`OTEL_EXPORTER_OTLP_HEADERS`), then set `tracing.headersSecretName` and, if the
key differs, `tracing.headersSecretKey`. The chart projects that key as
`OTEL_EXPORTER_OTLP_HEADERS` into both controller and generator containers;
the credential is never copied into values or the shared ConfigMap. See
[OpenTelemetry tracing](../../../docs/OBSERVABILITY_INTEGRATIONS.md#opentelemetry-tracing) for configuration and
data-handling details.

HTTP/3 is off by default. `http3.enabled=true` sets `APEXLOAD_HTTP3` on the
controller and every generator, so runs may use `auto+h3` and exact `3`.
`http3.preflight` (`off`, `report` by default, or `block`) sets the
controller's scenario preflight, a QUIC handshake check of each HTTP/3 origin
before a run starts; `block` refuses to start a run when an exact-3 origin
fails. `http3.quic.*` sets the operator QUIC limits (`APEXLOAD_QUIC_*`); `0`
or `false` keeps the built-in default. Chart pods have their own network
namespace, so both pods set `APEXLOAD_UDP_COUNTER_SCOPE=pod` and run reports
attribute UDP drops to them. See
[HTTP/3 and QUIC](../../../docs/guides/HTTP3_AND_QUIC.md).

The chart's network policies restrict ingress only, so egress is unrestricted
unless the cluster adds its own policies. `networkPolicy.egress.enabled=true`
(which requires `networkPolicy.enabled`) adds egress profiles for the
controller and the generators: DNS to `networkPolicy.egress.dns`, the
load-test targets in `networkPolicy.egress.targets` (any address on TCP 80 and
443 and UDP 443 by default, UDP 443 being HTTP/3), the controller-to-generator
gRPC port and controller peers, plus `controllerExtraRules` and
`generatorExtraRules`. List the controller's database, Redis, Kubernetes API
server (whenever `targets` does not allow TCP 443 to it — `targets.cidrs`
empty/excluding it or `targets.tcpPorts` omitting 443 — or on its non-443 port,
when `restartControls.enabled=true` or HA/scale-out is enabled)
and telemetry endpoints in `controllerExtraRules` before enabling the profiles,
and add a DNS rule to both
extra-rule lists when the cluster resolves through NodeLocal DNSCache rather
than the `kube-dns` pods. `exceptCidrs` entries apply to the target CIDRs of
the same address family and must lie inside them.

Set `controller.ha.enabled=true` before setting more than one controller
replica; the chart fails rendering otherwise. HA also requires PostgreSQL and
Redis. In HA, CI run mutations and every other leader-only route (test,
script, fleet, project, archive-retention and restart controls, and the
reverse-generator gateway) use the selectorless `apexload-controller-active`
Service; `deployments/k8s/leader_routes_test.go` derives the leader-only set
from the controller source and fails if the Ingress leaves one on the
all-replica Service. Its EndpointSlice records the durable execution-lease
owner/generation so an old leader cannot replace a successor; OIDC exchange
and other read traffic continue through the ordinary all-replica Service.

Each generator ordinal receives a retained PVC for its execution-fencing
high-water and generator-side run evidence awaiting controller ingestion.
Configure `generator.statePersistence.storageClassName` when the cluster has no
default StorageClass, and size it with `generator.statePersistence.size` (the
default is `10Gi`).

Generator runs also use a mandatory renewable controller lease. The chart ships
the fail-closed 60-second TTL, 10-second renewal, and 5-second abandonment drain;
its values schema caps renewal at 10 seconds so every allowed TTL retains at
least three renewal opportunities. The first upgrade from a tokenless release
requires a no-active-tests maintenance window because mixed controller/generator
versions intentionally reject new work. Follow the rollout gate and connectivity
drill in [Generator run supervision](../../../docs/ENTERPRISE_FLEET_AND_CAPACITY.md#generator-run-supervision).
The controller pod template checksums the shared ConfigMap, so changing the TTL
or renewal value triggers a controller rollout instead of leaving stale process
environment behind.

Generic import assets also use persistent storage by default. For a single
controller, configure `importAssets.persistence` or its StorageClass. When
`importAssets.persistence.enabled=false`, the chart mounts a bounded `emptyDir`
at `importAssets.root`; imported assets are writable but intentionally disappear
when the pod is replaced. Single-controller releases use a `Recreate` rollout so
the RWO claim is never mounted by overlapping controller revisions. HA
controllers must supply an RWX claim through
`importAssets.persistence.existingClaim`; copy pre-upgrade assets from
`/var/lib/apexload/bruno-artifacts` (legacy Helm import-only installs) into the
new claim before rollout. The generated generator discovery target uses the
effective chart namespace (`namespace.name`, falling back to the Helm release
namespace) unless `dataPlatform.generators` is set explicitly.

Controller evidence staging can use a separate persistent claim through
`archiveStaging.persistence`. It is disabled by default. HA requires a declared
ReadWriteMany claim with qualified POSIX locking, rename and fsync semantics.
Chart-created staging claims are retained on disable/uninstall. See
[shared controller staging](../../../docs/ARCHIVE_SOURCE_RETENTION.md#shared-controller-staging)
for values, Kustomize setup, migration, capacity limits and qualification boundaries.

Generator pods no longer assume a dedicated node pool. Clusters that used the
old defaults must set `generator.nodeSelector` and `generator.tolerations`
explicitly before upgrading if those scheduling constraints remain required.

Project Secrets are writable by default through the encrypted database
provider. Set `projectSecrets.provider=database` and supply one stable wrapping
key through `dataPlatform.secretName`. When `dataPlatform.createSecret=true`,
deployment automation may provide it through
`projectSecrets.wrappingMasterKey`. This key is required even when
`bruno.enabled=false`.

To store managed values in Azure Key Vault instead, set
`projectSecrets.provider=azure_key_vault`. The chart sets
`APEXLOAD_AZURE_KEY_VAULT_WRITE_ENABLED=true` in the controller ConfigMap; the
controller workload identity must have `Key Vault Secrets Officer`. Generators
never receive the write-enable setting. See
[Project Secrets](../../../docs/ADMIN_USER_GUIDE.md#application-and-project-secrets) for security and runtime
delivery details.

Java Vuser execution is also opt-in. Set `javaVuser.enabled=true` to add the
credential-minimized runner to each generator pod. The runner binds only the
shared pod loopback interface and receives no generator credentials or
platform-identity mounts. The stock non-privileged sidecar has no writable
cgroup v2 delegation and therefore supports legacy `full_lifecycle` execution
only; combined persistent imports fail capability preflight with
`persistent_lifecycle_unavailable`. Do not use a privileged host-cgroup mount
as a workaround. A persistent lifecycle requires a separately governed Windows
runner or Linux runner with a narrowly delegated cgroup subtree.

`javaVuser.runner.sharedJVM` passes the shared-JVM policy (many VUsers of one
group per JVM) to the runner. It is off by default and takes effect only on a
runner with that delegated containment; the stock sidecar keeps one JVM per
VUser and the run manifest says why. With `memoryBudgetMB: 0` the runner caps
its JVM budget at the container's memory limit, so size
`javaVuser.runner.resources.limits.memory` for the shared JVMs it should hold.
`javaVuser.runner.sharedJVM.threadMode` also admits LoadRunner thread mode
(`jvm_sharing: threads`), where libraries and their native code load once per
JVM as in LoadRunner.

The runner is released only in the `standard` coordinate: an empty
`javaVuser.runner.image.tag` derives
`<base image.tag>-standard`, including when controller/generator images use the
enterprise profile. Set an explicit runner tag for a signed custom image.
Supply precompiled classes/JARs through that image or set
`javaVuser.assets.existingClaim` to a read-only PVC; source compilation and
artifact upload are intentionally out of scope. See
[Java Vuser execution](../../../docs/PROTOCOL_SUPPORT.md#java-vuser-execution) for the JDK,
classpath, and trust contract.

Bruno native HTTP import remains available with `bruno.importEnabled=true`, a protected artifact PVC through `bruno.artifactPersistence.existingClaim`, and the existing wrapping key. Only controllers mount source artifacts. The physical PVC and artifact directory names remain unchanged, including `/var/lib/apexload-bruno`.

Bruno Runner is retired. The chart rejects `bruno.enabled=true` and no longer deploys a generator sidecar or its egress configuration. When upgrading a runner-enabled release with `--reuse-values`, pass `--set bruno.enabled=false`; retain the existing artifact PVC and wrapping key. The older `bruno.keyVaultKeyId` and `bruno.artifactMasterKey` aliases remain accepted. Canonical scripts remain stored but cannot execute. See [retired integrations](../../../docs/RETIRED_INTEGRATIONS.md).

The first start against an empty PostgreSQL schema builds the whole baseline
in one transaction (about 930 statements, one round trip each). On a database
with a high round-trip time that can take minutes, longer than the
controller's liveness window; a pod killed part way rolls the build back and
starts it again, so it can crash-loop without ever finishing. The controller
therefore has a startup probe on the liveness endpoint
(`/api/v1/system/health`): until it succeeds Kubernetes runs neither the
liveness nor the readiness probe. `controller.startupProbe.periodSeconds` ×
`controller.startupProbe.failureThreshold` is the time a start may take, 10 s
× 180 = 30 minutes by default (`timeoutSeconds` 3); raise `failureThreshold`
for a slower database, or set `controller.startupProbe.enabled=false` to drop
the probe. Later starts only inspect the schema and answer in seconds.

Set `certManager.enabled=true` when the cluster uses cert-manager to issue the
controller/generator mTLS secrets. If the platform syncs those secrets from Key
Vault CSI, leave `certManager.enabled=false` and create the Kubernetes Secrets
out of band.

## Top-Level Values Summary

| Key | Purpose |
|---|---|
| `namespace.*`, `image.*` | Target namespace creation/override and registry, repository names, tag, and pull policy for controller and generator images. |
| `controller.*`, `controller.ha.*`, `controller.scaleOut.*`, `restartControls.*` | Controller replicas, resource requests/limits, public URL, HA active Service settings, horizontal multi-slot scale-out (`enabled`, `maxSlots` defaulting to `2` in fixed mode or `8` when autoscaled, `standbys`, `autoscaling.*`, `peerSecretName`, `peerSecretKey`, `peerScheme`, `peerCASecretName`, `peerCASecretKey`, `peerTLSSecretName`, `peerListenerTLSSecretName`, `peerTLSServerName`, `peerMeshMTLS`, `peerPort`), and Kubernetes restart/scale RBAC controls. |
| `generator.*`, `generator.runSupervision.*`, `generator.statePersistence.*` | Generator StatefulSet replicas, resources, node placement, run supervision leases, and fencing/evidence PVC settings. |
| `dataPlatform.*`, `projectSecrets.*`, `workloadIdentity.*` | PostgreSQL/Redis/gRPC secret bindings, Azure Blob/Key Vault settings, project secret wrapping provider, and Azure Workload Identity bindings. |
| `importAssets.*`, `archiveStaging.*`, `bruno.*` | Persistent storage for imported script assets, controller archive staging, and protected Bruno HTTP import source artifacts. |
| `http3.*`, `tracing.*`, `javaVuser.*` | Optional HTTP/3 + QUIC tuning, OpenTelemetry OTLP trace export, and loopback Java Vuser sidecar configuration. |
| `ingress.*`, `networkPolicy.*`, `networkPolicy.egress.*`, `pdb.*` | Public TLS Ingress, ingress NetworkPolicies, optional egress profiles (`dns`, `targets`, `controllerExtraRules`, `generatorExtraRules`), and PodDisruptionBudget toggles. |
| `serviceMonitor.*`, `keda.*`, `certManager.*` | ServiceMonitor scrape settings, KEDA autoscaling (in-cluster Prometheus or Azure Monitor), and cert-manager mTLS certificate issuance. |

### Operational and Security Values Reference

| Value | Default | Operational / security behavior |
|---|---|---|
| `dataPlatform.keyVaultAllowedSecrets` | `""` | Exact comma-separated script-safe Key Vault secret names. Empty fail-closes Key Vault `{{secret.*}}` interpolation even when workload identity has vault read access. |
| `dataPlatform.azureMessagingAllowedNamespaces` | `""` | Exact comma-separated Event Hubs / Service Bus namespace FQDNs allowed to receive workload-identity bearer tokens (`auth_type: aad`). Empty disables AAD messaging auth. |
| `networkPolicy.egress.enabled` | `false` | Restricts controller and generator egress to `dns`, `targets` (TCP 80/443 and UDP 443 by default), control-plane gRPC, and explicit `controllerExtraRules` / `generatorExtraRules` (must list PostgreSQL, Redis, telemetry, and the Kubernetes API server — whenever `targets` does not allow TCP 443 to it (`targets.cidrs` empty/excluding it or `targets.tcpPorts` omitting 443) or the API server listens on a non-443 port, when `restartControls.enabled=true` or HA/scale-out is enabled — before enabling). |
| `http3.enabled`, `http3.preflight`, `http3.quic.*` | `false`, `report`, `0`/`false` | Enables HTTP/3 (`auto+h3` and exact `3`), controls pre-run QUIC handshake preflight (`off`, `report`, or `block`), and tunes `APEXLOAD_QUIC_*` window/packet limits (`0` keeps built-in defaults). |
| `controller.startupProbe.enabled`, `.periodSeconds`, `.timeoutSeconds`, `.failureThreshold` | `true`, `10`, `3`, `180` | Startup probe on `/api/v1/system/health`; liveness and readiness wait for it. The default 30 minutes (period × threshold) covers a first start that builds the PostgreSQL baseline on a high-latency database, which a liveness kill would roll back. |
| `tracing.enabled`, `tracing.endpoint`, `tracing.headersSecretName` | `false`, `""`, `""` | Enables opt-in OTLP trace export across controller and generators; collector auth headers are projected from `tracing.headersSecretName` (`tracing.headersSecretKey`, default `OTEL_EXPORTER_OTLP_HEADERS`) and never stored in values or the ConfigMap. |
| `controller.scaleOut.peerCASecretName`, `.peerCASecretKey`, `.peerListenerTLSSecretName`, `.peerTLSSecretName`, `.peerTLSServerName`, `.peerMeshMTLS` | `""`, `"ca.crt"`, `""`, `""`, `""`, `false` | Peer-hop transport security; with `scaleOut.enabled` rendering requires `peerMeshMTLS=true`, or `peerCASecretName` plus one of `peerListenerTLSSecretName` / `peerTLSSecretName` (controllers run with `APEXLOAD_ENV=production`, which refuses a plain-HTTP peer hop); setting both TLS values fails. `peerListenerTLSSecretName` (recommended; keys `tls.crt`, `tls.key`) sets `APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE`/`_KEY_FILE`, served by the dedicated peer port only; the API port, its probes and the ingress backend stay plain HTTP. `peerTLSSecretName` is controller-wide TLS as before: it sets `APEXLOAD_CONTROLLER_TLS_CERT_FILE`/`_KEY_FILE`, switches the probes to HTTPS, adds `nginx.ingress.kubernetes.io/backend-protocol: HTTPS` for NGINX ingress classes (an explicit non-HTTPS value fails rendering), and the peer port serves the same certificate. With either TLS value `APEXLOAD_CONTROLLER_PEER_SCHEME` defaults to `https` (`peerScheme=http` fails rendering) and `APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME` defaults to `apexload-controller.<namespace>.svc.cluster.local`, because peers dial Pod IPs; the certificate needs that DNS SAN. `peerCASecretName`/`peerCASecretKey` set `APEXLOAD_CONTROLLER_PEER_CA_FILE`, the only CA peers trust. `peerMeshMTLS=true` sets `APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true`, the operator's attestation that a mesh enforces mutual TLS between controller pods. |

### Microsoft Entra sign-in

Set `auth.entra.enabled` and provide the tenant ID, client ID, registered callback
and sign-out return URLs, and the name of an existing Kubernetes Secret. Use
`https://<dashboard-host>/api/v1/auth/callback` and
`https://<dashboard-host>/?signed_out=1`. Populate the Secret with
`APEXLOAD_ENTRA_CLIENT_SECRET` and a strong shared
`APEXLOAD_AUTH_SESSION_SECRET`. For Graph with a client secret, also set
`APEXLOAD_ENTRA_GRAPH_CLIENT_SECRET`.

Set `auth.entra.adminGroupId` to seed the first administrator mapping. All HA
replicas use the same Secret. Existing databases keep their configured provider
until an explicit settings change. Follow the
[authentication runbook](../../../docs/AUTH_RBAC_OPERATIONS_RUNBOOK.md) for
migration and recovery.

### Customer network constraints (JFrog, extra CA, proxy, NGINX)

For AKS deployments behind corporate proxies, TLS inspection, private
registries, or customer-managed NGINX (see
[AKS network requirements](../../../docs/AKS_NETWORK_REQUIREMENTS.md) and the
ready-to-edit values examples):

- `examples/aks-egress-locked.yaml`: HTTP(S) load traffic leaves through the
  application proxy (`proxy.httpEngineDefaultMode: system`), and pods may not
  open direct connections to targets. Targets that match `proxy.noProxy` are
  still dialled directly and need their own egress rule.
- `examples/aks-egress-locked-direct-targets.yaml`: an overlay applied after
  the first file (`-f` twice, in that order) for internal systems under test
  that generators reach directly (`httpEngineDefaultMode: none`, the target
  CIDRs, and a `noProxy` that names the target host suffixes).

Do not combine `httpEngineDefaultMode: none` with an empty
`networkPolicy.egress.targets.cidrs`: the engine then dials targets directly
and the NetworkPolicy drops every connection.

Checks the chart makes at render time (each fails with a message that names
the fix):

- `proxy.httpProxy` or `proxy.httpsProxy` requires `proxy.noProxy`.
- `controller.service.type: LoadBalancer` requires
  `controller.service.internal: true` or `false` (or the Azure internal load
  balancer annotation set to exactly `"true"` or `"false"`).
- A `LoadBalancer` Service with `networkPolicy.enabled` requires
  `networkPolicy.ingressFrom` and an explicit
  `controller.service.externalTrafficPolicy`.
- `controller.ha.enabled` (scale-out off) with a `LoadBalancer` Service
  requires `controller.service.haLeaderRoutingHandled: true`.

Both checks apply to a `LoadBalancer` Service whether or not the chart's
Ingress is enabled (`ingress.enabled` defaults to `true`; if the Ingress is
your entry point, keep `controller.service.type: ClusterIP`). They apply to a
`NodePort` Service only when `ingress.enabled: false`: a node port beside the
Ingress is a backend type some ingress controllers need, and the Ingress path
works, but traffic sent straight to the node port is then still subject to
the NetworkPolicy and is not split by leader.

Settings:

- `image.pullSecrets`: list of secret-name strings or `{name: <secret>}`
  objects attached to both ServiceAccounts, the controller Deployment, and
  every generator StatefulSet pod spec (covering the `java-vuser-runner`
  sidecar).
- `trustedCA.configMap` / `trustedCA.key` (default `ca.crt`): mounts the CA
  ConfigMap read-only at `/etc/apexload/extra-ca` on controller and generator
  containers and sets `SSL_CERT_DIR=/etc/ssl/certs:/etc/apexload/extra-ca` and
  `NODE_EXTRA_CA_CERTS=/etc/apexload/extra-ca/<key>`. Concatenate multiple PEM
  root CAs into that single file for Node. Chromium browser VUsers use their
  own NSS database (not `SSL_CERT_DIR`), and Java Vusers use their JVM
  `trustStore`; see the network requirements guide for workarounds.
  The processes read the bundle once at startup and the chart does not own
  the ConfigMap, so after rotating the CA change `trustedCA.revision` (any
  short label, such as a date; quote it or use `--set-string`, because an
  all-digit value is read as a number) to roll the controller and generator
  pods, or restart them yourself.
- `proxy.*`: pod-level `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` (upper and lower
  case), `APEXLOAD_INTEGRATION_PROXY` (`controller`; `off`, `env`, or
  `env-strict`, which refuses integration targets the controller cannot
  resolve and check instead of forwarding them to the proxy unchecked), and
  `APEXLOAD_HTTP_PROXY_MODE_DEFAULT` (`controller` and `generator`), with
  independent `controllerEnabled` / `generatorEnabled` toggles for
  `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` (explicit `httpEngineDefaultMode` and
  `integrationProxy` values are still emitted so opt-outs (`"none"`/`"off"`)
  take effect even when the role toggle is `false`, inline URL credentials are
  rejected, and the loopback `java-vuser-runner` sidecar never receives proxy
  env vars). `proxy.noProxy` is required whenever a proxy URL is set and at
  least one role toggle is on; start from the list in
  `examples/aks-egress-locked.yaml`. Prefer pod-level injection over
  AKS node-level `http_proxy_config` when node/OS pulls must stay on a Bastion
  UDR; on clusters with AKS `http_proxy_config` already enabled, use pod
  annotation `kubernetes.azure.com/no-http-proxy-vars: "true"` to opt out.
- `controller.service.*`: configure `type` (`ClusterIP`, `NodePort`, or
  `LoadBalancer`), `internal`, `annotations`, `externalTrafficPolicy`,
  `loadBalancerIP`, and `loadBalancerSourceRanges`. `internal: true` adds
  `service.beta.kubernetes.io/azure-load-balancer-internal: "true"`; without
  it Azure creates a **public** load balancer on the controller's plain-HTTP
  port, so a `LoadBalancer` render fails until `internal` is `true` or
  `false`. With `externalTrafficPolicy: Local` the controller sees the client
  address and `networkPolicy.ingressFrom` lists the NGINX or client CIDRs;
  with `Cluster` it sees a node address. For `LoadBalancer` or `NodePort`,
  metrics port `9091` moves to a separate `ClusterIP`
  `Service/apexload-controller-metrics`.
  When `ingress.enabled=false`, set `controller.publicURL` to a clean HTTPS URL.
  In non-scale-out HA mode (`controller.ha.enabled=true` without
  `controller.scaleOut.enabled=true`), `Service/apexload-controller` balances
  across all replicas while `apexload-controller-active` remains `ClusterIP`
  only, so leader-only API calls would reach followers and return HTTP 503.
  The chart refuses that combination for a `LoadBalancer` Service (and for a
  `NodePort` Service when `ingress.enabled=false`) unless
  `controller.service.haLeaderRoutingHandled=true`; set it only after your
  external proxy sends the leader-only paths to `apexload-controller-active`
  by another route. The Ingress path (`controller.service.type: ClusterIP`)
  routes them for you and is the supported HA topology. When `controller.scaleOut.enabled=true`
  and `ingress.enabled=false`, peer forwarding does **not** cover
  `/api/v1/generator-gateway` or `/api/v1/generator-gateway/slots/{slot}` and the
  Ingress `/internal` block is gone — expose `apexload-controller-active` and
  each active `apexload-controller-slot-<n>` (`1..maxSlots-1`) via separate
  internal LB Services with `externalTrafficPolicy: Cluster` (segment-bounded
  slot matching), block `/internal` in external NGINX, and satisfy the mixed
  `Local`+`Cluster` NetworkPolicy/NSG requirements in
  [AKS network requirements](../../../docs/AKS_NETWORK_REQUIREMENTS.md#ingress-options).
- `networkPolicy.ingressPodLabels` / `networkPolicy.ingressFrom`: combine
  `ingressPodLabels` with `ingressNamespace` on the same `from` peer entry
  (required when NGINX runs in a shared namespace such as `kube-system`), or
  supply `ipBlock` `{cidr, except}` entries for an external NGINX appliance (set
  `ingressNamespace: ""` to drop the namespace allow rule).
