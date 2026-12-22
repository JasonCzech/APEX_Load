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
      dns_zone_ids = []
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

  identity {
    type = "SystemAssigned"
  }

  network_profile {
    network_plugin      = "azure"
    network_plugin_mode = "overlay"
    # Network policy enforcement for deployments/k8s/aks/network-policy.yaml.
    network_policy     = "cilium"
    network_data_plane = "cilium"
    outbound_type      = var.aks_outbound_type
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

  dynamic "bootstrap_profile" {
    for_each = var.aks_bootstrap_artifact_source == "Cache" ? [1] : []
    content {
      artifact_source       = "Cache"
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
    azurerm_private_dns_zone_virtual_network_link.acr,
    azurerm_private_dns_zone_virtual_network_link.hub_links,
  ]

  lifecycle {
    precondition {
      condition     = !local.private_network_enabled || !local.byo_vnet || var.existing_aks_system_subnet_id != null
      error_message = "existing_aks_system_subnet_id is required when existing_vnet_id is set and AKS is enabled in private mode."
    }
    precondition {
      condition     = !var.aks_private_cluster_enabled || contains(["System", "None"], local.effective_aks_private_dns_zone_id)
      error_message = "Custom AKS private_dns_zone_id requires a UserAssigned cluster identity with Private DNS Zone Contributor; SystemAssigned identity supports only case-sensitive \"System\" or \"None\"."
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
      condition     = var.aks_outbound_type != "none" || (local.private_network_enabled && var.aks_private_cluster_enabled && var.aks_bootstrap_artifact_source == "Cache" && !var.aks_web_app_routing_enabled && local.effective_acr_pe_enabled)
      error_message = "aks_outbound_type=\"none\" requires network_mode=\"private\", aks_private_cluster_enabled=true, aks_bootstrap_artifact_source=\"Cache\", aks_web_app_routing_enabled=false, and acr_private_endpoint_enabled=true."
    }
    precondition {
      condition     = var.aks_bootstrap_artifact_source != "Cache" || var.aks_bootstrap_container_registry_id != null
      error_message = "aks_bootstrap_artifact_source=\"Cache\" requires aks_bootstrap_container_registry_id pointing to a pre-configured ACR with MCR/MAR cache rules, a Private Endpoint, and anonymous pull enabled (or editing aks.tf to switch from SystemAssigned to a pre-assigned UserAssigned kubelet identity with AcrPull)."
    }
    precondition {
      condition     = !(local.manage_nsgs && (local.create_aks_system_subnet || local.create_aks_generator_subnet) && var.aks_web_app_routing_enabled && length(var.inbound_source_cidrs) == 0)
      error_message = "inbound_source_cidrs must be set when manage_nsgs is active on managed AKS subnets and aks_web_app_routing_enabled=true so external Load Balancer traffic is not dropped by default NSG deny rules."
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
