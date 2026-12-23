resource "azurerm_kubernetes_cluster" "main" {
  count               = local.aks_enabled ? 1 : 0
  name                = "${local.name}-aks"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  dns_prefix          = local.name
  kubernetes_version  = var.kubernetes_version
  sku_tier            = "Standard"
  tags                = local.tags

  # Workload identity: pods exchange federated service-account tokens for
  # Entra ID tokens (Key Vault, Blob Storage) — no secrets in the cluster.
  oidc_issuer_enabled               = true
  workload_identity_enabled         = true
  local_account_disabled            = var.aks_local_account_disabled
  role_based_access_control_enabled = true
  automatic_upgrade_channel         = var.aks_auto_upgrade_channel
  node_os_upgrade_channel           = var.aks_node_os_upgrade_channel
  private_cluster_enabled           = var.aks_private_cluster_enabled
  private_dns_zone_id               = local.effective_aks_private_dns_zone_id

  private_cluster_public_fqdn_enabled = var.aks_private_cluster_public_fqdn_enabled

  azure_active_directory_role_based_access_control {
    azure_rbac_enabled     = true
    admin_group_object_ids = var.aks_admin_group_object_ids
  }

  # Managed KEDA add-on drives the generator ScaledObject
  # (deployments/k8s/aks/generator-keda-scaledobject.yaml).
  workload_autoscaler_profile {
    keda_enabled = true
  }

  # Managed NGINX ingress (Web Application Routing) backs the controller
  # Ingress class webapprouting.kubernetes.azure.com. Disable when using
  # customer-managed NGINX in kube-system or an external NGINX appliance.
  dynamic "web_app_routing" {
    for_each = var.aks_web_app_routing_enabled ? [1] : []
    content {
      dns_zone_ids             = []
      default_nginx_controller = local.aks_web_app_routing_nginx_controller
    }
  }

  default_node_pool {
    name                 = "system"
    node_count           = var.system_node_count
    vm_size              = var.system_node_vm_size
    auto_scaling_enabled = false
    vnet_subnet_id       = local.private_network_enabled ? local.aks_system_subnet_id : null
    zones                = var.availability_zones
    upgrade_settings {
      max_surge = "33%"
    }
  }

  # Control-plane identity: see "AKS control-plane identity" in identity.tf.
  identity {
    type         = local.aks_control_plane_identity_type
    identity_ids = local.aks_control_plane_user_assigned ? [local.aks_control_plane_identity_id] : null
  }

  # Absent unless a customer bootstrap registry is used, so other clusters keep
  # the kubelet identity AKS creates. Setting it on an existing cluster replaces it.
  dynamic "kubelet_identity" {
    for_each = local.aks_kubelet_identity_enabled ? [local.aks_kubelet_identity] : []
    content {
      user_assigned_identity_id = kubelet_identity.value.id
      client_id                 = kubelet_identity.value.client_id
      object_id                 = kubelet_identity.value.principal_id
    }
  }

  network_profile {
    network_plugin      = "azure"
    network_plugin_mode = "overlay"
    # Network policy enforcement for deployments/k8s/aks/network-policy.yaml.
    network_policy     = "cilium"
    network_data_plane = "cilium"
    outbound_type      = var.aks_outbound_type
    pod_cidr           = var.aks_pod_cidr
  }

  dynamic "http_proxy_config" {
    for_each = var.aks_http_proxy_config != null ? [var.aks_http_proxy_config] : []
    content {
      http_proxy  = try(trimspace(http_proxy_config.value.http_proxy), "") != "" ? trimspace(http_proxy_config.value.http_proxy) : null
      https_proxy = try(trimspace(http_proxy_config.value.https_proxy), "") != "" ? trimspace(http_proxy_config.value.https_proxy) : null
      no_proxy    = http_proxy_config.value.no_proxy
      trusted_ca  = local.aks_http_proxy_trusted_ca_b64
    }
  }

  # The provider ignores a removed block, so leaving Cache needs an explicit Direct.
  dynamic "bootstrap_profile" {
    for_each = var.aks_bootstrap_artifact_source != null ? [var.aks_bootstrap_artifact_source] : []
    content {
      artifact_source       = bootstrap_profile.value
      container_registry_id = local.effective_aks_bootstrap_registry_id
    }
  }

  dynamic "api_server_access_profile" {
    for_each = !var.aks_private_cluster_enabled && length(var.authorized_ip_ranges) > 0 ? [1] : []
    content {
      authorized_ip_ranges = var.authorized_ip_ranges
    }
  }

  depends_on = [
    azurerm_subnet_route_table_association.aks_system,
    azurerm_subnet_route_table_association.aks_generators,
    azurerm_subnet_network_security_group_association.aks_system,
    azurerm_subnet_network_security_group_association.aks_generators,
    azurerm_private_endpoint.acr,
    azurerm_private_endpoint.bootstrap_registry,
    azurerm_private_dns_zone_virtual_network_link.acr,
    azurerm_private_dns_zone_virtual_network_link.hub_links,
    azurerm_private_dns_zone_virtual_network_link.existing_zones,
    # Nodes need the route to the hub firewall while they bootstrap, and the
    # control-plane identity needs its roles before the cluster uses the network.
    azurerm_virtual_network_peering.spoke_to_hub,
    azurerm_virtual_network_peering.hub_to_spoke,
    azurerm_role_assignment.aks_control_plane,
    azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull,
  ]

  lifecycle {
    # AKS adds its own entries (pod/service CIDRs, API server, 168.63.129.16) to
    # no_proxy, which would otherwise show as a change on every plan. Changing
    # no_proxy on an existing cluster therefore needs `az aks update`.
    ignore_changes = [http_proxy_config[0].no_proxy]

    precondition {
      condition     = !local.private_network_enabled || !local.byo_vnet || var.existing_aks_system_subnet_id != null
      error_message = "existing_aks_system_subnet_id is required when existing_vnet_id is set and AKS is enabled in private mode."
    }
    precondition {
      condition     = !local.aks_private_dns_zone_is_custom || local.aks_control_plane_user_assigned
      error_message = "A custom AKS private DNS zone (aks_private_dns_zone_id or existing_private_dns_zone_ids[\"aks\"]) requires a user-assigned control-plane identity; leave aks_control_plane_identity_type null or set it to \"UserAssigned\"."
    }
    precondition {
      condition     = local.effective_aks_private_dns_zone_id != "None" || var.aks_private_cluster_public_fqdn_enabled
      error_message = "aks_private_dns_zone_id=\"None\" requires aks_private_cluster_public_fqdn_enabled=true; AKS does not support a private cluster with neither a private DNS zone nor a public FQDN."
    }
    precondition {
      condition     = var.aks_private_cluster_enabled || (var.aks_private_dns_zone_id == null && !var.aks_private_cluster_public_fqdn_enabled)
      error_message = "aks_private_dns_zone_id and aks_private_cluster_public_fqdn_enabled apply only when aks_private_cluster_enabled=true."
    }
    precondition {
      condition     = !(var.existing_aks_control_plane_identity_id != null && var.aks_control_plane_identity_type == "SystemAssigned")
      error_message = "existing_aks_control_plane_identity_id cannot be combined with aks_control_plane_identity_type=\"SystemAssigned\"."
    }
    precondition {
      condition     = !local.aks_kubelet_identity_enabled || local.aks_control_plane_user_assigned
      error_message = "A pre-created kubelet identity (the default with aks_bootstrap_container_registry_id) requires a user-assigned control-plane identity: leave aks_control_plane_identity_type null. An existing cluster can keep its identities with aks_bootstrap_kubelet_identity_enabled=false."
    }
    # The provider leaves the cluster on Cache when bootstrap_profile is removed, while
    # this module would delete the pull role, endpoint and zone that Cache needs.
    precondition {
      condition     = var.aks_bootstrap_artifact_source != null || (var.aks_bootstrap_container_registry_id == null && !local.aks_kubelet_identity_enabled)
      error_message = "Set aks_bootstrap_artifact_source explicitly when aks_bootstrap_container_registry_id or a pre-created kubelet identity (aks_bootstrap_kubelet_identity_enabled=true or existing_aks_kubelet_identity) is set: \"Cache\" to use the registry, or \"Direct\" to use MCR or to leave Cache. Null would leave an existing cluster on Cache but delete what Cache needs."
    }
    precondition {
      condition     = var.aks_bootstrap_kubelet_identity_enabled != false || var.existing_aks_kubelet_identity == null
      error_message = "existing_aks_kubelet_identity cannot be combined with aks_bootstrap_kubelet_identity_enabled=false."
    }
    precondition {
      condition = !anytrue([
        for pair in setproduct(values(var.aks_load_balancer_subnet_ids), local.aks_node_subnet_id_suffixes) :
        endswith(lower(pair[0]), lower(pair[1]))
      ])
      error_message = "aks_load_balancer_subnet_ids must not list the AKS system or generator subnet: they already get the same role, and Azure rejects a second identical assignment. List only separate load balancer subnets."
    }
    precondition {
      condition     = length(local.aks_pod_cidr_conflicts) == 0
      error_message = "aks_pod_cidr overlaps ${join(", ", local.aks_pod_cidr_conflicts)}. It must not overlap vnet_address_space or the AKS service CIDR (10.0.0.0/16, which this module leaves at the AKS default)."
    }
    # The spoke half alone leaves the peering in state Initiated, with no traffic.
    precondition {
      condition     = !local.create_egress_route_table || local.egress_firewall_in_vnet || (var.hub_vnet_id != null && var.hub_peering_create_reverse) || var.egress_firewall_connectivity_confirmed
      error_message = "egress_firewall_private_ip is outside vnet_address_space, and nodes need a working path to it while they bootstrap. Either set hub_vnet_id with hub_peering_create_reverse=true, or do it in two steps: (1) terraform apply -target=azurerm_virtual_network.main, then have the hub owner peer the hub to that VNet (output vnet_id), allowing gateway transit if you set hub_peering_use_remote_gateways; (2) set egress_firewall_connectivity_confirmed=true, keep hub_vnet_id so Terraform adds the spoke half, and run the full apply. Without hub_vnet_id, egress_firewall_connectivity_confirmed=true states that you provide the whole path yourself."
    }
    precondition {
      condition     = !(contains(["loadBalancer", "none"], var.aks_outbound_type) && var.egress_firewall_private_ip != null)
      error_message = "egress_firewall_private_ip must be null unless aks_outbound_type=\"userDefinedRouting\" (avoids asymmetric routing on loadBalancer and dead UDRs on none)."
    }
    precondition {
      condition     = var.aks_outbound_type != "userDefinedRouting" || (local.private_network_enabled && (var.egress_firewall_private_ip != null || var.existing_aks_system_subnet_id != null))
      error_message = "aks_outbound_type=\"userDefinedRouting\" requires network_mode=\"private\" and either egress_firewall_private_ip (for managed subnets) or existing_aks_system_subnet_id (for BYO subnets)."
    }
    precondition {
      condition     = var.aks_outbound_type != "none" || (local.private_network_enabled && var.aks_private_cluster_enabled && var.aks_bootstrap_artifact_source == "Cache" && !var.aks_web_app_routing_enabled)
      error_message = "aks_outbound_type=\"none\" requires network_mode=\"private\", aks_private_cluster_enabled=true, aks_bootstrap_artifact_source=\"Cache\", and aks_web_app_routing_enabled=false."
    }
    precondition {
      condition     = var.aks_outbound_type != "none" || local.aks_managed_bootstrap_registry || local.effective_acr_pe_enabled
      error_message = "aks_outbound_type=\"none\" with aks_bootstrap_container_registry_id requires acr_private_endpoint_enabled=true, because nodes have no other path to the APEX Load registry."
    }
    precondition {
      condition     = var.aks_outbound_type != "none" || contains(["NodeImage", "None"], var.aks_node_os_upgrade_channel)
      error_message = "aks_outbound_type=\"none\" supports only aks_node_os_upgrade_channel \"NodeImage\" or \"None\"; the other channels download packages that an isolated node cannot reach."
    }
    precondition {
      condition     = !(local.aks_managed_bootstrap_registry && local.effective_acr_pe_enabled)
      error_message = "aks_bootstrap_artifact_source=\"Cache\" without aks_bootstrap_container_registry_id uses an AKS-managed registry with its own privatelink.azurecr.io zone, and a VNet cannot be linked to two zones of that name. Set acr_private_endpoint_enabled=false (and pull APEX Load images from a registry the nodes can reach), or supply aks_bootstrap_container_registry_id."
    }
    precondition {
      condition     = local.effective_aks_bootstrap_registry_id == null || local.create_bootstrap_registry_pe || !local.effective_acr_pe_enabled || lookup(var.existing_private_dns_zone_ids, "acr", null) != null
      error_message = "The Terraform-created privatelink.azurecr.io zone would not contain the bootstrap registry's records. Leave aks_bootstrap_registry_private_endpoint_enabled null (or true) so a private endpoint is created for it, or pass the zone that already holds its records as existing_private_dns_zone_ids[\"acr\"]."
    }
    precondition {
      condition = !(
        local.manage_nsgs && (local.create_aks_system_subnet || local.create_aks_generator_subnet) &&
        local.aks_web_app_routing_nginx_controller != "None" && length(var.inbound_source_cidrs) == 0 &&
        (local.aks_web_app_routing_nginx_controller != "Internal" || local.inbound_deny_unlisted_vnet_sources)
      )
      error_message = "No client could reach managed NGINX: the managed node NSGs admit nothing from the internet by default, and with inbound_deny_unlisted_vnet_sources=true nothing from the VNet either. Set inbound_source_cidrs to the client CIDRs, or use aks_web_app_routing_default_nginx_controller=\"Internal\" without the deny rule, or disable aks_web_app_routing_enabled."
    }
  }
}

# Dedicated autoscaling pool for load generators. The taint + label pair
# matches the nodeSelector/toleration in generator-statefulset.yaml, so load
# generation never competes with the controller or system pods.
resource "azurerm_kubernetes_cluster_node_pool" "generators" {
  count                 = var.generator_compute == "aks" ? 1 : 0
  name                  = "loadgen"
  kubernetes_cluster_id = azurerm_kubernetes_cluster.main[0].id
  vm_size               = var.generator_node_vm_size
  auto_scaling_enabled  = true
  min_count             = var.generator_node_min_count
  max_count             = var.generator_node_max_count
  vnet_subnet_id        = local.private_network_enabled ? local.aks_generator_subnet_id : null
  mode                  = "User"
  tags                  = local.tags

  node_labels = {
    "apexload.io/node-pool" = "generators"
  }
  zones = var.availability_zones
  node_taints = [
    "apexload.io/dedicated=generators:NoSchedule",
  ]

  lifecycle {
    precondition {
      condition     = !local.private_network_enabled || !local.byo_vnet || var.existing_aks_generator_subnet_id != null
      error_message = "existing_aks_generator_subnet_id is required when existing_vnet_id is set and generator_compute=\"aks\" in private mode."
    }
    precondition {
      condition     = local.generator_vm_capacity != null
      error_message = "generator_node_vm_size must be one of the VM sizes in local.generator_vm_capacity_by_size so KEDA/node capacity can be validated."
    }
    precondition {
      condition     = local.generator_schedulable_pods >= var.generator_keda_max_replicas
      error_message = "generator node pool capacity is below the KEDA ceiling. Increase generator_node_max_count or VM size, lower generator_keda_max_replicas, or adjust generator pod request/reservation inputs."
    }
  }
}

resource "azurerm_role_assignment" "current_user_aks_cluster_admin" {
  count                = local.aks_enabled && var.aks_grant_current_user_cluster_admin ? 1 : 0
  scope                = azurerm_kubernetes_cluster.main[0].id
  role_definition_name = "Azure Kubernetes Service RBAC Cluster Admin"
  principal_id         = data.azurerm_client_config.current.object_id
}

moved {
  from = azurerm_kubernetes_cluster.main
  to   = azurerm_kubernetes_cluster.main[0]
}

moved {
  from = azurerm_kubernetes_cluster_node_pool.generators
  to   = azurerm_kubernetes_cluster_node_pool.generators[0]
}
