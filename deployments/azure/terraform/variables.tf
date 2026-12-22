variable "prefix" {
  description = "Short name prefix for all resources (lowercase alphanumeric)."
  type        = string
  default     = "apexload"

  validation {
    condition     = can(regex("^[a-z][a-z0-9]{2,15}$", var.prefix))
    error_message = "prefix must be 3-16 lowercase alphanumeric characters and start with a letter."
  }
}

variable "environment" {
  description = "Deployment environment tag (e.g. prod, staging)."
  type        = string
  default     = "prod"
}

variable "location" {
  description = "Azure region for all resources."
  type        = string
  default     = "eastus2"
}

variable "kubernetes_version" {
  description = "AKS Kubernetes version. Leave null for the region default."
  type        = string
  default     = null
}

variable "system_node_vm_size" {
  description = "VM size for the system node pool (controller, ingress, monitoring)."
  type        = string
  default     = "Standard_D4s_v5"
}

variable "system_node_count" {
  description = "Node count for the system node pool."
  type        = number
  default     = 2
}

variable "generator_node_vm_size" {
  description = "VM size for the generator node pool. Standard_D4s_v5 is 4 vCPU / 16 GiB; validate KEDA max replicas against pod requests and node reservations."
  type        = string
  default     = "Standard_D4s_v5"
}

variable "generator_node_min_count" {
  description = "Minimum nodes in the autoscaling generator pool."
  type        = number
  default     = 1
}

variable "generator_node_max_count" {
  description = "Maximum nodes in the autoscaling generator pool. Default fits the 50-pod KEDA ceiling on Standard_D4s_v5 with the default pod requests and reservation factor."
  type        = number
  default     = 17
}

variable "generator_keda_max_replicas" {
  description = "KEDA maxReplicaCount from deployments/k8s/aks/generator-keda-scaledobject.yaml. Used to validate generator node-pool capacity."
  type        = number
  default     = 50

  validation {
    condition     = var.generator_keda_max_replicas > 0
    error_message = "generator_keda_max_replicas must be greater than zero."
  }
}

variable "generator_pod_cpu_millicores" {
  description = "CPU request per generator pod in millicores. Keep in sync with deployments/k8s/aks/generator-statefulset.yaml."
  type        = number
  default     = 1000

  validation {
    condition     = var.generator_pod_cpu_millicores > 0
    error_message = "generator_pod_cpu_millicores must be greater than zero."
  }
}

variable "generator_pod_memory_mib" {
  description = "Memory request per generator pod in MiB. Keep in sync with deployments/k8s/aks/generator-statefulset.yaml."
  type        = number
  default     = 2048

  validation {
    condition     = var.generator_pod_memory_mib > 0
    error_message = "generator_pod_memory_mib must be greater than zero."
  }
}

variable "generator_node_reserved_fraction" {
  description = "Conservative fraction of each generator node reserved for kubelet/system overhead and scheduling headroom."
  type        = number
  default     = 0.25

  validation {
    condition     = var.generator_node_reserved_fraction >= 0 && var.generator_node_reserved_fraction < 1
    error_message = "generator_node_reserved_fraction must be >= 0 and < 1."
  }
}

variable "availability_zones" {
  description = "Availability zones used by the AKS system and generator pools. Use an empty list only in regions without zone support."
  type        = list(string)
  default     = ["1", "2", "3"]
}

variable "aks_admin_group_object_ids" {
  description = "Microsoft Entra group object IDs granted AKS admin through Azure RBAC."
  type        = list(string)
  default     = []
}

variable "aks_local_account_disabled" {
  description = "Disable local AKS admin accounts. Keep true for production; the bootstrap role assignment below preserves Terraform operator access by default."
  type        = bool
  default     = true
}

variable "aks_grant_current_user_cluster_admin" {
  description = "Grant the current Terraform principal Azure Kubernetes Service RBAC Cluster Admin on the new cluster for bootstrap access."
  type        = bool
  default     = true
}

variable "aks_auto_upgrade_channel" {
  description = "AKS automatic upgrade channel."
  type        = string
  default     = "stable"

  validation {
    condition     = contains(["patch", "rapid", "stable", "node-image", "none"], var.aks_auto_upgrade_channel)
    error_message = "aks_auto_upgrade_channel must be patch, rapid, stable, node-image, or none."
  }
}

variable "aks_node_os_upgrade_channel" {
  description = "AKS node OS image upgrade channel."
  type        = string
  default     = "NodeImage"

  validation {
    condition     = contains(["Unmanaged", "SecurityPatch", "NodeImage", "None"], var.aks_node_os_upgrade_channel)
    error_message = "aks_node_os_upgrade_channel must be Unmanaged, SecurityPatch, NodeImage, or None."
  }
}

variable "postgres_sku_name" {
  description = "Azure Database for PostgreSQL Flexible Server SKU."
  type        = string
  default     = "GP_Standard_D2ds_v5"
}

variable "postgres_storage_mb" {
  description = "PostgreSQL storage in MB."
  type        = number
  default     = 65536
}

variable "postgres_admin_login" {
  description = "PostgreSQL administrator login name."
  type        = string
  default     = "apexload"
}

variable "redis_sku" {
  description = "Legacy Azure Cache for Redis tier, used only when redis_service=azure_cache_legacy."
  type        = string
  default     = "Standard"
}

variable "redis_capacity" {
  description = "Legacy Azure Cache for Redis capacity, used only when redis_service=azure_cache_legacy."
  type        = number
  default     = 1
}

variable "redis_service" {
  description = "Redis service for new deployments. Azure Cache is retained only as an explicit migration bridge."
  type        = string
  default     = "managed_redis"

  validation {
    condition     = contains(["managed_redis", "azure_cache_legacy"], var.redis_service)
    error_message = "redis_service must be managed_redis or azure_cache_legacy."
  }
}

variable "managed_redis_sku" {
  description = "Azure Managed Redis SKU used for new deployments."
  type        = string
  default     = "Balanced_B1"
}

variable "managed_redis_private_dns_zone_name" {
  description = "Private DNS zone for Azure Managed Redis private endpoints."
  type        = string
  default     = "privatelink.redis.azure.net"
}

variable "acr_sku" {
  description = "Azure Container Registry SKU. Automatically promoted to Premium when acr_private_endpoint_enabled=true."
  type        = string
  default     = "Standard"
}

variable "acr_private_endpoint_enabled" {
  description = "Disable public access on ACR (in private mode), force Premium SKU, and create a registry Private Endpoint + privatelink.azurecr.io DNS zone."
  type        = bool
  default     = false
}

variable "eventhubs_enabled" {
  description = "Provision an Azure Event Hubs namespace + hub for messaging load tests (opt-in)."
  type        = bool
  default     = false
}

variable "eventhubs_name" {
  description = "Event hub (entity) name created in the namespace."
  type        = string
  default     = "apexload-load"
}

variable "eventhubs_sku" {
  description = "Event Hubs namespace SKU (Basic, Standard, Premium). Private Endpoints in network_mode=\"private\" require Standard or Premium."
  type        = string
  default     = "Standard"

  validation {
    condition     = contains(["Basic", "Standard", "Premium"], var.eventhubs_sku)
    error_message = "eventhubs_sku must be Basic, Standard, or Premium."
  }
}

variable "eventhubs_capacity" {
  description = "Event Hubs throughput units (Standard) / processing units."
  type        = number
  default     = 1
}

variable "eventhubs_partition_count" {
  description = "Partition count for the event hub (drives per-partition skew testing)."
  type        = number
  default     = 4
}

variable "authorized_ip_ranges" {
  description = "CIDRs allowed to reach the AKS API server. Empty list = unrestricted (not recommended for prod)."
  type        = list(string)
  default     = []
}

variable "public_network_allowed_cidrs" {
  description = "CIDRs allowed to reach public Storage and Key Vault endpoints when network_mode=public. Empty keeps evaluation-mode public access open."
  type        = list(string)
  default     = []
}

variable "network_mode" {
  description = "Azure data-plane networking mode. Use private for production private endpoints/private DNS; public is evaluation-only."
  type        = string
  default     = "private"

  validation {
    condition     = contains(["private", "public"], var.network_mode)
    error_message = "network_mode must be private or public."
  }
}

variable "vnet_address_space" {
  description = "Address space for the private AKS/data-platform VNet when network_mode=private."
  type        = list(string)
  default     = ["10.42.0.0/16"]
}

variable "aks_system_subnet_prefixes" {
  description = "Subnet prefixes for the AKS system pool when network_mode=private."
  type        = list(string)
  default     = ["10.42.0.0/22"]
}

variable "aks_generator_subnet_prefixes" {
  description = "Subnet prefixes for the AKS generator pool when network_mode=private."
  type        = list(string)
  default     = ["10.42.4.0/22"]
}

variable "private_endpoint_subnet_prefixes" {
  description = "Subnet prefixes for private endpoints when network_mode=private."
  type        = list(string)
  default     = ["10.42.8.0/24"]
}

variable "container_apps_subnet_prefixes" {
  description = "Dedicated infrastructure subnet for the Container Apps environment when network_mode=private."
  type        = list(string)
  default     = ["10.42.12.0/23"]
}

variable "private_dns_zone_names" {
  description = "Private DNS zone names used by Azure private endpoints."
  type = object({
    postgres  = optional(string, "privatelink.postgres.database.azure.com")
    redis     = optional(string, "privatelink.redis.cache.windows.net")
    blob      = optional(string, "privatelink.blob.core.windows.net")
    file      = optional(string, "privatelink.file.core.windows.net")
    keyvault  = optional(string, "privatelink.vaultcore.azure.net")
    acr       = optional(string, "privatelink.azurecr.io")
    eventhubs = optional(string, "privatelink.servicebus.windows.net")
  })
  default = {
    postgres  = "privatelink.postgres.database.azure.com"
    redis     = "privatelink.redis.cache.windows.net"
    blob      = "privatelink.blob.core.windows.net"
    file      = "privatelink.file.core.windows.net"
    keyvault  = "privatelink.vaultcore.azure.net"
    acr       = "privatelink.azurecr.io"
    eventhubs = "privatelink.servicebus.windows.net"
  }
}

variable "azure_files_private_endpoint_enabled" {
  description = "Provision a file subresource Private Endpoint and Private DNS zone for the archive storage account in private mode (for custom/static SMB consumers; note shared_access_key_enabled=false prevents default key-based azurefile-csi dynamic mounts from using this storage account)."
  type        = bool
  default     = true
}

variable "aks_outbound_type" {
  description = "AKS outbound egress type: loadBalancer (default), userDefinedRouting (Bastion/NVA UDR), or none (network-isolated cluster with private API server and ACR Cache bootstrap)."
  type        = string
  default     = "loadBalancer"

  validation {
    condition     = contains(["loadBalancer", "userDefinedRouting", "none"], var.aks_outbound_type)
    error_message = "aks_outbound_type must be loadBalancer, userDefinedRouting, or none."
  }
}

variable "egress_firewall_private_ip" {
  description = "Private IPv4 address of the customer Bastion/NVA firewall next hop. When set on managed AKS subnets with aks_outbound_type=\"userDefinedRouting\", creates a 0.0.0.0/0 -> VirtualAppliance route table and associates it with managed AKS subnets."
  type        = string
  default     = null

  validation {
    condition = var.egress_firewall_private_ip == null ? true : (
      can(regex("^(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])(?:\\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])){3}$", var.egress_firewall_private_ip)) &&
      !contains(["0.0.0.0", "255.255.255.255"], var.egress_firewall_private_ip) &&
      !startswith(var.egress_firewall_private_ip, "127.") &&
      !startswith(var.egress_firewall_private_ip, "169.254.") &&
      try(tonumber(split(".", var.egress_firewall_private_ip)[0]) >= 1 && tonumber(split(".", var.egress_firewall_private_ip)[0]) < 224, false)
    )
    error_message = "egress_firewall_private_ip must be null or a valid unicast non-loopback, non-link-local, non-multicast/reserved IPv4 address."
  }
}

variable "aks_http_proxy_config" {
  description = "Optional AKS node-level http_proxy_config. Leave null for the hybrid Bastion UDR + pod-level HTTP proxy architecture so node/OS binary pulls stay on the UDR. trusted_ca accepts raw PEM (auto-base64 encoded) or pre-encoded base64."
  type = object({
    http_proxy  = optional(string)
    https_proxy = optional(string)
    no_proxy    = optional(list(string), [])
    trusted_ca  = optional(string)
  })
  default   = null
  sensitive = true

  validation {
    condition = (
      var.aks_http_proxy_config == null ||
      try(trimspace(var.aks_http_proxy_config.http_proxy), "") != "" ||
      try(trimspace(var.aks_http_proxy_config.https_proxy), "") != ""
    )
    error_message = "aks_http_proxy_config requires http_proxy or https_proxy to be set when non-null (and Azure AKS requires a proxy URL whenever trusted_ca is provided)."
  }
}

variable "aks_private_cluster_enabled" {
  description = "Provision AKS as a private cluster (omits api_server_access_profile.authorized_ip_ranges)."
  type        = bool
  default     = false
}

variable "aks_private_dns_zone_id" {
  description = "Private DNS zone setting for a private AKS cluster (\"System\" or \"None\" with SystemAssigned identity; custom zone IDs require switching AKS to a UserAssigned identity with Private DNS Zone Contributor)."
  type        = string
  default     = null

  validation {
    condition     = var.aks_private_dns_zone_id == null || trimspace(var.aks_private_dns_zone_id) != ""
    error_message = "aks_private_dns_zone_id must be null or a non-empty string."
  }
}

variable "aks_web_app_routing_enabled" {
  description = "Enable the managed NGINX (Web Application Routing) AKS add-on. Set false when using customer-managed NGINX in kube-system or an external NGINX appliance."
  type        = bool
  default     = true
}

variable "aks_bootstrap_artifact_source" {
  description = "AKS bootstrap artifact source: Direct (MCR) or Cache (ACR Artifact Cache for network-isolated clusters)."
  type        = string
  default     = "Direct"

  validation {
    condition     = contains(["Direct", "Cache"], var.aks_bootstrap_artifact_source)
    error_message = "aks_bootstrap_artifact_source must be Direct or Cache."
  }
}

variable "aks_bootstrap_container_registry_id" {
  description = "Pre-configured ACR resource ID (with MCR/MAR cache rules, a Private Endpoint, and anonymous pull enabled for bootstrap; using a pre-assigned UserAssigned kubelet identity with AcrPull instead requires editing aks.tf away from SystemAssigned) required for AKS bootstrap_profile when aks_bootstrap_artifact_source=\"Cache\"."
  type        = string
  default     = null

  validation {
    condition     = var.aks_bootstrap_container_registry_id == null || trimspace(var.aks_bootstrap_container_registry_id) != ""
    error_message = "aks_bootstrap_container_registry_id must be null or a non-empty resource ID."
  }
}

variable "existing_vnet_id" {
  description = "Bring-your-own VNet resource ID. When set, skips creating the managed VNet and requires existing subnet IDs for enabled components."
  type        = string
  default     = null

  validation {
    condition     = var.existing_vnet_id == null || trimspace(var.existing_vnet_id) != ""
    error_message = "existing_vnet_id must be null or a non-empty resource ID."
  }
}

variable "existing_aks_system_subnet_id" {
  description = "Bring-your-own AKS system node pool subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aks_system_subnet_id == null || trimspace(var.existing_aks_system_subnet_id) != ""
    error_message = "existing_aks_system_subnet_id must be null or a non-empty resource ID."
  }
}

variable "existing_aks_generator_subnet_id" {
  description = "Bring-your-own AKS generator node pool subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aks_generator_subnet_id == null || trimspace(var.existing_aks_generator_subnet_id) != ""
    error_message = "existing_aks_generator_subnet_id must be null or a non-empty resource ID."
  }
}

variable "existing_private_endpoints_subnet_id" {
  description = "Bring-your-own Private Endpoints subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_private_endpoints_subnet_id == null || trimspace(var.existing_private_endpoints_subnet_id) != ""
    error_message = "existing_private_endpoints_subnet_id must be null or a non-empty resource ID."
  }
}

variable "existing_aca_infra_subnet_id" {
  description = "Bring-your-own Container Apps infrastructure subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aca_infra_subnet_id == null || trimspace(var.existing_aca_infra_subnet_id) != ""
    error_message = "existing_aca_infra_subnet_id must be null or a non-empty resource ID."
  }
}

variable "existing_aci_generator_subnet_id" {
  description = "Bring-your-own delegated Container Instances subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aci_generator_subnet_id == null || trimspace(var.existing_aci_generator_subnet_id) != ""
    error_message = "existing_aci_generator_subnet_id must be null or a non-empty resource ID."
  }
}

variable "existing_private_dns_zone_ids" {
  description = "Map of centrally managed Private DNS zone IDs to reuse instead of creating zones/default links. Recognized keys: postgres, redis, blob, file, keyvault (or vault), acr, eventhubs, aks (custom aks zone IDs require UserAssigned AKS identity)."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for k, v in var.existing_private_dns_zone_ids :
      contains(["postgres", "redis", "blob", "file", "keyvault", "vault", "acr", "eventhubs", "aks"], k) && trimspace(v) != ""
      ]) && !(
      contains(keys(var.existing_private_dns_zone_ids), "keyvault") &&
      contains(keys(var.existing_private_dns_zone_ids), "vault") &&
      lookup(var.existing_private_dns_zone_ids, "keyvault", "") != lookup(var.existing_private_dns_zone_ids, "vault", "")
    )
    error_message = "existing_private_dns_zone_ids keys must be one of postgres, redis, blob, file, keyvault, vault, acr, eventhubs, aks with non-empty values, and keyvault/vault must not conflict."
  }
}

variable "private_dns_vnet_link_ids" {
  description = "Additional hub or DNS-resolver VNet resource IDs (static map keys -> VNet IDs) to link to Terraform-managed Private DNS zones."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for k, v in var.private_dns_vnet_link_ids :
      can(regex("^[a-zA-Z0-9](?:[a-zA-Z0-9_.-]{0,38}[a-zA-Z0-9_])?$", k)) && trimspace(v) != ""
    ])
    error_message = "private_dns_vnet_link_ids keys must be 1-40 Azure-safe characters ([a-zA-Z0-9_.-], starting alphanumeric, ending alphanumeric or underscore) and values must be non-empty VNet resource IDs."
  }
}

variable "manage_nsgs" {
  description = "Manage NSGs on Terraform-created AKS and Private Endpoints subnets. Null enables NSGs automatically for network_mode=\"private\" on managed subnets when aks_outbound_type is userDefinedRouting or none, and keeps them disabled on default loadBalancer clusters (preserving existing ingress) and BYO VNets."
  type        = bool
  default     = null
}

variable "inbound_source_cidrs" {
  description = "Customer NGINX / load balancer source CIDRs (CIDRs only; service tags like \"Internet\" are rejected by Azure source_address_prefixes) allowed to reach AKS node subnets on inbound_destination_ports. Required when manage_nsgs is active with aks_web_app_routing_enabled=true."
  type        = list(string)
  default     = []
  nullable    = false

  validation {
    condition = alltrue([
      for c in var.inbound_source_cidrs :
      can(cidrhost(c, 0)) && try(
        strcontains(c, ":")
        ? cidrhost(c, 0) == cidrhost("${split("/", c)[0]}/128", 0) && split("/", c)[1] == tostring(tonumber(split("/", c)[1]))
        : c == "${cidrhost(c, 0)}/${tonumber(split("/", c)[1])}",
        false
      )
    ])
    error_message = "inbound_source_cidrs entries must be valid canonical IPv4 or valid IPv6 CIDR blocks with no host bits set and no leading zeros in the prefix length (service tags are not accepted)."
  }

  validation {
    condition = length(distinct([
      for c in var.inbound_source_cidrs :
      try(strcontains(c, ":"), false) ? "v6" : "v4"
      if can(cidrhost(c, 0))
    ])) <= 1
    error_message = "inbound_source_cidrs cannot mix IPv4 and IPv6 CIDR blocks in a single Azure NSG rule."
  }
}

variable "inbound_allow_generator_subnet" {
  description = "When true (default for externalTrafficPolicy: Cluster safety), also apply inbound_source_cidrs/inbound_destination_ports to the aks-generators subnet NSG. Set false when loadgen is excluded from external Load Balancers or externalTrafficPolicy: Local is used."
  type        = bool
  default     = true
  nullable    = false
}

variable "inbound_destination_ports" {
  description = "Destination ports (or ranges such as \"30000-32767\" for NodePorts) allowed from inbound_source_cidrs to AKS node subnets."
  type        = list(string)
  default     = ["80", "443"]
  nullable    = false

  validation {
    condition     = length(var.inbound_source_cidrs) == 0 || length(var.inbound_destination_ports) > 0
    error_message = "inbound_destination_ports must be non-empty when inbound_source_cidrs is set."
  }
}

variable "application_proxy_cidrs" {
  description = "Explicit corporate HTTP(S) proxy CIDRs allowed outbound from AKS node subnets when manage_nsgs is active."
  type        = list(string)
  default     = []
  nullable    = false

  validation {
    condition = alltrue([
      for c in var.application_proxy_cidrs :
      can(cidrhost(c, 0)) && try(
        strcontains(c, ":")
        ? cidrhost(c, 0) == cidrhost("${split("/", c)[0]}/128", 0) && split("/", c)[1] == tostring(tonumber(split("/", c)[1]))
        : c == "${cidrhost(c, 0)}/${tonumber(split("/", c)[1])}",
        false
      )
    ])
    error_message = "application_proxy_cidrs entries must be valid canonical IPv4 or valid IPv6 CIDR blocks with no host bits set and no leading zeros in the prefix length (service tags are not accepted)."
  }

  validation {
    condition = length(distinct([
      for c in var.application_proxy_cidrs :
      try(strcontains(c, ":"), false) ? "v6" : "v4"
      if can(cidrhost(c, 0))
    ])) <= 1
    error_message = "application_proxy_cidrs cannot mix IPv4 and IPv6 CIDR blocks in a single Azure NSG rule."
  }
}

variable "application_proxy_ports" {
  description = "Destination TCP ports for application_proxy_cidrs outbound NSG rules."
  type        = list(string)
  default     = ["3128"]
  nullable    = false

  validation {
    condition     = length(var.application_proxy_cidrs) == 0 || length(var.application_proxy_ports) > 0
    error_message = "application_proxy_ports must be non-empty when application_proxy_cidrs is set."
  }
}

variable "private_endpoint_allowed_source_cidrs" {
  description = "Optional operator/CI jumpbox CIDRs allowed inbound to the shared Private Endpoints subnet on TCP 5432 and 443 (covers all HTTPS PEs in the subnet: Key Vault, Blob, ACR, and Event Hubs) when manage_nsgs is active."
  type        = list(string)
  default     = []
  nullable    = false

  validation {
    condition = alltrue([
      for c in var.private_endpoint_allowed_source_cidrs :
      can(cidrhost(c, 0)) && try(
        strcontains(c, ":")
        ? cidrhost(c, 0) == cidrhost("${split("/", c)[0]}/128", 0) && split("/", c)[1] == tostring(tonumber(split("/", c)[1]))
        : c == "${cidrhost(c, 0)}/${tonumber(split("/", c)[1])}",
        false
      )
    ])
    error_message = "private_endpoint_allowed_source_cidrs entries must be valid canonical IPv4 or valid IPv6 CIDR blocks with no host bits set and no leading zeros in the prefix length (service tags are not accepted)."
  }

  validation {
    condition = length(distinct([
      for c in var.private_endpoint_allowed_source_cidrs :
      try(strcontains(c, ":"), false) ? "v6" : "v4"
      if can(cidrhost(c, 0))
    ])) <= 1
    error_message = "private_endpoint_allowed_source_cidrs cannot mix IPv4 and IPv6 CIDR blocks in a single Azure NSG rule."
  }
}

variable "managed_prometheus_mode" {
  description = "Prometheus integration mode for deployment artifacts: kube_prometheus_stack or azure_monitor."
  type        = string
  default     = "kube_prometheus_stack"

  validation {
    condition     = contains(["kube_prometheus_stack", "azure_monitor"], var.managed_prometheus_mode)
    error_message = "managed_prometheus_mode must be kube_prometheus_stack or azure_monitor."
  }
}

variable "cert_manager_mode" {
  description = "How gRPC mTLS secrets are provisioned: cert_manager, key_vault_csi, or external."
  type        = string
  default     = "external"

  validation {
    condition     = contains(["cert_manager", "key_vault_csi", "external"], var.cert_manager_mode)
    error_message = "cert_manager_mode must be cert_manager, key_vault_csi, or external."
  }
}

variable "postgres_allowed_cidrs" {
  description = "Extra CIDRs allowed through the PostgreSQL firewall (e.g. office egress for psql access during migration). AKS egress is allowed automatically."
  type        = map(string)
  default     = {}
}

variable "tags" {
  description = "Extra tags merged onto every resource."
  type        = map(string)
  default     = {}
}

variable "controller_compute" {
  description = "Controller runtime. AKS is omitted when neither controller nor generators select it."
  type        = string
  default     = "aks"
  validation {
    condition     = contains(["aks", "container_apps", "external"], var.controller_compute)
    error_message = "controller_compute must be aks, container_apps, or external."
  }
}

variable "generator_compute" {
  description = "Generator runtime. container_apps provisions a warm app plus a manual burst Job; container_instances provisions a burst-only ACI template on a delegated subnet; external emits no generator compute."
  type        = string
  default     = "aks"
  validation {
    condition     = contains(["aks", "container_apps", "container_instances", "external"], var.generator_compute)
    error_message = "generator_compute must be aks, container_apps, container_instances, or external."
  }
}

variable "container_instances_subnet_prefixes" {
  description = "Address prefixes for the delegated Container Instances subnet. Must sit inside vnet_address_space when using the Terraform-managed VNet."
  type        = list(string)
  default     = ["10.42.16.0/24"]
}

variable "controller_image" {
  description = "Immutable controller image reference used by Container Apps."
  type        = string
  default     = ""
}

variable "generator_image" {
  description = "Immutable generator image reference used by the warm app and burst Job."
  type        = string
  default     = ""
}

variable "controller_public_url" {
  description = "Externally reachable HTTPS controller origin used by reverse generators. Leave empty until ingress DNS is known and then re-apply."
  type        = string
  default     = ""
}

variable "generator_gateway_token" {
  description = "Target-scoped reverse enrollment token returned once by APEX Load registration. Store in Terraform state through an encrypted remote backend."
  type        = string
  default     = ""
  sensitive   = true
}

variable "generator_execution_slot" {
  description = "Controller execution slot (0 = primary, N >= 1 = worker slot N) this stack's reverse generators and their execution target belong to. Set on every reverse generator as APEXLOAD_EXECUTION_SLOT so it dials its slot's gateway path directly instead of depending on slot 0 to redirect it; it must equal the execution target's execution_slot. Leave 0 unless multi-controller scale-out binds this target to a worker slot."
  type        = number
  default     = 0
  validation {
    condition     = var.generator_execution_slot >= 0 && floor(var.generator_execution_slot) == var.generator_execution_slot
    error_message = "generator_execution_slot must be a non-negative integer."
  }
}
