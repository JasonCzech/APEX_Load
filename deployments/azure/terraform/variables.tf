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

variable "egress_firewall_connectivity_confirmed" {
  description = "Set true to confirm that the Terraform-managed VNet can reach an egress_firewall_private_ip outside vnet_address_space although this module does not create the whole path: the hub owner has already created the hub-to-spoke half of the hub_vnet_id peering, or connectivity is managed elsewhere (then leave hub_vnet_id null). It must work before the cluster is created, because nodes need egress while they bootstrap."
  type        = bool
  default     = false
  nullable    = false
}

variable "hub_vnet_id" {
  description = "Hub VNet resource ID (normally the one holding the egress firewall) to peer the Terraform-managed VNet to. Creates the spoke-to-hub half, which needs Microsoft.Network/virtualNetworks/peer/action on the hub. The peering carries traffic only once the hub-to-spoke half exists too, so a firewall in the hub also needs hub_peering_create_reverse=true, or two steps: (1) terraform apply -target=azurerm_virtual_network.main and have the hub owner peer the hub to it (output vnet_id); (2) set egress_firewall_connectivity_confirmed=true and run the full apply. That order also works with hub_peering_use_remote_gateways."
  type        = string
  default     = null

  validation {
    condition     = var.hub_vnet_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/virtualNetworks/[^/]+$", var.hub_vnet_id))
    error_message = "hub_vnet_id must be null or a full VNet resource ID (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/virtualNetworks/...), with the segment names spelled in exactly that case."
  }
}

variable "hub_peering_create_reverse" {
  description = "Also create the hub-to-spoke half of the hub_vnet_id peering. Needs Network Contributor on the hub VNet, and the hub must be in the subscription Terraform deploys to."
  type        = bool
  default     = false
  nullable    = false
}

variable "hub_peering_allow_forwarded_traffic" {
  description = "Let the managed VNet accept traffic the hub forwards from other networks (on-premises or other spokes through the firewall). Traffic that starts in the hub, and replies, do not need it."
  type        = bool
  default     = true
  nullable    = false
}

variable "hub_peering_use_remote_gateways" {
  description = "Use the hub's VPN/ExpressRoute gateway from the managed VNet. Azure accepts this on the spoke half only after the hub half exists and allows gateway transit: hub_peering_create_reverse=true does both in order; otherwise the hub owner must create their half with gateway transit before the full apply (see hub_vnet_id)."
  type        = bool
  default     = false
  nullable    = false
}

variable "aks_control_plane_identity_type" {
  description = "Identity type of the AKS control plane: UserAssigned or SystemAssigned. Null keeps SystemAssigned on default clusters and selects UserAssigned (created by this module, with its roles granted before the cluster exists) when aks_outbound_type is not loadBalancer, existing_vnet_id is set, aks_private_cluster_enabled=true, or a customer bootstrap registry is used. Switching an existing cluster updates it in place, without replacement, but AKS keeps using the old identity until its token expires, which can take several hours; set SystemAssigned to avoid the switch."
  type        = string
  default     = null

  validation {
    condition     = var.aks_control_plane_identity_type == null ? true : contains(["SystemAssigned", "UserAssigned"], var.aks_control_plane_identity_type)
    error_message = "aks_control_plane_identity_type must be null, SystemAssigned, or UserAssigned."
  }
}

variable "existing_aks_control_plane_identity_id" {
  description = "Resource ID of an existing user-assigned identity to use for the AKS control plane instead of creating one. The Terraform principal needs Managed Identity Operator on it."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aks_control_plane_identity_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.ManagedIdentity/userAssignedIdentities/[^/]+$", var.existing_aks_control_plane_identity_id))
    error_message = "existing_aks_control_plane_identity_id must be null or a full user-assigned identity resource ID (Azure spells the segments resourceGroups/.../providers/Microsoft.ManagedIdentity/userAssignedIdentities, and case matters)."
  }
}

variable "existing_aks_control_plane_identity_principal_id" {
  description = "Principal (object) ID of existing_aks_control_plane_identity_id. Required unless aks_manage_network_role_assignments=false."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aks_control_plane_identity_id == null || var.aks_manage_network_role_assignments == false || var.existing_aks_control_plane_identity_principal_id != null
    error_message = "existing_aks_control_plane_identity_principal_id is required so Terraform can grant network roles to the existing identity; set it, or set aks_manage_network_role_assignments=false and grant the roles in the aks_control_plane_required_role_assignments output yourself."
  }

  validation {
    condition     = var.existing_aks_control_plane_identity_principal_id == null || var.existing_aks_control_plane_identity_id != null
    error_message = "existing_aks_control_plane_identity_principal_id has no effect without existing_aks_control_plane_identity_id; set both or neither."
  }
}

variable "aks_manage_network_role_assignments" {
  description = "Create the role assignments the cluster's identities need: Network Contributor on the AKS subnets, aks_load_balancer_subnet_ids, and route tables (also on the VNet for a private cluster that uses a private DNS zone), Private DNS Zone Contributor on a custom AKS zone, and for a customer bootstrap registry the pull role and Managed Identity Operator on the kubelet identity. An internal load balancer Service stays Pending without the subnet role. Null creates them in the customer-network modes, with a user-assigned identity, with aks_load_balancer_subnet_ids, and when managed NGINX is Internal, and leaves default clusters unchanged; set true on a default cluster that uses other internal load balancers. Needs Microsoft.Authorization/roleAssignments/write on those scopes: set false when you lack it and have their owner grant the aks_control_plane_required_role_assignments output. With false and a customer bootstrap registry the roles must exist before the cluster, so either (a) supply existing_aks_control_plane_identity_id, its principal ID, and existing_aks_kubelet_identity, all already granted, or (b) work in two steps: run terraform apply -target=azurerm_user_assigned_identity.aks_control_plane -target=azurerm_user_assigned_identity.aks_kubelet -target=azurerm_subnet.aks_system -target=azurerm_subnet.aks_generators -target=azurerm_route_table.aks_egress (all five, also on a bring-your-own VNet, or Terraform does not update the output), have the owner grant what the output lists, then run the full apply. Upgrade note: Azure rejects a role assignment that already exists (RoleAssignmentExists, 409). If you granted one of these roles by hand, or supply identities that already hold them, import the assignment into the resource named in the error, delete the manual one, or set false."
  type        = bool
  default     = null
}

variable "existing_aks_route_table_ids" {
  description = "Route tables attached to bring-your-own AKS subnets (static map keys -> route table IDs), so the control-plane identity is also granted Network Contributor on them. List a route table that both subnets share only once."
  type        = map(string)
  default     = {}
  nullable    = false

  validation {
    condition     = alltrue([for id in values(var.existing_aks_route_table_ids) : can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/routeTables/[^/]+$", id))])
    error_message = "existing_aks_route_table_ids values must be full route table resource IDs (Azure spells the segments resourceGroups/.../providers/Microsoft.Network/routeTables, and case matters)."
  }

  validation {
    condition     = length(distinct([for id in values(var.existing_aks_route_table_ids) : lower(id)])) == length(var.existing_aks_route_table_ids)
    error_message = "existing_aks_route_table_ids lists the same ID twice; Azure rejects a second identical role assignment."
  }
}

variable "aks_load_balancer_subnet_ids" {
  description = "Extra subnets of the cluster VNet that internal load balancers use through the service.beta.kubernetes.io/azure-load-balancer-internal-subnet annotation (static map keys -> subnet IDs), so the control-plane identity is also granted Network Contributor on them. Not needed when load balancers sit in the AKS subnets. Subnets and their NSGs are yours to manage. Do not list the AKS subnets themselves."
  type        = map(string)
  default     = {}
  nullable    = false

  validation {
    condition     = alltrue([for id in values(var.aks_load_balancer_subnet_ids) : can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/virtualNetworks/[^/]+/subnets/[^/]+$", id))])
    error_message = "aks_load_balancer_subnet_ids values must be full subnet resource IDs (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/virtualNetworks/.../subnets/..., segment names in exactly that case)."
  }

  validation {
    condition     = length(distinct([for id in values(var.aks_load_balancer_subnet_ids) : lower(id)])) == length(var.aks_load_balancer_subnet_ids)
    error_message = "aks_load_balancer_subnet_ids lists the same ID twice; Azure rejects a second identical role assignment."
  }
}

variable "aks_pod_cidr" {
  description = "Azure CNI Overlay pod CIDR. Null uses the AKS default, 10.244.0.0/16. Must not overlap the VNet or the AKS service CIDR (10.0.0.0/16), both checked when set, or peered networks and on-premises ranges, which Terraform cannot check. The managed node NSGs allow this range, so set it if an existing cluster uses another one. Changing it on an existing cluster replaces the cluster."
  type        = string
  default     = null

  validation {
    condition     = var.aks_pod_cidr == null || (can(cidrnetmask(var.aks_pod_cidr)) && try(cidrhost(var.aks_pod_cidr, 0) == split("/", var.aks_pod_cidr)[0], false))
    error_message = "aks_pod_cidr must be null or an IPv4 CIDR block with no host bits set."
  }
}

variable "aks_http_proxy_config" {
  description = "Optional AKS node-level http_proxy_config. Leave null for the hybrid Bastion UDR + pod-level HTTP proxy architecture so node/OS binary pulls stay on the UDR. http_proxy must be an http:// URL; https_proxy may be http:// or https://; neither may contain credentials, which AKS does not support. trusted_ca accepts raw PEM (auto-base64 encoded) or pre-encoded base64. no_proxy is applied only when the proxy is first configured: AKS adds its own entries, so Terraform ignores later changes to it (use az aks update)."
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

  validation {
    condition = var.aks_http_proxy_config == null ? true : (
      try(trimspace(var.aks_http_proxy_config.http_proxy), "") == "" || can(regex("^(?i:http)://[^/\\s]+", trimspace(var.aks_http_proxy_config.http_proxy)))
      ) && (
      try(trimspace(var.aks_http_proxy_config.https_proxy), "") == "" || can(regex("^(?i:https?)://[^/\\s]+", trimspace(var.aks_http_proxy_config.https_proxy)))
    )
    error_message = "aks_http_proxy_config.http_proxy must be an http:// URL (AKS does not accept https:// there), and https_proxy must be an http:// or https:// URL."
  }

  validation {
    condition = var.aks_http_proxy_config == null ? true : (
      !can(regex("@", var.aks_http_proxy_config.http_proxy)) && !can(regex("@", var.aks_http_proxy_config.https_proxy))
    )
    error_message = "aks_http_proxy_config proxy URLs must not contain a user name or password: AKS does not support authenticated proxies, and the value would be readable on every node and in every pod."
  }
}

variable "aks_private_cluster_enabled" {
  description = "Provision AKS as a private cluster (omits api_server_access_profile.authorized_ip_ranges)."
  type        = bool
  default     = false
}

variable "aks_private_dns_zone_id" {
  description = "Private DNS zone for a private AKS cluster. \"System\" (the default): AKS creates the zone. \"None\": no zone, which requires aks_private_cluster_public_fqdn_enabled=true. A zone resource ID (privatelink.<region>.azmk8s.io or a subzone of it): uses your zone, with a user-assigned control-plane identity that gets Private DNS Zone Contributor on it. AKS links the zone to the cluster VNet itself. Changing this replaces the cluster."
  type        = string
  default     = null

  validation {
    condition     = var.aks_private_dns_zone_id == null ? true : contains(["System", "None"], var.aks_private_dns_zone_id) || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/privateDnsZones/(?i:([a-z0-9-]{1,32}\\.)?privatelink\\.[a-z0-9]+\\.azmk8s\\.io)$", var.aks_private_dns_zone_id))
    error_message = "aks_private_dns_zone_id must be null, \"System\", \"None\" (case-sensitive), or the resource ID of a private DNS zone named privatelink.<region>.azmk8s.io or <subzone>.privatelink.<region>.azmk8s.io (subzone up to 32 characters)."
  }
}

variable "aks_private_cluster_public_fqdn_enabled" {
  description = "Publish a public DNS name for a private cluster's API server. It resolves to the private address, so it does not expose the API server. Required with aks_private_dns_zone_id=\"None\"."
  type        = bool
  default     = false
  nullable    = false
}

variable "aks_web_app_routing_enabled" {
  description = "Enable the managed NGINX (Web Application Routing) AKS add-on. Set false when using customer-managed NGINX in kube-system or an external NGINX appliance."
  type        = bool
  default     = true
}

variable "aks_web_app_routing_default_nginx_controller" {
  description = "Load balancer of the managed NGINX ingress controller: Internal, External, AnnotationControlled (the Azure default: public unless its annotations say otherwise), or None (no default controller). Null uses Internal with aks_outbound_type=userDefinedRouting, where replies from a public load balancer would leave through the firewall, and AnnotationControlled otherwise. Internal also makes the module create the network role assignments. Upgrade note: a userDefinedRouting cluster created before this variable existed runs AnnotationControlled, so its next apply moves managed NGINX to an internal load balancer and its address changes; set AnnotationControlled to keep the current behaviour."
  type        = string
  default     = null

  validation {
    condition     = var.aks_web_app_routing_default_nginx_controller == null ? true : contains(["Internal", "External", "AnnotationControlled", "None"], var.aks_web_app_routing_default_nginx_controller)
    error_message = "aks_web_app_routing_default_nginx_controller must be null, Internal, External, AnnotationControlled, or None."
  }
}

variable "aks_bootstrap_artifact_source" {
  description = "AKS bootstrap artifact source: Direct (MCR) or Cache (ACR Artifact Cache for network-isolated clusters). Cache uses aks_bootstrap_container_registry_id when set, otherwise a registry that AKS creates and manages. Null leaves the setting to Azure, which uses Direct for a new cluster; it is rejected together with aks_bootstrap_container_registry_id or a pre-created kubelet identity. To take an existing cluster off Cache, always set \"Direct\" explicitly, read aks_bootstrap_kubelet_identity_enabled first, and reimage every node pool right after the apply (az aks upgrade --node-image-only). Removing the bootstrap variables instead leaves the cluster on Cache but deletes what Cache needs (the registry pull role, private endpoint, and possibly the DNS zone), so new and reimaged nodes cannot start."
  type        = string
  default     = null

  validation {
    condition     = var.aks_bootstrap_artifact_source == null ? true : contains(["Direct", "Cache"], var.aks_bootstrap_artifact_source)
    error_message = "aks_bootstrap_artifact_source must be null, Direct, or Cache."
  }
}

variable "aks_bootstrap_container_registry_id" {
  description = "Your own Premium ACR (full resource ID) for aks_bootstrap_artifact_source=\"Cache\", with the cache rule Microsoft requires (mcr.microsoft.com/* to aks-managed-repository/*). Nodes pull from it with a pre-created kubelet identity (see aks_bootstrap_kubelet_identity_enabled); anonymous pull is not needed. Null uses an AKS-managed registry, which requires acr_private_endpoint_enabled=false and a VNet with no other privatelink.azurecr.io zone linked; the provider reads back the registry AKS created, so each later plan may show an in-place bootstrap_profile change."
  type        = string
  default     = null

  validation {
    condition     = var.aks_bootstrap_container_registry_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.ContainerRegistry/registries/[^/]+$", var.aks_bootstrap_container_registry_id))
    error_message = "aks_bootstrap_container_registry_id must be null or a full registry resource ID (/subscriptions/.../resourceGroups/.../providers/Microsoft.ContainerRegistry/registries/...), with the segment names spelled in exactly that case."
  }
}

variable "aks_bootstrap_registry_private_endpoint_enabled" {
  description = "Create a private endpoint for aks_bootstrap_container_registry_id in the Private Endpoints subnet and register it in the deployment's privatelink.azurecr.io zone. Null does so when acr_private_endpoint_enabled=true and this module creates that zone; with existing_private_dns_zone_ids[\"acr\"], null assumes the zone already holds the registry's records. The Terraform principal needs private endpoint connection approval rights on the registry."
  type        = bool
  default     = null
}

variable "aks_bootstrap_kubelet_identity_enabled" {
  description = "Give the cluster a pre-created kubelet identity that holds the pull role on aks_bootstrap_container_registry_id before nodes start, as Microsoft requires for a customer bootstrap registry. Null means true while that registry or existing_aks_kubelet_identity is set, and false otherwise. A cluster created with this identity keeps it for life: set true explicitly BEFORE you switch aks_bootstrap_artifact_source to \"Direct\" or remove the registry, and never set it to false on such a cluster. Otherwise Terraform deletes the identity and its roles while the nodes still use it, and all image pulls from ACR fail. Any EXISTING cluster without this identity, including one that is only now adopting the registry, must set false, because adding a kubelet identity REPLACES the cluster. It then keeps its AKS-created kubelet identity, but Terraform can grant that one the pull role only after it has updated the cluster, so first grant it by hand (principal ID: output aks_kubelet_identity) and import the assignment into azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull[0]. Do not set false for a new cluster, because nodes would start before the role exists."
  type        = bool
  default     = null
}

variable "existing_aks_kubelet_identity" {
  description = "Existing user-assigned identity to use as the kubelet identity instead of creating one: resource ID, client ID, and principal (object) ID. It works with or without a customer bootstrap registry, but aks_bootstrap_artifact_source must then be set explicitly. It is fixed when the cluster is created: adding, changing, or removing it later replaces the cluster or leaves it on an identity Terraform no longer grants roles to."
  type = object({
    id           = string
    client_id    = string
    principal_id = string
  })
  default = null

  validation {
    condition     = var.existing_aks_kubelet_identity == null ? true : can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.ManagedIdentity/userAssignedIdentities/[^/]+$", var.existing_aks_kubelet_identity.id)) && try(length(var.existing_aks_kubelet_identity.client_id) > 0 && length(var.existing_aks_kubelet_identity.principal_id) > 0, false)
    error_message = "existing_aks_kubelet_identity needs a full user-assigned identity resource ID (/subscriptions/.../resourceGroups/.../providers/Microsoft.ManagedIdentity/userAssignedIdentities/..., segment names in exactly that case) and non-empty client_id and principal_id."
  }
}

variable "aks_bootstrap_registry_pull_role" {
  description = "Role that lets the kubelet identity pull from aks_bootstrap_container_registry_id: AcrPull, or Container Registry Repository Reader when that registry uses the RBAC + ABAC repository permissions mode."
  type        = string
  default     = "AcrPull"

  validation {
    condition     = contains(["AcrPull", "Container Registry Repository Reader"], var.aks_bootstrap_registry_pull_role)
    error_message = "aks_bootstrap_registry_pull_role must be AcrPull or Container Registry Repository Reader."
  }
}

variable "existing_vnet_id" {
  description = "Bring-your-own VNet resource ID. When set, skips creating the managed VNet and requires existing subnet IDs for enabled components. Upgrade note: every resource ID variable of this module needs the exact segment spelling that Azure documents, for example resourceGroups and not resourcegroups; the Azure CLI and portal sometimes return other casing."
  type        = string
  default     = null

  validation {
    condition     = var.existing_vnet_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/virtualNetworks/[^/]+$", var.existing_vnet_id))
    error_message = "existing_vnet_id must be null or a full VNet resource ID (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/virtualNetworks/...), with the segment names spelled in exactly that case."
  }
}

variable "existing_aks_system_subnet_id" {
  description = "Bring-your-own AKS system node pool subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aks_system_subnet_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/virtualNetworks/[^/]+/subnets/[^/]+$", var.existing_aks_system_subnet_id))
    error_message = "existing_aks_system_subnet_id must be null or a full subnet resource ID (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/virtualNetworks/.../subnets/...), with the segment names spelled in exactly that case."
  }
}

variable "existing_aks_generator_subnet_id" {
  description = "Bring-your-own AKS generator node pool subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aks_generator_subnet_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/virtualNetworks/[^/]+/subnets/[^/]+$", var.existing_aks_generator_subnet_id))
    error_message = "existing_aks_generator_subnet_id must be null or a full subnet resource ID (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/virtualNetworks/.../subnets/...), with the segment names spelled in exactly that case."
  }
}

variable "existing_private_endpoints_subnet_id" {
  description = "Bring-your-own Private Endpoints subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_private_endpoints_subnet_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/virtualNetworks/[^/]+/subnets/[^/]+$", var.existing_private_endpoints_subnet_id))
    error_message = "existing_private_endpoints_subnet_id must be null or a full subnet resource ID (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/virtualNetworks/.../subnets/...), with the segment names spelled in exactly that case."
  }
}

variable "existing_aca_infra_subnet_id" {
  description = "Bring-your-own Container Apps infrastructure subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aca_infra_subnet_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/virtualNetworks/[^/]+/subnets/[^/]+$", var.existing_aca_infra_subnet_id))
    error_message = "existing_aca_infra_subnet_id must be null or a full subnet resource ID (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/virtualNetworks/.../subnets/...), with the segment names spelled in exactly that case."
  }
}

variable "existing_aci_generator_subnet_id" {
  description = "Bring-your-own delegated Container Instances subnet resource ID."
  type        = string
  default     = null

  validation {
    condition     = var.existing_aci_generator_subnet_id == null || can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/virtualNetworks/[^/]+/subnets/[^/]+$", var.existing_aci_generator_subnet_id))
    error_message = "existing_aci_generator_subnet_id must be null or a full subnet resource ID (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/virtualNetworks/.../subnets/...), with the segment names spelled in exactly that case."
  }
}

variable "existing_private_dns_zone_ids" {
  description = "Map of centrally managed Private DNS zone IDs to reuse instead of creating zones. Recognized keys: postgres, redis, blob, file, keyvault (or vault), acr, eventhubs, aks (the private-cluster API server zone). A Terraform-managed VNet is linked to the zones in use; if a link already exists or a zone is in another subscription, set existing_private_dns_zone_vnet_links_enabled=false. A bring-your-own VNet must already resolve them."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for k, v in var.existing_private_dns_zone_ids :
      contains(["postgres", "redis", "blob", "file", "keyvault", "vault", "acr", "eventhubs", "aks"], k) && can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/privateDnsZones/[^/]+$", v))
      ]) && !(
      contains(keys(var.existing_private_dns_zone_ids), "keyvault") &&
      contains(keys(var.existing_private_dns_zone_ids), "vault") &&
      lookup(var.existing_private_dns_zone_ids, "keyvault", "") != lookup(var.existing_private_dns_zone_ids, "vault", "")
    )
    error_message = "existing_private_dns_zone_ids keys must be one of postgres, redis, blob, file, keyvault, vault, acr, eventhubs, aks with full private DNS zone resource IDs as values (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/privateDnsZones/..., segment names in exactly that case), and keyvault/vault must not conflict."
  }

  validation {
    condition     = !contains(keys(var.existing_private_dns_zone_ids), "aks") || can(regex("privateDnsZones/(?i:([a-z0-9-]{1,32}\\.)?privatelink\\.[a-z0-9]+\\.azmk8s\\.io)$", var.existing_private_dns_zone_ids["aks"]))
    error_message = "existing_private_dns_zone_ids[\"aks\"] must be a zone named privatelink.<region>.azmk8s.io or <subzone>.privatelink.<region>.azmk8s.io (subzone up to 32 characters)."
  }
}

variable "existing_private_dns_zone_vnet_links_enabled" {
  description = "Link the Terraform-managed VNet to the zones in existing_private_dns_zone_ids, in each zone's own resource group. Applies to all supplied zones or none. Set false when the links are managed centrally, or when a zone is in another subscription (Terraform cannot create a link there); the zone owner must then link the vnet_id output. Upgrade note: Azure allows one link per zone and VNet, so if you linked the VNet by hand for an earlier version, the apply fails on the existing link: set false, or import it into azurerm_private_dns_zone_virtual_network_link.existing_zones[\"<key>\"] (a link with another name is then replaced). No effect with existing_vnet_id."
  type        = bool
  default     = true
  nullable    = false
}

variable "private_dns_vnet_link_ids" {
  description = "Additional hub or DNS-resolver VNet resource IDs (static map keys -> VNet IDs) to link to Private DNS zones that this module creates. Zones supplied in existing_private_dns_zone_ids are never linked to these VNets."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for k, v in var.private_dns_vnet_link_ids :
      can(regex("^[a-zA-Z0-9](?:[a-zA-Z0-9_.-]{0,38}[a-zA-Z0-9_])?$", k)) && can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/virtualNetworks/[^/]+$", v))
    ])
    error_message = "private_dns_vnet_link_ids keys must be 1-40 Azure-safe characters ([a-zA-Z0-9_.-], starting alphanumeric, ending alphanumeric or underscore) and values must be full VNet resource IDs (/subscriptions/.../resourceGroups/.../providers/Microsoft.Network/virtualNetworks/..., segment names in exactly that case)."
  }
}

variable "manage_nsgs" {
  description = "Manage NSGs on Terraform-created AKS and Private Endpoints subnets. Null enables NSGs automatically for network_mode=\"private\" on managed subnets when aks_outbound_type is userDefinedRouting or none, and keeps them disabled on default loadBalancer clusters (preserving existing ingress) and BYO VNets."
  type        = bool
  default     = null
}

variable "inbound_source_cidrs" {
  description = "Customer NGINX / load balancer source CIDRs (CIDRs only; service tags like \"Internet\" are rejected by Azure source_address_prefixes) allowed to reach AKS node subnets on inbound_destination_ports. Setting it also denies other VNet, peered, and on-premises sources (see inbound_deny_unlisted_vnet_sources). Required when manage_nsgs is active and managed NGINX uses a public load balancer. Has no effect (Terraform warns) when this module does not manage the node NSGs: on default loadBalancer clusters unless manage_nsgs=true, and always on a bring-your-own VNet or in public mode."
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

variable "inbound_deny_unlisted_vnet_sources" {
  description = "Add an inbound deny (priority 4000, source VirtualNetwork) to the managed node NSGs, below allows for load balancer probes, AKS nodes, the pod CIDR, inbound_source_cidrs, and in-VNet Container Apps/Instances generators. Without it Azure's default AllowVnetInBound admits every VNet, peered, and on-premises source. Null enables it when inbound_source_cidrs is set. It also blocks SSH and any other port to nodes from unlisted sources. Works only on NSGs this module manages; true is rejected on default loadBalancer clusters without manage_nsgs=true, on a bring-your-own VNet, and in public mode."
  type        = bool
  default     = null
}

variable "inbound_allow_generator_subnet" {
  description = "When true (default for externalTrafficPolicy: Cluster safety), also apply inbound_source_cidrs/inbound_destination_ports to the aks-generators subnet NSG. Set false only when loadgen is excluded from external Load Balancers or externalTrafficPolicy: Local is used; otherwise client connections balanced to generator nodes are dropped."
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
  description = "Optional extra source CIDRs (operator/CI jumpboxes) allowed inbound to the shared Private Endpoints subnet when manage_nsgs is active, for example a controller outside the cluster or a firewall that SNATs. Opens the ports of the endpoints this deployment creates: 443, PostgreSQL 5432, Redis 10000 (Azure Managed Redis) or 6380 (legacy), Azure Files 445 when azure_files_private_endpoint_enabled, and Event Hubs 5671/9093 when eventhubs_enabled."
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
