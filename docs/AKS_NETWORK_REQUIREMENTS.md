# AKS Network Requirements Under Customer Constraints

Status: Current

This guide answers networking, egress, proxy, TLS inspection, private endpoint,
registry, and ingress questions for deploying APEX Load on Azure Kubernetes
Service (AKS) inside customer-controlled networks where:

- Inbound traffic enters through a customer NGINX load balancer and NSG rules.
- Outbound traffic exits through a customer bastion firewall or explicit HTTP
  proxy (with no Azure Firewall).
- Container images and build artifacts come only from JFrog Artifactory or a
  Microsoft/ACR artifact cache.

It covers every supported combination of:

- **Egress**: transparent UDR route to the firewall, explicit HTTP(S) proxy, or both.
- **NGINX**: external appliance outside AKS, or in-cluster NGINX controller.
- **Images**: APEX Load published images mirrored to JFrog, or in-house builds.
- **Infrastructure**: customer landing zone (BYO VNet/subnets/DNS) or APEX Load Terraform.

---

## Direct answers to the Solution Architect

### 1. Does the deployment team need networking from AKS to PostgreSQL and Redis?

**Yes — from the controller node pool/pods only.** Load generator pods never
connect to PostgreSQL or Redis.

- **PostgreSQL** (`APEXLOAD_STORE=postgres`, `APEXLOAD_DATABASE_URL`): uses
  `pgx` over plain TCP port `5432` with `sslmode=require`.
- **Redis** (`APEXLOAD_CACHE_BACKEND=redis`, `APEXLOAD_REDIS_URL`): uses
  `go-redis` (single-node client) over TLS — TCP port `10000` for **Azure
  Managed Redis** (recommended) or TCP port `6380` for legacy **Azure Cache
  for Redis**. On Azure Managed Redis use a single-endpoint clustering policy:
  `NoCluster` (the repository Terraform default; Microsoft limits it to 25 GB
  and below) or `EnterpriseCluster`. Do **not** use `OSSCluster`: it needs a
  cluster-aware client and extra shard ports (`85xx`), which the single-node
  client and the rules in this guide do not cover.
- **Cannot traverse an HTTP proxy**: both protocols are raw TCP, not HTTP.
- **Recommended topology**:
  - Place Private Endpoints for PostgreSQL and Redis in a dedicated private
    endpoint (PE) subnet.
  - Provide private DNS zones resolvable from AKS:
    - `privatelink.postgres.database.azure.com`
    - `privatelink.redis.azure.net` (Azure Managed Redis) or
      `privatelink.redis.cache.windows.net` (legacy Azure Cache for Redis)
    - Either link the zones to the AKS VNet, or resolve them through your DNS
      forwarders / Azure DNS Private Resolver (see
      [DNS forwarding](#dns-forwarding-for-centrally-owned-zones) for which
      zone names to forward and where the forwarder must sit).
  - Allow NSG traffic from the **AKS node subnet CIDRs** to the PE subnet:
    - PostgreSQL: TCP `5432`
    - Redis: TCP `10000` (Azure Managed Redis) or TCP `6380` (legacy Azure Cache)
  - Because **Azure CNI Overlay** SNATs pod source addresses to the node IP for
    traffic leaving the **cluster** (outside the overlay Pod CIDR — e.g. to
    Private Endpoints, VNet services, or the internet), NSG rules for
    cluster-egress destinations must match the **node subnet CIDRs**, not the
    pod CIDR.
- **Interaction with the egress firewall (UDR)**: A Private Endpoint's `/32`
  system route takes precedence over a `0.0.0.0/0` UDR, so PE traffic stays on
  the Azure backbone and **does not cross the bastion firewall**. Steering PE
  traffic through the firewall requires **all three** of:
  1. Setting `privateEndpointNetworkPolicies` on `private-endpoints` to
     `RouteTableEnabled` or `Enabled` (these enum values are mutually exclusive
     with `NetworkSecurityGroupEnabled` — use **`Enabled`** if you also want the
     PE subnet NSG rules 100–4096 to apply).
  2. Attaching an explicit UDR whose prefix covers the PE subnet or IP (at least
     as specific as the VNet prefix) to the **client subnets** (`aks-system` /
     `aks-generators`), because a `0.0.0.0/0` default route still loses to the
     `/32` system route and attaching the UDR only on `private-endpoints` does
     not steer client-to-PE traffic.
  3. Ensuring symmetric return traffic through stateful third-party NVAs via
     NVA **SNAT** or applying the Azure **resource tag**
     `disableSnatOnPL = "true"` (`tags = { disableSnatOnPL = "true" }`) on the
     NVA NIC (VM-based) or VMSS resource (changing the tag causes a one-time
     reset of active long-running PE connections), since Azure PE return traffic
     bypasses UDRs on `private-endpoints`. **If using NVA SNAT together with
     `privateEndpointNetworkPolicies = "Enabled"`, add the Bastion NVA's SNAT
     IP/subnet to `private-endpoints` Inbound NSG rules `100`–`140`**, or row
     `4096` (`Deny Any`) will drop the SNATed traffic. In the repository
     Terraform, put the SNAT address in
     `private_endpoint_allowed_source_cidrs`; it opens every port of the
     endpoints that are deployed (`443`, `5432`, Redis `10000` or `6380`, SMB
     `445`, Event Hubs `5671`/`9093`). If a single SNAT
     IP/subnet is shared by `aks-system` and `aks-generators`, enforce
     `aks-system`-only access to `5432`, `6380`/`10000`, and `445` in the
     Bastion NVA firewall policy (or assign distinct SNAT IPs per node subnet).
- **Important Azure constraints**:
  - **Do not use PostgreSQL VNet injection (delegated subnet)** behind a
    `0.0.0.0/0`-to-NVA default route. Microsoft does not support that setup
    for PostgreSQL Flexible Server high availability. Use Private Endpoints
    instead.
  - **Azure Cache for Redis Basic, Standard, and Premium retire on
    2028-09-30** (the Enterprise and Enterprise Flash tiers retire earlier,
    on 2027-03-31). Prefer Azure Managed Redis (port `10000`).
  - **Authentication**: APEX Load currently supports password authentication
    for PostgreSQL and access-key authentication for Redis. Microsoft Entra
    (AAD) token authentication is not supported for either datastore.

### 2. Does AKS connect to Blob Storage? Is it write-only or read/write?

**Yes — and the controller both reads and writes.** Load generator pods do
not connect to Blob Storage, with one exception: in images built with the
`eventhubs_real` tag, an Event Hubs **processor-mode** script stores its
checkpoints in a Blob container, so generators running such scripts need the
Blob endpoint and a Blob data role on that checkpoint account.

When `APEXLOAD_ARCHIVE_BACKEND=azure_blob`, the controller uses Blob Storage for:

- **Writes**: run-evidence archives, import assets (when the metadata store
  provides `ImportAssetStore`, which both PostgreSQL and SQLite do), replay
  artifacts, and library archives.
- **Reads**: report viewing, file downloads, and `java-classpath` asset
  fallbacks.
- **Lists and deletes**: retention cleanup and readiness reachability checks.

*(In the shipped AKS manifests, `APEXLOAD_ARCHIVE_BACKEND=azure_blob` still
writes uploaded import assets and serves `java-classpath` fallback reads from
Blob Storage even when `APEXLOAD_IMPORT_ASSET_DIR` is set to
`/var/lib/apexload-import-assets`; that mounted PVC holds local
file/fallback data and `APEXLOAD_BRUNO_ARTIFACT_ROOT`.)*

Required setup:

- A `blob` Private Endpoint in the PE subnet with private DNS zone
  `privatelink.blob.core.windows.net`.
- Assign the **Storage Blob Data Contributor** role on the storage account to
  the controller's workload identity.
- No account keys or SAS tokens are used (`shared_access_key_enabled = false`
  in the repository Terraform).
- HTTPS egress through the bastion firewall (or explicit proxy) to
  `login.microsoftonline.com:443` (or your sovereign-cloud authority host) for
  workload-identity federated token exchange.
- **Azure Files for `aks-ha`:** The multi-controller HA overlay uses Azure
  Files (`azurefile-csi`, SMB TCP `445`) for the shared `ReadWriteMany`
  import-assets PVC. Dynamic provisioning with the built-in `azurefile-csi`
  StorageClass creates a separate Storage Account in the `MC_*` node resource
  group without a Private Endpoint. Choose one of two patterns:
  - **Dynamic private-endpoint provisioning (recommended):** Create a custom
    StorageClass (`provisioner: file.csi.azure.com`) with
    `networkEndpointType: privateEndpoint` (omitting `storageAccount`, setting
    `vnetResourceGroup`/`vnetName`/`subnetName` if targeting a dedicated PE
    subnet, and setting `privateDnsZoneResourceGroup` when
    `privatelink.file.core.windows.net` lives in a central hub/landing-zone
    resource group) and set the `import-assets` PVC's `storageClassName` to it
    **before** PVC creation (or recreate the PVC, because
    `spec.storageClassName` is immutable). This creates a dedicated Storage
    Account and Private Endpoint and requires the AKS cluster identity to hold
    `Network Contributor` on the **resource group that holds the VNet** (the
    driver creates the Private Endpoint there; a role scoped only to the VNet
    or subnet is not enough) and `Private DNS Zone Contributor` on
    `privatelink.file.core.windows.net`, or on its resource group if the
    driver has to create the zone (plus `Storage Account Contributor` or
    `Contributor` if `resourceGroup` is overridden outside `MC_*`). The driver
    expects a VNet link named `<vnetName>-vnetlink`; if the zone is already
    linked to the VNet under another name, set `vnetLinkName` to that name.
    Do not add the `nobrl` mount option: the controllers rely on file locks
    across nodes on this share.
    The Kustomize component
    `deployments/k8s/components/azurefile-private-endpoint` provides this
    StorageClass (`apexload-azurefile-private`) and points the PVC at it.
  - **Pre-provisioned / static (BYOS):** Provision a dedicated Storage Account
    with a `file` Private Endpoint and `privatelink.file.core.windows.net`, then
    bind the PVC to a static PV. (Note that the repository Terraform's
    `azurerm_storage_account.main` sets `shared_access_key_enabled = false`, so
    default key-based `azurefile-csi` mounts cannot use it.)
- **Alternative for single-controller (non-HA) deployments:** Set
  `APEXLOAD_ARCHIVE_BACKEND=filesystem` backed by an Azure Disk PVC to avoid a
  storage account entirely. Multi-controller HA deployments require shared
  Blob Storage and cannot use a local Azure Disk PVC for archives.

### 3. Other connections and platform requirements to plan for

- **Key Vault:** Private Endpoint (`privatelink.vaultcore.azure.net`) over TCP
  `443`. The controller reads and rotates pre-existing APEX-managed secrets (new
  secret creation is not supported by the Key Vault store adapter; provision
  entries in Key Vault first) plus optional envelope-wrapping keys. Managed
  `AzureKeyVaultStore` reads/rotations require
  `APEXLOAD_AZURE_KEY_VAULT_WRITE_ENABLED=true` (enabled in the AKS Kustomize
  base; Helm requires `projectSecrets.provider=azure_key_vault`). Read-only
  `{{secret.*}}` script interpolation (on generators and controller
  preflight/local runs) is gated separately by
  `APEXLOAD_AZURE_KEY_VAULT_ALLOWED_SECRETS` / `dataPlatform.keyVaultAllowedSecrets` (empty
  by default, which disables Key Vault interpolation; managed
  `AzureKeyVaultStore` reads/rotations do not consult that allowlist).
- **Microsoft Entra ID:** Outbound TCP `443` to `login.microsoftonline.com`
  (or `login.microsoftonline.us`, or `login.partner.microsoftonline.cn` /
  `login.chinacloudapi.cn`, for sovereign clouds) for workload-identity token exchange and Entra SSO sign-in.
- **AKS control plane & bootstrap:** AKS requires outbound access to Microsoft
  Container Registry (`mcr.microsoft.com`, `*.data.mcr.microsoft.com`,
  `mcr-0001.mcr-msedge.net`), `management.azure.com`,
  `login.microsoftonline.com`, `packages.microsoft.com`,
  `packages.aks.azure.com` / `acs-mirror.azureedge.net`, and
  `*.hcp.<region>.azmk8s.io` (full list under
  [AKS-required FQDNs](#1-aks-required-fqdns)). A **private AKS cluster**
  removes the API-server path through the egress firewall.
- **Cluster identity permission for internal load balancers:** an internal
  Azure Load Balancer Service on your own VNet (either ingress topology below
  when it uses an internal LB) needs the AKS **cluster identity** to hold
  `Network Contributor` on the VNet, or at least read/join on the subnet.
  Without it the Service stays `Pending`. The repository Terraform grants this
  in the customer-network modes (`userDefinedRouting`/`none`, bring-your-own
  VNet, private cluster) and when managed NGINX is `Internal`. For other
  internal load balancers on a default cluster set
  `aks_manage_network_role_assignments = true`, and list a separate load
  balancer subnet in `aks_load_balancer_subnet_ids`. If Terraform may not
  assign roles on your VNet, set it to `false` and have the owner grant what
  the `aks_control_plane_required_role_assignments` output lists.
- **Load-test traffic (generators -> systems under test):** Generators send
  high-volume HTTP/1.1, HTTP/2, HTTP/3 (UDP `443`), WebSocket, gRPC, or
  messaging traffic to target systems under test (SUTs). If load traffic
  traverses the bastion firewall, the firewall's throughput, NAT port table, and
  inspection latency become part of every test result. Route generator-to-SUT
  traffic directly (bypassing the bastion firewall where possible) or give the
  generator subnet dedicated firewall capacity and bypass rules.
- **Container images:**
  - **AKS system/bootstrap images** can come only from **MCR** or a private
    **ACR Artifact Cache** (network-isolated cluster bootstrap profile).
    Microsoft documents no other source, so JFrog Artifactory cannot serve AKS
    system/bootstrap images. MCR egress is removed only on a network-isolated
    cluster (outbound type `none`, or `block` in preview); with `userDefinedRouting` (the confirmed
    topology) keep the MCR entries on the firewall even if an ACR cache is
    configured.
  - **Third-party add-on images** you install yourself (cert-manager,
    kube-prometheus-stack, your NGINX controller) come from `quay.io`,
    `registry.k8s.io`, `docker.io` or `ghcr.io` by default. Mirror them through
    JFrog or ACR cache rules and override the image registry in each chart.
  - **APEX Load application images** can be pulled from JFrog Artifactory using
    Kubernetes `imagePullSecrets`. Kubelet managed-identity (`AcrPull`) works
    only for ACR.
- **Ingress controller lifecycle warning:** Microsoft's security patch window
  for the AKS managed NGINX (Web Application Routing) add-on ended in November
  2026, and upstream `ingress-nginx` is retired. Plan for either an external
  customer-managed load balancer/NGINX appliance forwarding to an internal
  Azure Load Balancer Service, or a supported alternative ingress controller
  (if running NGINX inside `kube-system` or a dedicated namespace, track its
  support lifecycle).

### 4. Confirmed customer topology: hybrid egress and `kube-system` NGINX

Based on administrator clarification, the primary customer pattern combines
two standard AKS layers rather than contradicting alternatives:

- **Hybrid two-layer outbound egress:**
  - **Layer 1 — Bastion firewall via UDR (`aks_outbound_type = "userDefinedRouting"`, `0.0.0.0/0 -> VirtualAppliance`):**
    Carries AKS node/OS/kubelet HTTPS and binary/image downloads
    (`mcr.microsoft.com`, `*.data.mcr.microsoft.com`, `mcr-0001.mcr-msedge.net`,
    `packages.microsoft.com`, `packages.aks.azure.com`,
    `acs-mirror.azureedge.net`, `management.azure.com`,
    `login.microsoftonline.com`, `*.hcp.<region>.azmk8s.io`) plus non-HTTP
    ("binary") TCP/UDP
    protocols. PostgreSQL (`5432`) and Redis (`10000`/`6380`) remain on VNet
    Private Endpoints whose `/32` system routes bypass the `0.0.0.0/0` UDR.
  - **Layer 2 — Explicit HTTP(S) proxy (pod-level `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY`):**
    Carries application-pod HTTP/HTTPS egress — controller Entra ID token
    exchange (`login.microsoftonline.com:443`) and external HTTP(S) integrations
    (`APEXLOAD_INTEGRATION_PROXY=env`). Private Endpoint client hostnames and
    DNS suffixes (`.postgres.database.azure.com`, `.redis.azure.net`,
    `.redis.cache.windows.net`, `.blob.core.windows.net`,
    `.file.core.windows.net`, `.vault.azure.net`, `.vaultcore.azure.net`,
    `.servicebus.windows.net`, `.azurecr.io`, `.azmk8s.io`) and cluster/VNet
    CIDRs stay in `NO_PROXY` (raw-TCP `pgx`/`go-redis` clients also ignore HTTP
    proxy variables), and internal controller-to-generator gRPC bypasses
    environment proxies via `grpc.WithNoProxy()`.
  - **Keep AKS node-level `aks_http_proxy_config` disabled (`null`):** Enabling
    cluster-level `http_proxy_config` routes node/containerd OS binary and image
    pulls through the application HTTP proxy instead of the Bastion UDR and
    injects proxy env vars into every pod in the cluster, `kube-system`
    included. Use pod-level Helm
    `proxy.*` or Kustomize `deployments/k8s/components/proxy` instead. (If an
    existing cluster already enables AKS `http_proxy_config`, opt pods out with
    annotation `kubernetes.azure.com/no-http-proxy-vars: "true"` and apply only
    the desired pod-level env vars.)
  - **Controller vs. generator proxy modes (three distinct options):**
    1. `proxy.generatorEnabled: false` — neither generator SDK/Entra calls nor
       SUT load traffic use the HTTP proxy; all generator egress exits via
       Bastion UDR rows `105`/`110` (requires `login.microsoftonline.com:443`
       allowed on Layer 1 when generators resolve Key Vault `{{secret.*}}` or
       Event Hubs AAD).
    2. `proxy.generatorEnabled: true` + `APEXLOAD_HTTP_PROXY_MODE_DEFAULT=none`
       — generator SDK/Entra token exchange uses `HTTPS_PROXY` while HTTP
       load-test traffic to SUTs stays direct on Layer 1. The mode setting
       covers the HTTP request engine only. These generator clients **always**
       honor environment proxies, whatever the mode, unless their targets are
       excluded via `NO_PROXY`: **WebSocket** and **gRPC** load-test traffic,
       HTTP-protocol **OAuth token fetches**, **Kafka OAuth** and **schema
       registry** calls, the **browser session-JWT bridge**, **Appium**
       WebDriver calls, and **OTLP trace exports** when
       `APEXLOAD_OTEL_ENABLED=true`. For gRPC SUT load traffic and
       `otlptracegrpc`, `grpc-go` checks `HTTPS_PROXY` (not `HTTP_PROXY`
       alone) because it builds an `https://` target URL for proxy lookup.
       Reverse-connected generator enrollment also uses the environment proxy
       by default. Set `APEXLOAD_REVERSE_GENERATOR_PROXY=off` on the generator
       to dial the controller directly, or list the controller host in
       `NO_PROXY`. The generator logs the value in effect at startup. A
       `socks5://` proxy works for HTTP and WebSocket load traffic and for
       reverse enrollment, but not for gRPC, OTLP gRPC export or the
       controller's integration clients; use an `http://` or `https://`
       proxy.
    3. `proxy.generatorEnabled: true` + `APEXLOAD_HTTP_PROXY_MODE_DEFAULT=system`
       — both generator SDK/Entra calls and HTTP load-test traffic exit through
       the application HTTP proxy.
- **In-cluster NGINX pods in `kube-system` + Azure Standard Load Balancer:**
  Saying the Azure Load Balancer is "outside AKS" (in the cluster or `MC_*`
  resource group) while NGINX pods run inside `kube-system` is standard AKS
  architecture, not a contradiction:
  - **Case A (Kubernetes-managed LB):** A `Service` of `type: LoadBalancer` for
    NGINX in `kube-system` provisions an Azure Standard LB in the AKS-managed
    `MC_*` node resource group (optionally referencing a static Public IP or
    internal subnet in the main cluster RG), forwarding TCP `80`/`443` plus
    `AzureLoadBalancer` health probes (`inbound_destination_ports = ["80", "443"]`
    with default Floating IP enabled; if
    `service.beta.kubernetes.io/azure-disable-load-balancer-floating-ip: "true"`
    is set, Azure LB forwards to the allocated `NodePort` `30000–32767`, so set
    `inbound_destination_ports` to those `NodePort`s instead). Because
    Kubernetes defaults `externalTrafficPolicy` to `Cluster` even on
    single-controller non-HA deployments, either label the `loadgen` node pool
    `node.kubernetes.io/exclude-from-external-load-balancers=true` (at the AKS
    node-pool level, preserving existing labels such as
    `apexload.io/node-pool=generators` because `update --labels` and Terraform
    `node_labels` replace the entire label map) / set
    `externalTrafficPolicy: Local` on the NGINX Service, or allow the
    conditional `aks-generators` NSG rules (`110`, `115`, `102`) below.
  - **Case B (External IaC-managed LB in main cluster RG):** An
    admin/Terraform-created Azure Load Balancer in the main cluster RG targets
    the VMSS backend pool hosting the NGINX pods (typically `system` — avoid
    adding `loadgen` unless NGINX is scheduled there) on NGINX `NodePort`s
    (`30000–32767`) or `hostPort`s (`80`/`443`; requires NGINX pods scheduled on
    every backend node). Set Terraform `inbound_destination_ports` to those
    exact backend ports (for example `["30080", "30443"]` or `["80", "443"]`).
  - **Asymmetric-routing warning with Layer 1 `0.0.0.0/0 -> Bastion NVA` UDR:**
    Azure Standard LB is an L4 pass-through load balancer that preserves the
    original client source IP. If a **public/external** LB (Case A or Case B)
    receives direct client traffic while `aks-system` sends replies through
    `0.0.0.0/0 -> Bastion NVA`, the stateful NVA drops return packets for
    sessions it never opened. Either route inbound traffic through the Bastion
    NVA via DNAT or use an **internal** LB whose client CIDRs route
    symmetrically.
  - **Critical `kube-system` NetworkPolicy hardening:** `kube-system` also runs
    CoreDNS, metrics-server, and AKS system agents. Allowing only
    `namespaceSelector: kube-system` would expose controller port `8080` to
    every pod in `kube-system`. Require **both**
    `networkPolicy.ingressNamespace: kube-system` **and**
    `networkPolicy.ingressPodLabels` (for example
    `{"app.kubernetes.io/name": "ingress-nginx", "app.kubernetes.io/component": "controller"}`),
    rendered on the **same** `from` peer entry (`namespaceSelector` AND
    `podSelector`, not two separate OR'd entries).

---

## Traffic matrix

| Source | Destination | Port | Protocol | Required | Proxyable | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| Customer NGINX / clients | Controller Service / Ingress | `80`, `443` (or `8080` behind LB) | TCP (HTTP/HTTPS/WS) | Yes | N/A | Inbound dashboard, REST API, and WebSockets (`/api/v1/ws`, `/api/v1/tests/{id}/stream`). Allow `AzureLoadBalancer` health probes. |
| Prometheus / monitoring | Controller metrics port | `9091` | TCP (HTTP) | Optional | No | Scraped inside the cluster by Prometheus for KEDA scaling and dashboards. Never expose through public ingress. |
| KEDA operator (`kube-system`) | Prometheus (`monitoring` namespace) | `9090` | TCP (HTTP) | Yes (KEDA autoscaling) | No | In-cluster only. The generator `ScaledObject` queries Prometheus for the scaling metric; if this is blocked the fleet stops scaling and stays at its current replica count. With Azure Monitor managed Prometheus the query goes to `*.prometheus.monitor.azure.com:443` instead. |
| Controller pods | Generator pods (headless DNS) | `9090` | TCP (gRPC / mTLS) | Yes | **No** | Control-plane RPC. Must bypass HTTP proxies (see `NO_PROXY` template). |
| Controller pods | Controller pods (scale-out) | `8080`, `8090` | TCP (HTTP/HTTPS) | Optional | **No** | Only when multi-controller scale-out is enabled. Peer listener uses dedicated port `8090`. |
| Controller pods | PostgreSQL Flexible Server (PE) | `5432` | TCP (PostgreSQL TLS) | Yes | **No** | Plain TCP; `sslmode=require`; password auth only. |
| Controller pods | Azure Managed Redis (PE) | `10000` | TCP (Redis TLS) | Yes (HA/shared) | **No** | Plain TCP (`rediss://`); access-key auth only. |
| Controller pods | Azure Cache for Redis legacy (PE) | `6380` | TCP (Redis TLS) | Legacy only | **No** | Retires 2028-09-30. Prefer Azure Managed Redis. |
| Controller pods | Azure Blob Storage (PE) | `443` | TCP (HTTPS) | Yes (object archives) | Bypass via `NO_PROXY` with PE (HTTPS-proxyable only if public) | Read, write, list, and delete. Workload identity in the shipped Terraform/AKS baseline (`shared_access_key_enabled = false`). |
| Controller pods (`aks-ha`) | Azure Files (PE) | `445` | TCP (SMB) | Yes for `aks-ha` | **No** | Shared RWX `import-assets` PVC (`azurefile-csi`). |
| Controller pods | Azure Key Vault (PE) | `443` | TCP (HTTPS) | Yes (if KV enabled) | Bypass via `NO_PROXY` with PE (HTTPS-proxyable only if public) | Managed `AzureKeyVaultStore` (requires `APEXLOAD_AZURE_KEY_VAULT_WRITE_ENABLED=true`; Helm `projectSecrets.provider=azure_key_vault`) reads/rotates pre-provisioned secrets (no allowlist) and optional envelope key wrapping; `{{secret.*}}` interpolation uses `APEXLOAD_AZURE_KEY_VAULT_ALLOWED_SECRETS` / `dataPlatform.keyVaultAllowedSecrets`. |
| Generator pods | Azure Key Vault (PE) | `443` | TCP (HTTPS) | Optional | Bypass via `NO_PROXY` with PE (HTTPS-proxyable only if public) | Read-only `{{secret.*}}` resolution (when allowlisted). |
| Controller & generator pods | Entra ID (`login.microsoftonline.com`) | `443` | TCP (HTTPS) | Yes (workload identity / SSO) | Yes | Federated token exchange and optional Entra SSO. |
| Controller & generator pods | Kubernetes API server | `443` | TCP (HTTPS) | Controller (yes); generator (no) | **No** | In-cluster restart controls and HA EndpointSlice updates. Generator pods do not mount K8s API tokens. On a **non-private** cluster, pods reach the API server by its public **IP**, so an FQDN-only firewall rule blocks them: allow TCP `443` to the API server IP, or annotate the controller pods with `kubernetes.azure.com/set-kube-service-host-fqdn: "true"` so they use the `*.hcp.<region>.azmk8s.io` name. A private cluster avoids this. |
| AKS nodes | MCR / ACR Artifact Cache / ACR PE | `443` | TCP (HTTPS) | Yes | Optional (Bastion UDR recommended) | System and application image pulls. Keeping AKS node-level `aks_http_proxy_config` disabled keeps node pulls on the Bastion UDR; ACR PE avoids firewall hairpin. |
| AKS nodes | AKS control plane (`*.hcp.<region>.azmk8s.io`) | `443` | TCP (HTTPS / Konnectivity) | Yes (non-private) | Yes via `aks_http_proxy_config` (no TLS inspection); Layer 1 UDR when `null` | Eliminated on private AKS clusters for API calls (legacy non-Konnectivity clusters also used TCP `9000`). |
| Generator pods | Systems under test (SUTs) | Target-specific (e.g. `80`, `443`) | TCP / UDP (HTTP/3 `443`) | Yes | Optional for HTTP/WS/gRPC (HTTP/3 UDP `443` and non-HTTP TCP/UDP protocols such as SQL, Kafka, AMQP, DNS/TCP/UDP/FTP/SMTP/POP3/IMAP/LDAP cannot traverse an HTTP proxy) | Prefer direct routing; bastion firewall capacity skews load-test results. |
| Controller & generator pods | Azure Event Hubs (PE) | `443`, `5671`, `9093` | TCP (HTTPS/AMQP/Kafka) | Optional | **No** | Only when Event Hubs load tests or controller sender roles run against a private namespace. AMQP `5671` and Kafka `9093` cannot traverse an HTTP proxy. Processor-mode scripts also read and write checkpoints in a Blob container (`443`). |
| Controller pods | External integrations (GitHub, Dynatrace, Elastic, Prometheus, Grafana, Power BI, Confluence, LLM, webhooks) | `443` (or custom) | TCP (HTTPS) | Optional | Opt-in (`APEXLOAD_INTEGRATION_PROXY=env`) | Direct SSRF-guarded clients by default; opt in to proxy env for explicit-proxy networks. |
| Controller & generator pods | OTLP collector | `4317`, `4318` (or custom) | TCP (gRPC / HTTP(S)) | Optional | Optional (Go exporters honor env proxies; add internal collector to `NO_PROXY`) | Only when `APEXLOAD_OTEL_ENABLED=true` (`OTEL_EXPORTER_OTLP_ENDPOINT`). |
| Controller & generator pods | DNS (`kube-dns` / CoreDNS -> `168.63.129.16` / forwarder) | `53` | UDP / TCP | Yes | **No** | Required for service discovery, headless generator DNS, and Private Link resolution. |

---

## Private endpoints and Private DNS zones

| Azure Service | Subresource / Group ID | Private DNS Zone | Port | Used By |
| --- | --- | --- | --- | --- |
| PostgreSQL Flexible Server | `postgresqlServer` | `privatelink.postgres.database.azure.com` | TCP `5432` | Controller |
| Azure Managed Redis (recommended) | `redisEnterprise` | `privatelink.redis.azure.net` | TCP `10000` | Controller |
| Azure Cache for Redis (legacy) | `redisCache` | `privatelink.redis.cache.windows.net` | TCP `6380` | Controller |
| Storage Account (Blob archives) | `blob` | `privatelink.blob.core.windows.net` | TCP `443` | Controller (generators only for Event Hubs processor checkpoints) |
| Storage Account (Azure Files, `aks-ha`) | `file` | `privatelink.file.core.windows.net` | TCP `445` | Controller (`aks-ha`) |
| Key Vault | `vault` | `privatelink.vaultcore.azure.net` | TCP `443` | Controller (R/W), Generator (R) |
| Azure Container Registry (Premium) | `registry` | `privatelink.azurecr.io` | TCP `443` | AKS nodes (kubelet); also allocates regional data-endpoint records (`<registry>.<region>.data.azurecr.io`) requiring an extra private IP per region in the PE subnet |
| Azure Event Hubs (opt-in) | `namespace` | `privatelink.servicebus.windows.net` | TCP `443`, `5671`, `9093` | Controller, Generator (requires `Standard` or `Premium` SKU; `Basic` does not support Private Endpoints) |
| Private AKS API Server (optional) | `management` | `privatelink.<region>.azmk8s.io` | TCP `443` | AKS nodes, operators, CI |

> **Terraform defaults note:** In `network_mode=private`,
> `deployments/azure/terraform/networking.tf` provisions Private Endpoints and
> Private DNS zones for `postgres`, `redis`, `blob`, `file`
> (`azure_files_private_endpoint_enabled`, default `true`), and `keyvault`, plus
> opt-in `acr` (`acr_private_endpoint_enabled`, default `false`, promotes
> `acr_sku` to `Premium` when enabled) and `eventhubs` (when
> `eventhubs_enabled=true`). Private AKS API server DNS zones (`management`) are
> created by AKS (`"System"`), omitted (`"None"`, which also needs
> `aks_private_cluster_public_fqdn_enabled = true`), or your own zone via
> `aks_private_dns_zone_id` or `existing_private_dns_zone_ids["aks"]`; for
> your own zone the module creates the `UserAssigned` identity and grants
> `Private DNS Zone Contributor`.

### DNS forwarding for centrally owned zones

If the Private DNS zones live in a central hub/landing-zone subscription
rather than the AKS VNet, use one of these:

1. **Link each zone to the AKS VNet.** If the VNet uses Azure-provided DNS,
   nothing else is needed; Azure DNS (`168.63.129.16`) in that VNet answers
   with the private address.
2. **Custom DNS servers on the AKS VNet.** Clients ask for the **public**
   name (for example `<server>.postgres.database.azure.com`), so the
   conditional forwarder must be for the **public zone**, not the
   `privatelink.*` name. A `privatelink`-only forwarder leaves the public name
   resolving to the public address. Forward these zones:

   | Service | Zone to forward |
   | --- | --- |
   | PostgreSQL Flexible Server | `postgres.database.azure.com` |
   | Azure Managed Redis | `redis.azure.net` |
   | Azure Cache for Redis (legacy) | `redis.cache.windows.net` |
   | Blob Storage | `blob.core.windows.net` |
   | Azure Files | `file.core.windows.net` |
   | Key Vault | `vault.azure.net` (and `vaultcore.azure.net`) |
   | Container Registry | `azurecr.io` |
   | Event Hubs | `servicebus.windows.net` |

   The forwarding **target** must be a DNS forwarder or an Azure DNS Private
   Resolver inbound endpoint that sits in a VNet **linked to the private
   zones**. That forwarder in turn asks `168.63.129.16`. On-premises DNS
   servers cannot query `168.63.129.16` themselves; it answers only from
   inside an Azure VNet.

Sovereign clouds use different zone names; see Microsoft's private endpoint
DNS zone list for the Government and China values.

---

## NSG rule table

Azure CNI Overlay rewrites pod source IPs to the **node IP** when packets leave
the **cluster** (outside the overlay Pod CIDR, e.g. to Private Endpoints, VNet
services, or the internet). Use **node subnet CIDRs** (`aks-system` and
`aks-generators`) as NSG source/destination prefixes for cluster-egress rules
(never the overlay pod CIDR). By contrast, **pod-to-pod** traffic inside the
cluster is unencapsulated and **not** SNATed — on a deny-default subnet NSG,
allow all three Azure CNI Overlay flows on all ports/protocols:
`Node CIDR ↔ Node CIDR` (for example `hostNetwork` Cilium health checks),
`Node CIDR → Pod CIDR` (for example `externalTrafficPolicy: Cluster` forwarding
to pod IPs on `8080`), and `Pod CIDR ↔ Pod CIDR` (for example controller
→ generator gRPC `9090` and scale-out peer `8080`/`8090`), because
`VirtualNetwork` does not cover a non-VNet overlay Pod CIDR.

> **What NSGs can and cannot do for AKS (Microsoft's limits):** use the
> **firewall**, not NSGs, to restrict AKS **outbound** traffic. Microsoft does
> not support locking down AKS egress with NSGs alone, advises against an
> all-deny outbound NSG on the node subnets, and does not support blocking
> traffic between nodes inside the cluster subnets. The outbound rows below
> are the flows the firewall and any outbound NSG must leave open; they are
> not a recommendation to add an outbound deny.

> **Restricting inbound sources needs an explicit deny.** Azure's default rule
> `AllowVnetInBound` (priority `65000`) admits everything the `VirtualNetwork`
> service tag covers: the VNet, every peered VNet, on-premises ranges, and
> prefixes carried by user-defined routes. With a `0.0.0.0/0` UDR on the
> subnet that tag can match **any** address. Allow rows alone therefore do
> not restrict who reaches the nodes. To make row `100` a real restriction,
> keep the allow rows `100`–`125` and add the deny row `4000` shown below.
> On the node NSGs it manages, the repository Terraform creates these rows
> when `inbound_source_cidrs` is set: clients (`100`), `AzureLoadBalancer`
> (`110`), AKS nodes (`120`), Pod CIDR (`125`, from `aks_pod_cidr`, default
> `10.244.0.0/16`) and the deny (`4000`), all with destination Any. On
> `aks-generators` the numbers differ from the table below. `aks-system` also
> gets `130` for Container Apps/Instances generators in the VNet.
> `inbound_deny_unlisted_vnet_sources` overrides the deny. Nothing is created
> on a bring-your-own VNet or on a default `loadBalancer` cluster without
> `manage_nsgs = true`; there `inbound_source_cidrs` has no effect and
> Terraform warns. On your own NSG, add the probe and Pod CIDR rows to both
> node subnets before the deny: `4000` is evaluated before Azure's default
> probe rule (`65001`), and the `VirtualNetwork` tag includes the probe
> address `168.63.129.16` and can include the Pod CIDR.

> **NSG evaluation order under UDR vs. explicit HTTP proxy:** In Azure,
> outbound NSG rules are evaluated *before* UDR routing against the packet's
> **original destination IP**.
> - **Transparent UDR (`0.0.0.0/0` -> NVA):** set outbound `Destination` to the
>   original target (`Internet`, `AzureCloud`, specific public/SUT CIDRs, or
>   `*`), **never** the firewall NVA's private IP — otherwise traffic is dropped
>   before the UDR runs.
> - **Explicit HTTP(S) proxy:** allow outbound TCP from both node subnets to
>   the **proxy's IP/CIDR on its listener port** (for example TCP `3128`,
>   `8080`, or `8443`). When `application_proxy_cidrs` sits on-premises or
>   behind an explicit hub-prefix UDR pointing to the Bastion NVA (ordinary
>   VNet-peered hubs already have a more-specific system route bypassing
>   `0.0.0.0/0`), the Bastion NVA firewall must **also** permit `aks-system` /
>   `aks-generators` to `application_proxy_cidrs` on `application_proxy_ports`.

> **PE subnet NSG prerequisite:** NSG support for Private Endpoints is not
> available in every region (Microsoft lists it as unavailable in the
> Government and China clouds); check your region before relying on the
> `private-endpoints` rows. Azure ignores NSG rules on Private Endpoint
> subnets unless `privateEndpointNetworkPolicies` is set to
> `NetworkSecurityGroupEnabled` or `Enabled` on `private-endpoints`. Because
> `NetworkSecurityGroupEnabled` and `RouteTableEnabled` are **mutually
> exclusive** enum values, use **`Enabled`** whenever you need both NSG rules
> 100–4096 and PE UDR overrides active at the same time (and if steering PE
> traffic through a Bastion NVA that performs SNAT, add the NVA's SNAT
> IP/subnet to PE Inbound rows `100`–`140`). Whenever `local.manage_nsgs` is
> `true` (the default on Terraform-managed subnets in `network_mode="private"`
> when `aks_outbound_type` is `"userDefinedRouting"` or `"none"`),
> `deployments/azure/terraform/networking.tf` automatically sets
> `private_endpoint_network_policies = "NetworkSecurityGroupEnabled"` and
> `nsgs.tf` attaches the managed PE NSG (including `deny-vnet-to-pe` at
> priority `4096`). On Terraform-managed PE subnets it remains `"Disabled"`
> when `local.manage_nsgs` is `false` (default `loadBalancer` or explicit
> `manage_nsgs = false`); in `public` mode no PE subnet is created, and BYO
> VNet PE subnets retain their pre-existing setting. Operators who also add
> PE UDR overrides must switch from `"NetworkSecurityGroupEnabled"` to
> `"Enabled"`.
>
| Subnet NSG | Direction | Priority | Source | Destination | Port / Proto | Action | Purpose |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `aks-system` | Inbound | 100 | Client / upstream reverse-proxy CIDRs (`Internet` service tag for public LB; note Terraform's `inbound_source_cidrs` accepts CIDRs only, not service tags) | Any (with Floating IP, the default, the packet's destination is the load balancer **frontend IP**, not a node address) | TCP `80`, `443` (or `NodePort`s / `8080` behind LB) | Allow | Client and reverse-proxy traffic to ingress (`inbound_destination_ports`, e.g. `80`/`443` for Case A with Floating IP enabled, `30080`/`30443` for Case B `NodePort`s or Case A with Floating IP disabled) or internal LB Service (`8080`). **Azure Standard LB preserves the original client source IP**, so allowing only the LB VIP/subnet drops all traffic (probes use `AzureLoadBalancer` in row `110`). |
| `aks-system` | Inbound | 110 | `AzureLoadBalancer` | `aks-system` | Any | Allow | Mandatory Azure LB health probes (do not block). |
| `aks-system` | Inbound | 120 | `aks-system` and `aks-generators` node subnet CIDRs (not the `VirtualNetwork` tag, which also covers peered and on-premises ranges) | `aks-system` | Any | Allow | Intra-cluster node-to-node, control-plane, peer, and monitoring traffic (with the deny row `4000`, also add row 125 below). |
| `aks-system` | Inbound | 125 | Overlay Pod CIDR, Node CIDRs | Overlay Pod CIDR | Any | Allow | Conditional (deny-default NSGs under Azure CNI Overlay): unencapsulated `Pod CIDR ↔ Pod CIDR` (e.g. CoreDNS, Prometheus/KEDA `9090`/`9091`, peer `8080`/`8090`) and `Node CIDR → Pod CIDR` (e.g. `externalTrafficPolicy: Cluster` forwarding on `8080`). |
| `aks-system` | Inbound | 4000 | `VirtualNetwork` | Any | Any | Deny | Makes row `100` effective by overriding the default `AllowVnetInBound`. Add only after rows `100`–`125` are in place; row `110` (`AzureLoadBalancer`) must stay above it. With API Server VNet Integration, first add an allow for the API server subnet. On a private cluster whose node subnet has private-endpoint network policies enabled, also allow operator and CI sources to TCP `443` (the API server private endpoint sits in the node subnet). Created by the repository Terraform on managed node NSGs when `inbound_source_cidrs` is set. |
| `aks-system` | Outbound | 100 | `aks-system` | `private-endpoints` | TCP `5432`, `6380`, `10000`, `443`, `445`, `5671`, `9093` | Allow | Private Endpoints for PostgreSQL, Redis, Blob, Files, Key Vault, ACR, and Event Hubs (HTTPS/AMQP/Kafka). |
| `aks-system` | Outbound | 105 | `aks-system` (and Pod CIDR) | `aks-generators` (and Pod CIDR) | TCP `9090` | Allow | Controller-to-generator gRPC control plane (pod-to-pod traffic originates from and targets the overlay Pod CIDR under Azure CNI Overlay). |
| `aks-system` | Outbound | 106 | `aks-system` (and Pod CIDR) | `aks-system` (and Pod CIDR) | TCP `8080`, `8090` | Allow | Scale-out controller-to-controller peer traffic (optional; originates from and targets the overlay Pod CIDR under Azure CNI Overlay). |
| `aks-system` | Outbound | 108 | Overlay Pod CIDR, Node CIDRs | Overlay Pod CIDR, Node CIDRs | Any | Allow | Conditional (deny-default NSGs under Azure CNI Overlay): `Node CIDR ↔ Node CIDR` (e.g. Cilium health probes), `Node CIDR → Pod CIDR`, and `Pod CIDR ↔ Pod CIDR` (incl. pod-to-CoreDNS `UDP/TCP 53`, Prometheus/KEDA `9091`/`9090`). |
| `aks-system` | Outbound | 110 | `aks-system` | `VirtualNetwork` / `Internet` (UDR) / `AzurePlatformDNS` (`168.63.129.16`) | TCP `443`, `80`, UDP/TCP `53`, UDP `123` (optional UDP `443` for HTTP/3) | Allow | Entra ID, AKS platform, optional integrations, node/SNATed DNS (`AzurePlatformDNS` / `168.63.129.16`; pod-to-CoreDNS uses row `108`), and NTP (add UDP `443` when controller script debug / local runs / HTTP/3 preflight are enabled, custom ports for non-443/80 integrations, and OTLP collector port, e.g. `4317`/`4318`, if tracing is enabled). |
| `aks-system` | Outbound | 115 | `aks-system` | Explicit proxy CIDR (`application_proxy_cidrs`) | Proxy port (`application_proxy_ports`, e.g. TCP `3128` / `8080`) | Allow | Active **together with** row `110` in the hybrid Bastion UDR + application HTTP proxy model (and whenever using an explicit HTTP(S) proxy). |
| `aks-generators` | Inbound | 100 | `aks-system` (and Pod CIDR) | `aks-generators` (and Pod CIDR) | TCP `9090` | Allow | Controller gRPC control plane (port `9092` is node-local kubelet probing inside `aks-generators`; pod-to-pod uses overlay Pod CIDR). |
| `aks-generators` | Inbound | 110 | `AzureLoadBalancer` | `aks-generators` | Any | Allow | Conditional (Case A `externalTrafficPolicy: Cluster` even on single-controller, plus `aks-ha` / `aks-scaleout`): required if `loadgen` is **not** excluded from external Load Balancers via node-pool label `node.kubernetes.io/exclude-from-external-load-balancers=true` (and for Case A when NGINX does not use `externalTrafficPolicy: Local`). |
| `aks-generators` | Inbound | 115 | Client / upstream reverse-proxy CIDRs (`Internet` service tag for public LB; Terraform's `inbound_source_cidrs` accepts CIDRs only — set `inbound_allow_generator_subnet = false` to omit this rule when `loadgen` is excluded or `externalTrafficPolicy: Local` is used) | Any (frontend IP with Floating IP) | TCP `80`, `443` (Case A NGINX) or `8080` (`aks-ha` / `aks-scaleout`), or `NodePort` `30000–32767` if Floating IP disabled | Allow | Conditional (Case A `externalTrafficPolicy: Cluster` even on single-controller, plus `aks-ha` / `aks-scaleout`): required if `loadgen` is **not** excluded from external Load Balancers via node-pool label `node.kubernetes.io/exclude-from-external-load-balancers=true` (use the allocated `NodePort` if `azure-disable-load-balancer-floating-ip: "true"` is set). |
| `aks-generators` | Inbound | 125 | Overlay Pod CIDR, Node CIDRs | Overlay Pod CIDR, Node CIDRs | Any | Allow | Conditional (deny-default NSGs under Azure CNI Overlay): `Node CIDR ↔ Node CIDR` (e.g. Cilium health probes, node-level metrics scrapes), `Node CIDR → Pod CIDR`, and `Pod CIDR ↔ Pod CIDR` (e.g. controller gRPC `9090` or cluster system DaemonSet/agent traffic). |
| `aks-generators` | Inbound | 4000 | `VirtualNetwork` | Any | Any | Deny | Same purpose as `aks-system` row `4000`. Requires rows `100` and `125` (and `110`/`115` when they apply) above it. Created by the repository Terraform on managed node NSGs when `inbound_source_cidrs` is set. |
| `aks-generators` | Outbound | 100 | `aks-generators` | `private-endpoints` | TCP `443`, `5671`, `9093` | Allow | Key Vault secrets, ACR image pulls, optional Event Hubs (plus the Blob checkpoint account for Event Hubs processor-mode scripts). |
| `aks-generators` | Outbound | 102 | `aks-generators` | `aks-system` (and Pod CIDR) | TCP `8080` (or Case A NGINX pod ports) | Allow | Conditional (Case A `externalTrafficPolicy: Cluster` even on single-controller, plus `aks-ha` / `aks-scaleout`): cross-node forwarding when `loadgen` is not excluded from external Load Balancers (forwarded destination is the controller or NGINX pod's overlay Pod CIDR IP). |
| `aks-generators` | Outbound | 104 | Overlay Pod CIDR, Node CIDRs | Overlay Pod CIDR, Node CIDRs | Any | Allow | Conditional (deny-default NSGs under Azure CNI Overlay): `Node CIDR ↔ Node CIDR` (e.g. Cilium health probes), `Node CIDR → Pod CIDR`, and `Pod CIDR ↔ Pod CIDR` (incl. pod-to-CoreDNS `UDP/TCP 53`). |
| `aks-generators` | Outbound | 105 | `aks-generators` | `VirtualNetwork` / `Internet` (UDR) / `AzurePlatformDNS` (`168.63.129.16`) | TCP `443`, UDP/TCP `53`, UDP `123` | Allow | Node/SNATed DNS (`AzurePlatformDNS` / `168.63.129.16`; pod-to-CoreDNS uses row `104`), Entra ID workload identity, AKS platform endpoints, and NTP (add OTLP collector port, e.g. `4317`/`4318`, if tracing is enabled). |
| `aks-generators` | Outbound | 108 | `aks-generators` | Explicit proxy CIDR (`application_proxy_cidrs`) | Proxy port (`application_proxy_ports`, e.g. TCP `3128` / `8080`) | Allow | Active **together with** row `105` in the hybrid model when generators use the explicit application HTTP(S) proxy (`proxy.generatorEnabled: true`). |
| `aks-generators` | Outbound | 110 | `aks-generators` | Original SUT CIDRs / `Internet` (UDR) | Target ports (e.g. TCP/UDP `443`, TCP `80`) | Allow | Load-test traffic (prefer direct route over bastion firewall). |
| `private-endpoints` | Inbound | 100 | `aks-system` | `private-endpoints` | TCP `5432` | Allow | PostgreSQL Flexible Server (controller only). |
| `private-endpoints` | Inbound | 110 | `aks-system` | `private-endpoints` | TCP `6380`, `10000` | Allow | Legacy Azure Cache / Azure Managed Redis (controller only). |
| `private-endpoints` | Inbound | 120 | `aks-system` | `private-endpoints` | TCP `443`, `5671`, `9093` | Allow | Blob Storage, Key Vault, ACR, and optional Event Hubs (HTTPS/AMQP/Kafka). |
| `private-endpoints` | Inbound | 130 | `aks-system` | `private-endpoints` | TCP `445` | Allow | Azure Files SMB (`aks-ha` shared PVC). |
| `private-endpoints` | Inbound | 140 | `aks-generators` | `private-endpoints` | TCP `443`, `5671`, `9093` | Allow | Key Vault read-only, ACR pulls, optional Event Hubs. |
| `private-endpoints` | Inbound | 4096 | Any | `private-endpoints` | Any | Deny | Default-deny other lateral traffic into PE subnet (if PE traffic crosses a SNATing Bastion NVA, add the NVA SNAT IP/subnet to rows `100`–`140` above; if both node subnets share one SNAT IP/subnet, enforce `aks-system`-only access to `5432`, `6380`/`10000`, and `445` in the NVA firewall policy or use distinct SNAT IPs per subnet; in the repository Terraform use `private_endpoint_allowed_source_cidrs`). |

---

## Firewall FQDN allowlist

### 1. AKS-required FQDNs

Required for node provisioning, upgrades, and platform operations whenever the
outbound type is `loadBalancer` or `userDefinedRouting`, through the UDR
firewall or the explicit proxy. This is Microsoft's global-Azure list; check
Microsoft Learn "Outbound network and FQDN rules for AKS clusters" for
changes and for add-on specific entries (Azure Monitor, Defender, Azure
Policy, Key Vault CSI).

| FQDN | Port | Notes |
| --- | --- | --- |
| `*.hcp.<region>.azmk8s.io` | TCP `443` | API server. Not needed through the firewall on a private cluster. Never TLS-inspect it. |
| `mcr.microsoft.com` | TCP `443` | System images. |
| `*.data.mcr.microsoft.com` | TCP `443` | MCR image layers. |
| `mcr-0001.mcr-msedge.net` | TCP `443` | MCR content delivery. |
| `management.azure.com` | TCP `443` | Azure Resource Manager. |
| `login.microsoftonline.com` | TCP `443` | Entra ID, used by the nodes as well as by application pods. |
| `packages.microsoft.com` | TCP `443` | Microsoft package repository used by node operations. |
| `acs-mirror.azureedge.net` | TCP `443` | Node binaries (being replaced by the next entry; allow both). |
| `packages.aks.azure.com` | TCP `443` | Node binaries. |

The MCR entries can be dropped only on a **network-isolated cluster**
(outbound type `none`, or `block` in preview, with the ACR cache bootstrap
profile). With `userDefinedRouting`, keep them even when an ACR cache is
configured, because Microsoft supports egress-free bootstrap only with a
network-isolated outbound type and says other types may still generate
egress traffic.

Network rules that are not FQDN-based:

- TCP `443` to the **API server IP** for pods that call the Kubernetes API
  (the APEX Load controller does) on a non-private cluster; see the traffic
  matrix for the FQDN annotation alternative.
- TCP and UDP `53` to your custom DNS servers, if the VNet uses them.
- UDP `123` (`ntp.ubuntu.com`) is optional: Microsoft lists it as not required
  for nodes provisioned after March 2021.
- UDP `1194` / TCP `9000` are only for older clusters that do not run
  konnectivity.

Recommended, for node OS security updates: `security.ubuntu.com`,
`azure.archive.ubuntu.com`, `changelogs.ubuntu.com` (TCP `80`) and
`snapshot.ubuntu.com` (TCP `443`).

**Sovereign clouds:** the API server, Azure Resource Manager and login hosts
have different names (for example
`*.hcp.<region>.cx.aks.containerservice.azure.us` and
`management.usgovcloudapi.net` in Azure Government), and some other entries
differ by cloud. Use the per-cloud tables on the same Microsoft page.

### 2. Application-required FQDNs

- `login.microsoftonline.com` (TCP `443`) — workload-identity token exchange and Entra SSO (`login.microsoftonline.us`, or `login.partner.microsoftonline.cn` / `login.chinacloudapi.cn`, for sovereign clouds); traverses the explicit application HTTP proxy for pods with `proxy.*Enabled: true`, or the Bastion UDR when `proxy.generatorEnabled: false`
- Your JFrog Artifactory FQDN (TCP `443`) — if pulling application images from JFrog instead of ACR PE (node-level image pulls traverse the Bastion UDR when `aks_http_proxy_config` stays disabled)
- Private Endpoint FQDNs (`*.postgres.database.azure.com`, `*.redis.azure.net`, `*.redis.cache.windows.net`, `*.blob.core.windows.net`, `*.file.core.windows.net`, `*.vault.azure.net`, `*.vaultcore.azure.net`, `*.azurecr.io`, `*.servicebus.windows.net`) — should resolve via Private DNS and traverse the PE subnet directly rather than the firewall

### 3. Optional integration FQDNs

Allow only the integrations enabled by your team:

- **Entra directory lookups and SSO group resolution:** `graph.microsoft.com` (`graph.microsoft.us` / `microsoftgraph.chinacloudapi.cn` in sovereign clouds) (TCP `443`)
- **Azure Resource Manager from controller pods:** `management.azure.com` (TCP `443`), only when the controller manages Azure Container Instances / Container Apps generators or reads Azure compute and metrics
- **GitHub / GitHub Enterprise Server:** `api.github.com`, `github.com`, or your GHES FQDN (TCP `443`); CI sign-in with GitHub Actions OIDC also fetches keys from `token.actions.githubusercontent.com`
- **Monitoring providers:** Dynatrace (`*.live.dynatrace.com`, `*.apps.dynatrace.com`, `sso.dynatrace.com`), Azure Monitor / Prometheus (`*.monitor.azure.com`, `*.prometheus.monitor.azure.com`), Elasticsearch / OpenSearch endpoint, Grafana endpoint
- **Reporting & notifications:** Power BI (`api.powerbi.com`; `analysis.windows.net` appears in the app only as a token scope and is not a destination), Confluence endpoint, outbound webhook receivers
- **Optional AI agent (disabled by default):** the configured LLM provider endpoint. Defaults are `api.openai.com` (`openai_compatible`), `api.anthropic.com` (`anthropic`) and `generativelanguage.googleapis.com` (`gemini`); a custom base URL replaces them
- **Systems under test:** target hostnames/IPs for load and browser tests

> **Security note for `APEXLOAD_INTEGRATION_PROXY=env` and `env-strict`:** by
> default these integration clients connect directly and refuse targets that
> resolve to private, loopback, link-local or metadata addresses, except hosts
> or CIDRs an administrator has approved for that integration. With `env` or
> `env-strict`, requests go to the proxy unless `NO_PROXY` matches the target
> (those still connect directly with the strict check). The controller first
> applies the same address policy to IP literals, localhost names and any
> name it can resolve. The two modes differ when the lookup **fails or times
> out**, for example for a name only the proxy can resolve. `env` forwards
> the request and logs a warning with the integration and target host, at
> most once per host every 5 minutes (beyond 1,024 hosts, one shared summary
> line). If the name resolved within the last 10 minutes, its earlier
> addresses are still checked first; this memory is best effort.
> `env-strict` refuses the request. Use `env-strict` when the controller can resolve every
> integration host. In both modes the proxy resolves the name again itself,
> so configure the proxy to refuse internal ranges and the metadata address.
> The Kustomize `proxy` component turns `env` on; Helm leaves it off unless
> `proxy.integrationProxy` is set. A system administrator can read the
> validated proxy and CA configuration at
> `GET /api/v1/system/outbound-connectivity`; the anonymous readiness route
> shows only a status. Percent-encode special characters in proxy passwords,
> and make sure a proxy URL stored in a Secret has no trailing newline: Go
> ignores such a value and connects directly. The admin endpoint reports
> both cases.

For pod-level egress allow-listing inside the cluster, the Helm chart has an
opt-in `networkPolicy.egress` profile. Two examples are provided:
`deployments/helm/apexload/examples/aks-egress-locked.yaml` sends HTTP(S)
load traffic through the proxy (except targets that match `noProxy`), and
`aks-egress-locked-direct-targets.yaml` (applied after it) lets generators
reach listed internal target CIDRs directly.

---

## TLS-inspection exclusions

1. **Must NOT be TLS-inspected or have ALPN rewritten:**
   - `*.hcp.<region>.azmk8s.io` — AKS API server connections break under TLS
     inspection or ALPN rewriting (konnectivity/HTTP2 client certificates).
2. **Exclude unless the firewall root CA is trusted inside AKS nodes and pods:**
   - `login.microsoftonline.com` (and sovereign equivalents)
   - `mcr.microsoft.com`, `*.data.mcr.microsoft.com`, `management.azure.com`
   - `*.blob.core.windows.net`, `*.vault.azure.net`, `*.vaultcore.azure.net`, `*.azurecr.io` (plus sovereign equivalents such as `*.vault.usgovcloudapi.net` / `*.vault.azure.cn`)
   - External integration APIs (GitHub, Dynatrace, Elastic, Prometheus, etc.)
3. **If TLS inspection is mandatory for HTTPS egress:**
   - Provide the firewall root CA to **AKS nodes**:
     - **Hybrid model (recommended — Bastion UDR + pod-level proxy, `aks_http_proxy_config = null`):**
       Keep `aks_http_proxy_config = null` and install the **Bastion NVA** root
       CA on nodes via AKS Custom CA Trust (`--custom-ca-trust-certificates` /
       `custom_ca_trust_certificates_base64`) if the Bastion inspects node/image
       egress.
     - **Cluster-wide explicit HTTP(S) proxy (`aks_http_proxy_config` enabled):**
       Pass the proxy root CA via `aks_http_proxy_config.trusted_ca` (accepts
       raw PEM — auto-base64 encoded — or pre-encoded base64 on the AKS cluster
       `http_proxy_config` block). Note that AKS and Terraform reject
       `http_proxy_config` if `trusted_ca` is set without `http_proxy` or
       `https_proxy`.
     - **Transparent-UDR-only (no explicit proxy):** Use AKS Custom CA Trust
       (`--custom-ca-trust-certificates` / `custom_ca_trust_certificates_base64`).
   - Provide the **application proxy's** root CA (plus the Bastion NVA's root CA
     if any pod traffic bypasses the proxy directly, for example when
     `proxy.generatorEnabled: false`) to **APEX Load pods** via a ConfigMap
     mounted at `/etc/apexload/extra-ca` with
     `SSL_CERT_DIR=/etc/ssl/certs:/etc/apexload/extra-ca` and
     `NODE_EXTRA_CA_CERTS=/etc/apexload/extra-ca/ca.crt` (for Go and the
     Playwright Node driver). **Concatenate both PEM root CAs into the single
     `ca.crt` file** when both layers inspect TLS, because
     `NODE_EXTRA_CA_CERTS` reads only one file path.
   - **Rotation:** the controller and generators read the CA bundle once at
     startup. After replacing the ConfigMap, restart them: with Helm change
     `trustedCA.revision` (a quoted string, for example `"2026-12-22"`); with
     Kustomize run `kubectl rollout restart` on the controller Deployment and
     the generator StatefulSets.
   - **Java VUser limitation:** the JVM in the Java VUser runner uses its own
     truststore (`cacerts`), not `SSL_CERT_DIR`. Java scripts that call
     TLS-inspected targets need the CA imported into the runner image's JDK
     truststore (`keytool -importcert`), or
     `-Djavax.net.ssl.trustStore=<path in the runner container>` in the
     script's Java VM parameters. `JAVA_TOOL_OPTIONS` and similar variables
     have no effect: the runner removes them before it starts the JVM.
     Otherwise exclude those targets from inspection.
   - **Browser VUser limitation:** Chromium uses its own NSS certificate database
     rather than `SSL_CERT_DIR`. Stock images set `ENV HOME=/tmp` (`runAsUser:
     65532`, `readOnlyRootFilesystem: true`) and stock controller/generator
     manifests mount an `emptyDir` over `/tmp`, so anything baked into
     `/tmp/.pki/nssdb` at build time is shadowed at runtime (and redirecting
     `HOME` to a read-only image path breaks Chromium cache/config writes unless
     `XDG_CACHE_HOME`/`XDG_CONFIG_HOME` stay on `/tmp`). Stock Alpine images
     also ship `nss` runtime libraries without `certutil` (install `nss-tools`
     on Alpine or `libnss3-tools` on Debian). Either exclude browser test
     targets from TLS inspection, run an `initContainer` (as UID `65532`, using
     an image with `nss-tools`/`libnss3-tools` and sharing the pod's `tmp`
     `emptyDir` at `/tmp` plus `extra-ca`) to run `rm -rf /tmp/.pki/nssdb &&
     mkdir -p /tmp/.pki/nssdb && certutil -N -d sql:/tmp/.pki/nssdb
     --empty-password` (clearing first keeps retries idempotent) and import each
     CA individually with `-t "C,,"` — **`certutil -A` silently ignores all but
     the first certificate in a concatenated multi-PEM file**, so split a
     multi-CA `ca.crt` into separate files and invoke `certutil -A -d
     sql:/tmp/.pki/nssdb -n <unique-name> -t "C,," -i <cert-file>` once per
     certificate — or bake a pre-initialized NSS DB at a non-mounted image path
     (for example `/opt/apexload/nssdb`, made readable by UID `65532` at build
     time with `chown -R 65532:65532 /opt/apexload/nssdb` or `chmod 0755
     /opt/apexload/nssdb && chmod 0644 /opt/apexload/nssdb/*` because
     `certutil -N` creates mode `0600` files) and run `rm -rf /tmp/.pki/nssdb
     && mkdir -p /tmp/.pki/nssdb && cp /opt/apexload/nssdb/* /tmp/.pki/nssdb/ &&
     chmod u+w /tmp/.pki/nssdb /tmp/.pki/nssdb/*` via
     `command: ["/bin/sh", "-c", ...]` in an `initContainer` using the
     **derived app image** (sharing `/tmp`), or a main-container wrapper
     `command` that appends `&& exec /usr/local/bin/app` (stock images invoke
     `ENTRYPOINT ["/usr/local/bin/app"]` directly with no shell wrapper; omitting
     `&& exec /usr/local/bin/app` exits immediately into `CrashLoopBackOff`, and
     omitting `exec` alone leaves `/bin/sh` as PID 1 and breaks `SIGTERM`
     forwarding).

---

## `NO_PROXY` template

When configuring an explicit HTTP(S) proxy via AKS `http_proxy_config` or pod
environment variables (`HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY`), include all
internal cluster ranges, Azure platform endpoints, and private-endpoint
suffixes (adjust CIDRs to match your VNet):

```text
localhost,127.0.0.1,::1,10.244.0.0/16,10.0.0.0/16,10.42.0.0/16,.svc,.svc.cluster.local,.cluster.local,168.63.129.16,169.254.169.254,.postgres.database.azure.com,.redis.azure.net,.redis.cache.windows.net,.blob.core.windows.net,.file.core.windows.net,.vault.azure.net,.vaultcore.azure.net,.azurecr.io,.servicebus.windows.net,.azmk8s.io
```

Replace `10.244.0.0/16` (pod CIDR), `10.0.0.0/16` (service CIDR), and
`10.42.0.0/16` (VNet CIDR) with your actual allocations. The suffixes are the
global-Azure names; in a sovereign cloud replace them with that cloud's
suffixes (for example `.usgovcloudapi.net` storage and vault names). Some
clients (older curl, some Python libraries) ignore CIDR entries in
`NO_PROXY`; the Go runtime in the controller and generators honors them. Add only the specific
RFC 1918 subnets that must bypass the proxy (avoid broad `10.0.0.0/8`,
`172.16.0.0/12`, or `192.168.0.0/16` entries if any internal corporate targets
or SUTs must traverse the explicit proxy). Note that Go's control-plane gRPC
channel and controller-to-controller peer transport do not use HTTP proxies,
and the HTTP load-test engine defaults to `none` unless
`APEXLOAD_HTTP_PROXY_MODE_DEFAULT=system` or a script's `proxy_mode` requests the
environment proxy.

---

## Registry options

| Image Category | Option A: ACR / MCR | Option B: JFrog Artifactory |
| --- | --- | --- |
| **AKS system & bootstrap images** | Pull directly from `mcr.microsoft.com` (required with `userDefinedRouting`, the confirmed topology), or run a **network-isolated cluster** (outbound type `none`, or `block` in preview) with an **ACR Artifact Cache** (`bootstrap_profile.artifact_source=Cache`, with `container_registry_id` pointing to the private ACR). Microsoft does not list JFrog as a supported upstream for ACR cache rules. | **Not available.** Microsoft documents only MCR and a private ACR as sources for node bootstrap and system images. |
| **APEX Load app images** (`controller`, `generator`, `browser-generator`, `java-vuser-runner`) | Push/import into private ACR (Premium + PE). Kubelet uses managed identity (`AcrPull`) with no pull secrets. | Mirror published digest-pinned images to JFrog (or build in-house from source) and configure `imagePullSecrets` on ServiceAccounts and pod specs. |

For in-house builds behind Artifactory, set the `APEXLOAD_BUILD_*` make
variables described in `deployments/ARTIFACTORY_BUILDS.md`. They cover the
base-image registry, the Go, npm, apk, apt and Playwright mirrors, the token
(BuildKit secret `jfrog_token`), the hosts that may receive it
(`JFROG_LOGIN_HOSTS`), and a private CA for the mirror (BuildKit secret
`artifactory_ca`). Keep the immutable base-image `@sha256:...` digests
intact. Playwright's Node installer ignores
`--secret id=jfrog_token`, `.netrc`, and `auth.conf.d`, so
`PLAYWRIGHT_DOWNLOAD_HOST` must allow unauthenticated access or sit behind an
auth-injecting proxy. Only the controller and browser-generator images use
it. Set `APEXLOAD_BUILD_JFROG_LOGIN_HOSTS` whenever you pass a token, so that
only the hosts you name can receive it.

---

## Ingress options

| Topology | How it works | When to use |
| --- | --- | --- |
| **External customer NGINX -> Internal Azure LB** | Expose only HTTP port `8080` via an internal Azure LB Service (`type: LoadBalancer` with `service.beta.kubernetes.io/azure-load-balancer-internal: "true"`, `service.beta.kubernetes.io/azure-load-balancer-internal-subnet`, and optional `service.beta.kubernetes.io/azure-load-balancer-ipv4`). Manually, create a **separate** LB Service rather than patching `Service/apexload-controller`, because `Service/apexload-controller` also carries cluster-internal metrics port `9091`; using the Helm/Kustomize options (`controller.service.*` / `components/ingress-external-nginx`), `metrics` `9091` is split onto `Service/apexload-controller-metrics` so `Service/apexload-controller` itself exposes only `8080`. On the selector-based controller LB Service (single-controller non-HA and `aks-ha` `Service/apexload-controller`), set `externalTrafficPolicy: Local` (**required** when locking `NetworkPolicy/apexload-controller-ingress` via `ipBlock` CIDRs in `networkPolicy.ingressFrom`, so cross-node SNAT does not break source-IP matching) and disable the Kubernetes `Ingress`. **For `aks-ha` / `controller.ha.enabled=true`**, also expose `Service/apexload-controller-active` via its own internal LB Service and mirror the leader-only path split from `deployments/k8s/aks/controller-ingress.yaml`. **Important:** `apexload-controller-active` and `apexload-controller-slot-<n>` are selectorless Services populated by `kubeops.ActiveEndpointPublisher`, whose `EndpointSlice` entries currently omit `nodeName`; setting `externalTrafficPolicy: Local` on those selectorless Services causes LB health checks to fail on every node and drops all traffic. Use `externalTrafficPolicy: Cluster` (enforcing source CIDR restrictions at the Azure NSG) on those selectorless LB Services until `ActiveEndpointPublisher` publishes `nodeName`. Note the NetworkPolicy interaction by mode and dataplane (keeping in mind that `NetworkPolicy/apexload-controller-ingress` selects all `app.kubernetes.io/name: apexload-controller` pods): **(a) Single-controller non-HA (`externalTrafficPolicy: Local`):** allow only the customer NGINX CIDRs (`networkPolicy.ingressFrom`). **(b) `aks-ha` / `aks-scaleout` (mixed `Local` on `apexload-controller` + `Cluster` on selectorless Services):** on **Azure CNI Powered by Cilium** (this repo's Terraform default), standard Kubernetes `NetworkPolicy` `ipBlock` rules do not match node IPs — either keep an explicit allow rule for TCP `8080` with `from` omitted (do **not** omit the rule, because `apexload-default-deny-ingress` blocks port `8080`) and enforce source CIDRs at the Azure NSG, or use a `CiliumNetworkPolicy` with **two separate `ingress:` rule items** (Cilium rejects combining `fromEntities` and `fromCIDR` in the same item) — one with `fromEntities: [remote-node, host]` (for `Cluster`-SNATed traffic) and one with `fromCIDR` for the customer NGINX CIDRs (for `Local` traffic) — **each** scoped with `toPorts: [{ports: [{port: "8080", protocol: TCP}]}]` (otherwise an unscoped L3 item exposes peer port `8090` and metrics port `9091`; also remove/replace the default `app-routing-system` allow in `NetworkPolicy/apexload-controller-ingress`, because standard `NetworkPolicy` and `CiliumNetworkPolicy` are additive). On **Calico / Azure NPM**, include **both** the customer NGINX CIDRs (for `Local` traffic to `apexload-controller`) **and** the node-subnet CIDRs (for `Cluster`-SNATed traffic): either apply node-pool label `node.kubernetes.io/exclude-from-external-load-balancers=true` at the AKS node-pool level (`az aks nodepool add --labels` or `az aks nodepool update --labels`, or Terraform `node_labels` — not `kubectl label node`, which is wiped on reimage/upgrade/scale-out; **warning:** `update --labels` and Terraform `node_labels` replace the entire label map, so always include existing labels such as `apexload.io/node-pool=generators` or generator pods remain `Pending`) on `loadgen` and add `aks-system`, or include both `aks-system` and `aks-generators` node subnet CIDRs (and add the conditional `aks-generators` NSG rows `110`, `115`, and `102` above). In all mixed `Local`+`Cluster` options, widening ingress on `app.kubernetes.io/name: apexload-controller` also widens `Service/apexload-controller`. **For `aks-scaleout` / `controller.scaleOut.enabled=true`**, block `/internal`, keep `apexload-controller-active` for `/api/v1/generator-gateway`, expose each active `Service/apexload-controller-slot-<n>` (`1..maxSlots-1`, none when `maxSlots = 1`, which ship as selectorless `ClusterIP` Services) via its own internal Azure LB Service, match `/api/v1/generator-gateway/slots/<n>` with a segment-bounded NGINX regex location (e.g. `location ~ ^/api/v1/generator-gateway/slots/<n>(?:/\|$)`, so `slots/1` cannot shadow `slots/10` when `maxSlots > 10`) **before** `/api/v1/generator-gateway`, and send other leader-only routes to `apexload-controller`. When Helm's controller-wide TLS (`controller.scaleOut.peerTLSSecretName`) is enabled (unlike Kustomize `aks-scaleout`, which uses peer-port-only TLS on `8090`), configure HTTPS upstreams from NGINX for **all** controller port-`8080` Services (`apexload-controller`, `apexload-controller-active`, and every `apexload-controller-slot-<n>`) with `proxy_ssl_verify on;`, `proxy_ssl_trusted_certificate` pointing to the CA from `peerCASecretName` (key `peerCASecretKey`, default `ca.crt`), `proxy_ssl_server_name on;`, and `proxy_ssl_name` set to `controller.scaleOut.peerTLSServerName` (default `apexload-controller.<namespace>.svc.cluster.local`) unless the LB hostname is in the certificate SAN (raise `proxy_ssl_verify_depth` above default `1` to match the number of intermediate CAs if there are two or more intermediates). | Recommended when the customer runs an external NGINX appliance outside AKS and wants to avoid the retired managed NGINX add-on. |
| **In-cluster customer NGINX in `kube-system` + Azure LB (primary customer pattern)** | Disable AKS Web App Routing (`aks_web_app_routing_enabled = false` in Terraform). Front the NGINX pods in `kube-system` with either a Kubernetes-managed Azure Standard LB in `MC_*` (Case A: `80`/`443` with Floating IP enabled, or `NodePort`s if Floating IP is disabled) or an IaC-managed Azure LB in the main cluster RG targeting the VMSS backend pool hosting NGINX on `NodePort`s/`hostPort`s (Case B: set `inbound_destination_ports`). With `0.0.0.0/0 -> Bastion NVA`, a public/external LB requires inbound DNAT through the Bastion NVA (or an internal LB) to avoid asymmetric return routing. Set `ingress.className` to the customer NGINX `IngressClass`, and restrict `NetworkPolicy/apexload-controller-ingress` with **both** `networkPolicy.ingressNamespace: kube-system` **and** `networkPolicy.ingressPodLabels` on the **same** `from` peer entry (Helm, or Kustomize `deployments/k8s/components/ingress-class`) so CoreDNS and AKS system pods in `kube-system` cannot reach controller port `8080`. Preserve WebSocket timeouts and body size: OSS `ingress-nginx` uses `nginx.ingress.kubernetes.io/proxy-read-timeout: "3600"`, `nginx.ingress.kubernetes.io/proxy-send-timeout: "3600"`, and `nginx.ingress.kubernetes.io/proxy-body-size: "64m"`; for F5 NGINX Ingress Controller, **remove/replace** the default OSS `nginx.ingress.kubernetes.io/*` entries in Helm `ingress.annotations` and set `nginx.org/proxy-read-timeout: "3600s"`, `nginx.org/proxy-send-timeout: "3600s"`, `nginx.org/client-max-body-size: "64m"`, and `nginx.org/websocket-services: "apexload-controller,apexload-controller-active"` (when scale-out is enabled, include the **exact** slot Services declared in the `Ingress` rules — `apexload-controller-slot-1..maxSlots-1` in Helm (none when `maxSlots = 1`) or `apexload-controller-slot-1..7` in Kustomize — not only currently leased slots). Whenever `controller.scaleOut.enabled=true` and `controller.scaleOut.peerTLSSecretName` is set on F5 (regardless of `ingress.className`; Helm additionally auto-injects the ignored OSS annotation `nginx.ingress.kubernetes.io/backend-protocol: HTTPS` when lowercased/trimmed `ingress.className` contains `"nginx"` or equals `"webapprouting.kubernetes.azure.com"`), add `nginx.org/ssl-services` with that same exact Service list for F5 **and** enable backend verification (F5 defaults to `proxy_ssl_verify off;`) via either: (a) an F5 `Policy` (requires F5 NGINX Ingress Controller **`>= v5.5.0`** for `egressMTLS` on `kind: Ingress`; `v5.5.x–v5.6.x` require Secret type `nginx.org/ca`, while `v5.7.0+` also accepts `Opaque` — older `< v5.5.0` releases must upgrade, switch to a `VirtualServer`, or use option (b)) configuring `egressMTLS` with `verifyServer: true`, `serverName: true`, `sslName` set to `controller.scaleOut.peerTLSServerName` (default `apexload-controller.<namespace>.svc.cluster.local`), `verifyDepth` raised above default `1` to match the number of intermediate CAs if there are two or more intermediates, and `trustedCertSecret` holding key `ca.crt` (ignoring custom `peerCASecretKey`), with both the `Policy` and `trustedCertSecret` created in the **same namespace as the `Ingress`** (not `kube-system`) and attached with `nginx.org/policies: "<policy-name>"`; or (b) `nginx.org/location-snippets` (requires controller flag `--enable-snippets` and mounting the `peerCASecretName` CA PEM file into the F5 controller pod) setting `proxy_ssl_verify on;`, `proxy_ssl_server_name on;`, `proxy_ssl_name`, `proxy_ssl_trusted_certificate` pointing to that mounted path, and `proxy_ssl_verify_depth` if there are two or more intermediate CAs (option (a) avoids both `--enable-snippets` and controller pod mounts). | Primary customer topology. Note the lifecycle distinction: upstream `kubernetes/ingress-nginx` retired in March 2026 and AKS managed Web App Routing security patches ended in November 2026, whereas F5's separate `nginxinc/kubernetes-ingress` controller remains maintained. |
| **In-cluster customer NGINX (dedicated namespace)** | Deploy your own NGINX ingress controller into a dedicated namespace (e.g. `ingress-nginx`), disable Web App Routing, set `ingress.className`, `networkPolicy.ingressNamespace`, and optionally `networkPolicy.ingressPodLabels` to match, and preserve the WebSocket timeout annotations above. | Use when platform teams isolate ingress controllers outside `kube-system`. |

### Settings an external NGINX must carry

The in-cluster rows above set these through Ingress annotations. An external
NGINX appliance in front of an internal load balancer has to set them itself:

- **WebSocket upgrade:** `proxy_http_version 1.1;`, `proxy_set_header Upgrade
  $http_upgrade;` and `proxy_set_header Connection $connection_upgrade;`
  (with the usual `map $http_upgrade $connection_upgrade` block). Without
  them the live streams on `/api/v1/ws` and `/api/v1/tests/{id}/stream` fail.
- **Original host and scheme:** `proxy_set_header Host $host;` and
  `proxy_set_header X-Forwarded-Proto $scheme;`. For dashboard writes and
  WebSocket upgrades the controller compares both the **scheme and host** of
  the browser's `Origin` with the request it receives, so keep `Host`
  unchanged. Because NGINX terminates TLS and forwards plain HTTP, the
  controller sees `http` while the browser sends an `https://` origin, and it
  honors `X-Forwarded-Proto` only from a trusted proxy. Set the auth setting
  `trusted_proxy_cidrs` to the NGINX source addresses (or
  `trusted_proxy_secret_env_var`, with NGINX sending the
  `X-APEXLoad-Proxy-Secret` header); without that, `https://` origins are
  refused with HTTP 403. With Entra sign-in, a redirect URL on the same
  public host also satisfies the check. `trusted_proxy_cidrs` matches the
  immediate peer address, so it needs `externalTrafficPolicy: Local`; with
  `Cluster` the peer is a node address. The same applies to an in-cluster
  NGINX that terminates TLS: use the shared secret, or the Pod CIDR (the node
  subnet CIDR if NGINX runs with `hostNetwork: true`). A CIDR trusts every
  workload in that range, so keep the NetworkPolicy restricted to the NGINX
  pods. The dashboard shows these two fields only in Trusted Headers mode; in
  OIDC mode set them under `auth` with `PUT /api/v1/system/settings` from an
  API client.
- **Timeouts and body size:** `proxy_read_timeout 3600s;`,
  `proxy_send_timeout 3600s;` and `client_max_body_size 64m;`.
- **TLS:** terminate client TLS on the NGINX appliance. The hop from NGINX to
  the internal load balancer is plain HTTP on `8080` unless the controller's
  own TLS is enabled (Helm scale-out peer TLS, described in the table).
- **Leader-only paths in HA:** see the `aks-ha` instructions in the first
  table row. A single upstream over all controller replicas returns HTTP 503
  for leader-only calls that reach a follower.

### Internal load balancer checklist

- The Service must carry
  `service.beta.kubernetes.io/azure-load-balancer-internal: "true"`. The
  Kustomize `ingress-external-nginx` component sets it. In the Helm chart set
  `controller.service.internal: true`; a `LoadBalancer` render fails until
  `internal` is `true` or `false`, because Azure creates a **public** load
  balancer when the annotation is absent.
- The AKS cluster identity needs `Network Contributor` on the VNet (or
  read/join on the subnet); see "Other connections and platform requirements".
  The repository Terraform grants it in the customer-network modes.
- `NetworkPolicy/apexload-controller-ingress` must admit the NGINX source
  (`networkPolicy.ingressFrom` with `externalTrafficPolicy: Local`). The
  chart default admits only the managed-NGINX namespace, which would drop all
  traffic arriving through the load balancer, so the chart refuses a
  `LoadBalancer` Service (and a `NodePort` Service when the Ingress is
  disabled) without `ingressFrom` and an explicit `externalTrafficPolicy`.
- With `controller.ha.enabled`, the chart refuses a `LoadBalancer` Service
  (and a `NodePort` Service when the Ingress is disabled) unless `controller.service.haLeaderRoutingHandled: true`
  confirms that the external proxy routes leader-only paths to
  `apexload-controller-active`.

---

## Open questions for the Solution Architect

1. **Hybrid egress addresses & TLS inspection:** Please confirm the Bastion
   NVA private IP for the `0.0.0.0/0` UDR, the application HTTP(S) proxy
   VIP/FQDN and listener port, whether either layer performs TLS inspection
   (and share its PEM root CA bundle if so), and whether generator load-test
   traffic to SUTs traverses VNet/Bastion routes directly or the application
   HTTP proxy.
2. **Azure LB & `kube-system` NGINX details:** Please confirm Case A
   (Kubernetes-managed LB in `MC_*` forwarding `80`/`443`, and whether Floating
   IP is enabled) vs. Case B (IaC-managed LB in the main cluster RG targeting
   the NGINX VMSS backend pool on `NodePort`s/`hostPort`s), exact client /
   upstream reverse-proxy source CIDRs (not the LB VIP) and backend ports,
   external vs. internal LB scheme (plus whether inbound enters through the
   Bastion NVA to avoid asymmetric routing), and the exact NGINX `IngressClass`,
   pod labels in `kube-system`, and distribution (OSS `kubernetes/ingress-nginx`
   vs. F5 `nginxinc/kubernetes-ingress`).
3. **Private cluster & AKS image bootstrap:** Should the AKS cluster be private?
   Can nodes reach `mcr.microsoft.com` through the firewall, or should we
   configure a network-isolated cluster backed by an ACR Artifact Cache?
4. **SUT placement & load-test volume:** Do the target systems under test sit
   behind the same bastion firewall, and is the firewall sized to handle peak
   load-test throughput and connection counts without distorting latency results?
5. **Private DNS ownership:** Does your landing zone operate central DNS
   forwarders / Azure Private Resolver, and which team/subscription owns the
   `privatelink.*` DNS zones and VNet links?
