# The original `apexload` identity resource is retained as the controller
# identity so existing Terraform state does not need a resource move. Generators
# get a separate identity with Key Vault-only access by default.
resource "azurerm_user_assigned_identity" "apexload" {
  name                = "${local.name}-controller-workload"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  tags                = local.tags
}

resource "azurerm_user_assigned_identity" "generator" {
  name                = "${local.name}-generator-workload"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  tags                = local.tags
}

resource "azurerm_user_assigned_identity" "keda_scaler" {
  name                = "${local.name}-keda-scaler-workload"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  tags                = local.tags
}

resource "azurerm_federated_identity_credential" "controller" {
  count               = var.controller_compute == "aks" ? 1 : 0
  name                = "${local.name}-controller"
  resource_group_name = azurerm_resource_group.main.name
  parent_id           = azurerm_user_assigned_identity.apexload.id
  audience            = ["api://AzureADTokenExchange"]
  issuer              = azurerm_kubernetes_cluster.main[0].oidc_issuer_url
  subject             = "system:serviceaccount:${local.k8s_namespace}:${local.controller_service_account}"
}

resource "azurerm_federated_identity_credential" "generator" {
  count               = var.generator_compute == "aks" ? 1 : 0
  name                = "${local.name}-generator"
  resource_group_name = azurerm_resource_group.main.name
  parent_id           = azurerm_user_assigned_identity.generator.id
  audience            = ["api://AzureADTokenExchange"]
  issuer              = azurerm_kubernetes_cluster.main[0].oidc_issuer_url
  subject             = "system:serviceaccount:${local.k8s_namespace}:${local.generator_service_account}"
}

resource "azurerm_federated_identity_credential" "keda_scaler" {
  count               = var.generator_compute == "aks" ? 1 : 0
  name                = "${local.name}-keda-scaler"
  resource_group_name = azurerm_resource_group.main.name
  parent_id           = azurerm_user_assigned_identity.keda_scaler.id
  audience            = ["api://AzureADTokenExchange"]
  issuer              = azurerm_kubernetes_cluster.main[0].oidc_issuer_url
  subject             = "system:serviceaccount:${local.keda_operator_namespace}:${local.keda_operator_service_account}"
}

# Run-evidence archives: read/write blobs in the archives container.
resource "azurerm_role_assignment" "workload_blob" {
  scope                = azurerm_storage_account.main.id
  role_definition_name = "Storage Blob Data Contributor"
  principal_id         = azurerm_user_assigned_identity.apexload.principal_id
}

# Project Secrets: the controller creates and rotates governed values while
# generators retain read-only access for legacy direct Key Vault resolution.
resource "azurerm_role_assignment" "workload_keyvault" {
  scope                = azurerm_key_vault.main.id
  role_definition_name = "Key Vault Secrets Officer"
  principal_id         = azurerm_user_assigned_identity.apexload.principal_id
}

resource "azurerm_role_assignment" "generator_keyvault" {
  scope                = azurerm_key_vault.main.id
  role_definition_name = "Key Vault Secrets User"
  principal_id         = azurerm_user_assigned_identity.generator.principal_id
}

resource "azurerm_role_assignment" "keda_monitoring_reader" {
  count                = var.generator_compute == "aks" ? 1 : 0
  scope                = azurerm_resource_group.main.id
  role_definition_name = "Monitoring Reader"
  principal_id         = azurerm_user_assigned_identity.keda_scaler.principal_id
}

# --- AKS control-plane identity ----------------------------------------------
# Internal load balancers, the customer route table and customer private DNS
# zones all live outside the node resource group, where the cluster identity has
# no rights by default. The customer-network modes therefore use a user-assigned
# identity whose roles exist before the cluster does. Default clusters keep the
# system-assigned identity and get no extra role assignments.
locals {
  aks_customer_network_mode = local.aks_enabled && (
    var.aks_outbound_type != "loadBalancer" ||
    (local.private_network_enabled && local.byo_vnet) ||
    var.aks_private_cluster_enabled
  )

  # Microsoft's procedure for a customer bootstrap registry: nodes pull from it
  # with a kubelet identity that already holds the pull role when they start.
  # AKS cannot take a kubelet identity away again, so an explicit true or a
  # supplied identity keeps it (and its roles) after the registry is gone.
  aks_kubelet_identity_enabled = local.aks_enabled && coalesce(
    var.aks_bootstrap_kubelet_identity_enabled,
    local.effective_aks_bootstrap_registry_id != null || var.existing_aks_kubelet_identity != null
  )
  create_aks_kubelet_identity = local.aks_kubelet_identity_enabled && var.existing_aks_kubelet_identity == null
  aks_kubelet_identity = !local.aks_kubelet_identity_enabled ? null : (
    var.existing_aks_kubelet_identity != null ? var.existing_aks_kubelet_identity : {
      id           = azurerm_user_assigned_identity.aks_kubelet[0].id
      client_id    = azurerm_user_assigned_identity.aks_kubelet[0].client_id
      principal_id = azurerm_user_assigned_identity.aks_kubelet[0].principal_id
    }
  )
  aks_manage_bootstrap_registry_pull = local.aks_enabled && local.effective_aks_bootstrap_registry_id != null && var.aks_manage_network_role_assignments != false

  aks_control_plane_identity_type = var.existing_aks_control_plane_identity_id != null ? "UserAssigned" : coalesce(
    var.aks_control_plane_identity_type,
    local.aks_customer_network_mode || local.aks_kubelet_identity_enabled ? "UserAssigned" : "SystemAssigned"
  )
  aks_control_plane_user_assigned = local.aks_control_plane_identity_type == "UserAssigned"
  create_aks_control_plane_identity = (
    local.aks_enabled && local.aks_control_plane_user_assigned && var.existing_aks_control_plane_identity_id == null
  )
  aks_control_plane_identity_id = var.existing_aks_control_plane_identity_id != null ? var.existing_aks_control_plane_identity_id : try(azurerm_user_assigned_identity.aks_control_plane[0].id, null)
  # Null for a system-assigned identity. Kept free of references to the cluster so
  # the required-grants output is available before the cluster exists.
  aks_control_plane_user_assigned_principal_id = !local.aks_control_plane_user_assigned ? null : (
    local.create_aks_control_plane_identity ? azurerm_user_assigned_identity.aks_control_plane[0].principal_id : var.existing_aks_control_plane_identity_principal_id
  )

  aks_manage_network_role_assignments = local.aks_enabled && coalesce(
    var.aks_manage_network_role_assignments,
    local.aks_customer_network_mode || local.aks_control_plane_user_assigned ||
    # Both of these ask for an internal load balancer, which needs the roles.
    local.aks_web_app_routing_nginx_controller == "Internal" || length(var.aks_load_balancer_subnet_ids) > 0
  )

  # Every role the control-plane identity needs on network resources outside the
  # node resource group. AKS links its private DNS zone to the cluster VNet
  # itself, which needs rights on the VNet and not only on the subnets.
  aks_control_plane_role_scopes = merge(
    local.private_network_enabled && local.aks_enabled ? {
      aks-system = { scope = local.aks_system_subnet_id, role = "Network Contributor" }
    } : {},
    local.private_network_enabled && var.generator_compute == "aks" ? {
      aks-generators = { scope = local.aks_generator_subnet_id, role = "Network Contributor" }
    } : {},
    local.private_network_enabled && local.aks_enabled ? {
      for key, id in var.aks_load_balancer_subnet_ids : "load-balancer-subnet:${key}" => { scope = id, role = "Network Contributor" }
    } : {},
    local.private_network_enabled && local.aks_enabled && var.aks_private_cluster_enabled && local.effective_aks_private_dns_zone_id != "None" ? {
      vnet = { scope = local.vnet_id, role = "Network Contributor" }
    } : {},
    local.create_egress_route_table ? {
      egress-route-table = { scope = azurerm_route_table.aks_egress[0].id, role = "Network Contributor" }
    } : {},
    local.private_network_enabled && local.aks_enabled ? {
      for key, id in var.existing_aks_route_table_ids : "existing-route-table:${key}" => { scope = id, role = "Network Contributor" }
    } : {},
    local.aks_enabled && local.aks_private_dns_zone_is_custom ? {
      aks-private-dns-zone = { scope = local.effective_aks_private_dns_zone_id, role = "Private DNS Zone Contributor" }
    } : {},
    local.aks_kubelet_identity_enabled ? {
      kubelet-identity = { scope = local.aks_kubelet_identity.id, role = "Managed Identity Operator" }
    } : {},
  )
}

# A warning, because Terraform cannot see whether the owner has granted the roles.
check "bootstrap_registry_roles_granted_before_cluster" {
  assert {
    condition     = !(local.aks_kubelet_identity_enabled || local.effective_aks_bootstrap_registry_id != null) || var.aks_manage_network_role_assignments != false || !(local.create_aks_control_plane_identity || local.create_aks_kubelet_identity)
    error_message = "aks_manage_network_role_assignments=false with a customer bootstrap registry or a pre-created kubelet identity: the identities this module creates need their roles before the cluster is created, so one apply cannot do it. Follow the two-step procedure in the description of aks_manage_network_role_assignments, or supply pre-granted existing_aks_control_plane_identity_id and existing_aks_kubelet_identity. Ignore this warning once the roles in the aks_control_plane_required_role_assignments output are granted."
  }
}

resource "azurerm_user_assigned_identity" "aks_control_plane" {
  count               = local.create_aks_control_plane_identity ? 1 : 0
  name                = "${local.name}-aks-control-plane"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  tags                = local.tags
}

resource "azurerm_user_assigned_identity" "aks_kubelet" {
  count               = local.create_aks_kubelet_identity ? 1 : 0
  name                = "${local.name}-aks-kubelet"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  tags                = local.tags
}

# skip_service_principal_aad_check matters only at creation. The provider cannot read
# it back or update it, so without ignore_changes every plan after an import would
# show an update that fails.

# The cluster depends on this: nodes pull from the registry while they bootstrap.
resource "azurerm_role_assignment" "aks_kubelet_bootstrap_registry_pull" {
  count                            = local.aks_manage_bootstrap_registry_pull && local.aks_kubelet_identity_enabled ? 1 : 0
  scope                            = local.effective_aks_bootstrap_registry_id
  role_definition_name             = var.aks_bootstrap_registry_pull_role
  principal_id                     = local.aks_kubelet_identity.principal_id
  skip_service_principal_aad_check = true

  lifecycle {
    ignore_changes = [skip_service_principal_aad_check]
  }
}

# aks_bootstrap_kubelet_identity_enabled=false: an existing cluster keeps the
# kubelet identity AKS made for it. That identity is an attribute of the cluster, so
# this role cannot be ordered before the bootstrap_profile update; the variable's
# description tells users to grant it by hand first.
resource "azurerm_role_assignment" "aks_managed_kubelet_bootstrap_registry_pull" {
  count                = local.aks_manage_bootstrap_registry_pull && !local.aks_kubelet_identity_enabled ? 1 : 0
  scope                = local.effective_aks_bootstrap_registry_id
  role_definition_name = var.aks_bootstrap_registry_pull_role
  # AKS always reports this identity; the fallback only keeps the role plannable in
  # the mocked tests, and Azure rejects it as a principal ID.
  principal_id                     = try(azurerm_kubernetes_cluster.main[0].kubelet_identity[0].object_id, "aks-reported-no-kubelet-identity")
  skip_service_principal_aad_check = true

  lifecycle {
    ignore_changes = [skip_service_principal_aad_check]
  }
}

# User-assigned identity: the cluster depends on these, so they exist first.
resource "azurerm_role_assignment" "aks_control_plane" {
  for_each                         = local.aks_manage_network_role_assignments && local.aks_control_plane_user_assigned ? local.aks_control_plane_role_scopes : {}
  scope                            = each.value.scope
  role_definition_name             = each.value.role
  principal_id                     = local.aks_control_plane_user_assigned_principal_id
  skip_service_principal_aad_check = true

  lifecycle {
    ignore_changes = [skip_service_principal_aad_check]
  }
}

# System-assigned identity: its principal exists only once the cluster does.
resource "azurerm_role_assignment" "aks_control_plane_system_assigned" {
  for_each                         = local.aks_manage_network_role_assignments && !local.aks_control_plane_user_assigned ? local.aks_control_plane_role_scopes : {}
  scope                            = each.value.scope
  role_definition_name             = each.value.role
  principal_id                     = azurerm_kubernetes_cluster.main[0].identity[0].principal_id
  skip_service_principal_aad_check = true

  lifecycle {
    ignore_changes = [skip_service_principal_aad_check]
  }
}

moved {
  from = azurerm_federated_identity_credential.controller
  to   = azurerm_federated_identity_credential.controller[0]
}

moved {
  from = azurerm_federated_identity_credential.generator
  to   = azurerm_federated_identity_credential.generator[0]
}

moved {
  from = azurerm_federated_identity_credential.keda_scaler
  to   = azurerm_federated_identity_credential.keda_scaler[0]
}

moved {
  from = azurerm_role_assignment.keda_monitoring_reader
  to   = azurerm_role_assignment.keda_monitoring_reader[0]
}
