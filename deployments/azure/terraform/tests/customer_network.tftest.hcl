mock_provider "azurerm" {
  mock_data "azurerm_client_config" {
    defaults = {
      client_id       = "00000000-0000-0000-0000-000000000001"
      object_id       = "00000000-0000-0000-0000-000000000002"
      subscription_id = "00000000-0000-0000-0000-000000000003"
      tenant_id       = "00000000-0000-0000-0000-000000000004"
    }
  }

  mock_resource "azurerm_managed_redis" {
    defaults = {
      hostname = "mock.redis.azure.net"
      default_database = [{
        port               = 10000
        primary_access_key = "mock-key"
      }]
    }
  }

}

mock_provider "random" {
  mock_resource "random_string" {
    defaults = {
      result = "abcdef"
    }
  }
}

variables {
  controller_image        = "example.invalid/apexload/controller@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  generator_image         = "example.invalid/apexload/generator@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
  controller_public_url   = "https://apexload.example.invalid"
  generator_gateway_token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
}

# IDs that Azure assigns are fixed at plan time so runs can assert which subnet,
# route table, zone or principal each resource really points at.
override_resource {
  target          = azurerm_virtual_network.main
  override_during = plan
  values = {
    id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet"
  }
}

override_resource {
  target          = azurerm_subnet.aks_system
  override_during = plan
  values = {
    id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/aks-system"
  }
}

override_resource {
  target          = azurerm_subnet.aks_generators
  override_during = plan
  values = {
    id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/aks-generators"
  }
}

override_resource {
  target          = azurerm_subnet.private_endpoints
  override_during = plan
  values = {
    id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/private-endpoints"
  }
}

override_resource {
  target          = azurerm_route_table.aks_egress
  override_during = plan
  values = {
    id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/routeTables/apexload-prod-aks-egress-rt"
  }
}

override_resource {
  target          = azurerm_private_dns_zone.acr
  override_during = plan
  values = {
    id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/privateDnsZones/privatelink.azurecr.io"
  }
}

override_resource {
  target          = azurerm_user_assigned_identity.aks_control_plane
  override_during = plan
  values = {
    id           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-control-plane"
    principal_id = "00000000-0000-0000-0000-0000000000c1"
  }
}

override_resource {
  target          = azurerm_user_assigned_identity.aks_kubelet
  override_during = plan
  values = {
    id           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-kubelet"
    client_id    = "00000000-0000-0000-0000-0000000000d1"
    principal_id = "00000000-0000-0000-0000-0000000000d2"
  }
}

# --- Default deployment ------------------------------------------------------

run "default_deployment_is_unchanged" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_network_security_group_association.aks_system,
      azurerm_subnet_network_security_group_association.aks_generators,
      azurerm_role_assignment.aks_control_plane,
      azurerm_role_assignment.aks_control_plane_system_assigned,
      azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull,
      azurerm_virtual_network_peering.spoke_to_hub,
      azurerm_private_dns_zone_virtual_network_link.existing_zones,
      azurerm_private_dns_zone_virtual_network_link.postgres,
    ]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "private"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].identity[0].type == "SystemAssigned" && azurerm_kubernetes_cluster.main[0].identity[0].identity_ids == null && length(azurerm_user_assigned_identity.aks_control_plane) == 0
    error_message = "A default cluster must keep its system-assigned identity."
  }

  assert {
    condition     = length(azurerm_role_assignment.aks_control_plane) == 0 && length(azurerm_role_assignment.aks_control_plane_system_assigned) == 0
    error_message = "A default cluster must get no extra network role assignments."
  }

  assert {
    condition     = length(azurerm_virtual_network_peering.spoke_to_hub) == 0 && length(azurerm_virtual_network_peering.hub_to_spoke) == 0 && length(azurerm_route_table.aks_egress) == 0
    error_message = "A default deployment must create no peering or route table."
  }

  assert {
    condition     = length(azurerm_private_dns_zone_virtual_network_link.existing_zones) == 0 && azurerm_private_dns_zone_virtual_network_link.postgres[0].name == "apexload-prod-postgres"
    error_message = "A default deployment must keep only the links to its own zones."
  }

  assert {
    condition     = length(azurerm_network_security_group.aks_system) == 0 && length(azurerm_network_security_rule.aks_system_deny_vnet_inbound) == 0 && length(azurerm_network_security_rule.aks_generators_deny_vnet_inbound) == 0
    error_message = "A default deployment must create no node NSGs or deny rules."
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].web_app_routing[0].default_nginx_controller == "AnnotationControlled" && azurerm_kubernetes_cluster.main[0].private_cluster_public_fqdn_enabled == false && azurerm_kubernetes_cluster.main[0].network_profile[0].outbound_type == "loadBalancer"
    error_message = "Newly exposed cluster settings must keep the provider defaults."
  }

  assert {
    condition     = length(azurerm_user_assigned_identity.aks_kubelet) == 0 && length(azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull) == 0 && length(azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull) == 0 && length(azurerm_kubernetes_cluster.main[0].bootstrap_profile) == 0
    error_message = "A default cluster must keep the kubelet identity AKS creates."
  }

}

# --- Control-plane identity (H4) ---------------------------------------------

run "udr_cluster_uses_user_assigned_identity_with_network_roles" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].identity[0].type == "UserAssigned" && tolist(azurerm_kubernetes_cluster.main[0].identity[0].identity_ids) == tolist(["/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-control-plane"])
    error_message = "UDR clusters must use the module's user-assigned identity."
  }

  assert {
    condition     = length(azurerm_role_assignment.aks_control_plane) == 3 && alltrue([for a in values(azurerm_role_assignment.aks_control_plane) : a.role_definition_name == "Network Contributor" && a.principal_id == "00000000-0000-0000-0000-0000000000c1"])
    error_message = "The identity must get Network Contributor and nothing else."
  }

  assert {
    condition     = azurerm_role_assignment.aks_control_plane["aks-system"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/aks-system" && azurerm_role_assignment.aks_control_plane["aks-generators"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/aks-generators" && azurerm_role_assignment.aks_control_plane["egress-route-table"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/routeTables/apexload-prod-aks-egress-rt"
    error_message = "Roles must be scoped to the two AKS subnets and the route table."
  }

}

run "byo_vnet_roles_are_scoped_to_customer_subnets_and_route_table" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    aks_outbound_type                    = "userDefinedRouting"
    aks_web_app_routing_enabled          = false
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    existing_aks_route_table_ids         = { egress = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/routeTables/customer-rt" }
  }

  assert {
    condition     = toset([for a in values(azurerm_role_assignment.aks_control_plane) : a.scope]) == toset(["/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system", "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators", "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/routeTables/customer-rt"])
    error_message = "BYO roles must target the customer subnets and route table only."
  }

}

run "byo_vnet_role_assignment_can_be_skipped" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
      azurerm_role_assignment.aks_control_plane_system_assigned,
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    aks_outbound_type                    = "userDefinedRouting"
    aks_web_app_routing_enabled          = false
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    aks_manage_network_role_assignments  = false
  }

  assert {
    condition     = length(azurerm_role_assignment.aks_control_plane) == 0 && length(azurerm_role_assignment.aks_control_plane_system_assigned) == 0 && azurerm_kubernetes_cluster.main[0].identity[0].type == "UserAssigned"
    error_message = "Opting out must create no role assignments but keep the identity."
  }

  assert {
    condition     = output.aks_control_plane_identity.principal_id == "00000000-0000-0000-0000-0000000000c1" && output.aks_control_plane_required_role_assignments["aks-system"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system" && output.aks_control_plane_required_role_assignments["aks-system"].role == "Network Contributor" && !output.aks_control_plane_required_role_assignments["aks-system"].managed_by_terraform
    error_message = "Outputs must name the principal, scopes and roles that someone else has to grant."
  }

}

run "existing_control_plane_identity_is_used" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                               = "aks"
    generator_compute                                = "aks"
    network_mode                                     = "private"
    aks_outbound_type                                = "userDefinedRouting"
    aks_web_app_routing_enabled                      = false
    existing_vnet_id                                 = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id                    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id                 = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id             = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    existing_aks_control_plane_identity_id           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/id-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/customer-aks"
    existing_aks_control_plane_identity_principal_id = "00000000-0000-0000-0000-0000000000c2"
  }

  assert {
    condition     = length(azurerm_user_assigned_identity.aks_control_plane) == 0 && tolist(azurerm_kubernetes_cluster.main[0].identity[0].identity_ids) == tolist(["/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/id-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/customer-aks"]) && azurerm_role_assignment.aks_control_plane["aks-system"].principal_id == "00000000-0000-0000-0000-0000000000c2"
    error_message = "A supplied identity must be attached and granted the roles instead of a new one."
  }

}

run "reject_existing_identity_without_principal_id" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                     = "aks"
    generator_compute                      = "aks"
    network_mode                           = "private"
    aks_outbound_type                      = "userDefinedRouting"
    aks_web_app_routing_enabled            = false
    existing_vnet_id                       = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id          = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id       = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id   = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    existing_aks_control_plane_identity_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/id-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/customer-aks"
  }

  expect_failures = [var.existing_aks_control_plane_identity_principal_id]
}

run "system_assigned_cluster_can_get_roles_after_creation" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
      azurerm_role_assignment.aks_control_plane_system_assigned,
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_manage_network_role_assignments = true
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].identity[0].type == "SystemAssigned" && length(azurerm_role_assignment.aks_control_plane) == 0
    error_message = "Opting in to roles must not change the identity type."
  }

  assert {
    condition     = toset(keys(azurerm_role_assignment.aks_control_plane_system_assigned)) == toset(["aks-system", "aks-generators"]) && azurerm_role_assignment.aks_control_plane_system_assigned["aks-system"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/aks-system" && azurerm_role_assignment.aks_control_plane_system_assigned["aks-system"].role_definition_name == "Network Contributor"
    error_message = "The system-assigned principal must get Network Contributor on the AKS subnets."
  }

}

run "udr_cluster_can_keep_system_assigned_identity" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
      azurerm_role_assignment.aks_control_plane_system_assigned,
    ]
  }

  variables {
    controller_compute              = "aks"
    generator_compute               = "aks"
    network_mode                    = "private"
    aks_outbound_type               = "userDefinedRouting"
    egress_firewall_private_ip      = "10.42.20.4"
    aks_web_app_routing_enabled     = false
    aks_control_plane_identity_type = "SystemAssigned"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].identity[0].type == "SystemAssigned" && toset(keys(azurerm_role_assignment.aks_control_plane_system_assigned)) == toset(["aks-system", "aks-generators", "egress-route-table"])
    error_message = "An existing UDR cluster must be able to keep its identity and still get the roles."
  }

}

# --- Private cluster DNS -----------------------------------------------------

run "custom_aks_dns_zone_uses_identity_with_dns_role" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_private_cluster_enabled = true
    aks_private_dns_zone_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.eastus2.azmk8s.io"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].private_dns_zone_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.eastus2.azmk8s.io" && azurerm_kubernetes_cluster.main[0].identity[0].type == "UserAssigned"
    error_message = "A custom zone must reach the cluster together with a user-assigned identity."
  }

  assert {
    condition     = azurerm_role_assignment.aks_control_plane["aks-private-dns-zone"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.eastus2.azmk8s.io" && azurerm_role_assignment.aks_control_plane["aks-private-dns-zone"].role_definition_name == "Private DNS Zone Contributor" && azurerm_role_assignment.aks_control_plane["vnet"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet" && azurerm_role_assignment.aks_control_plane["vnet"].role_definition_name == "Network Contributor"
    error_message = "The identity must be able to write the zone and link it to the VNet."
  }

}

run "custom_aks_dns_zone_via_existing_map" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_private_dns_zone_virtual_network_link.existing_zones,
    ]
  }

  variables {
    controller_compute            = "aks"
    generator_compute             = "aks"
    network_mode                  = "private"
    aks_private_cluster_enabled   = true
    existing_private_dns_zone_ids = { aks = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.eastus2.azmk8s.io" }
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].private_dns_zone_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.eastus2.azmk8s.io" && azurerm_role_assignment.aks_control_plane["aks-private-dns-zone"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.eastus2.azmk8s.io" && length(azurerm_private_dns_zone_virtual_network_link.existing_zones) == 0
    error_message = "The aks map key must select the zone, and AKS (not Terraform) must link it."
  }

}

run "aks_dns_zone_none_with_public_fqdn" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                      = "aks"
    generator_compute                       = "aks"
    network_mode                            = "private"
    aks_private_cluster_enabled             = true
    aks_private_dns_zone_id                 = "None"
    aks_private_cluster_public_fqdn_enabled = true
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].private_dns_zone_id == "None" && azurerm_kubernetes_cluster.main[0].private_cluster_public_fqdn_enabled == true && !contains(keys(azurerm_role_assignment.aks_control_plane), "vnet")
    error_message = "None must enable the public FQDN and need no VNet-wide role."
  }

}

run "reject_aks_dns_zone_none_without_public_fqdn" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_private_cluster_enabled = true
    aks_private_dns_zone_id     = "None"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_aks_dns_zone_without_private_cluster" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute      = "aks"
    generator_compute       = "aks"
    network_mode            = "private"
    aks_private_dns_zone_id = "System"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_lowercase_system_aks_dns_zone" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_private_cluster_enabled = true
    aks_private_dns_zone_id     = "system"
  }

  expect_failures = [var.aks_private_dns_zone_id]
}

# --- Hub peering (H5) --------------------------------------------------------

# Targets only the cluster: the peering is planned because the cluster depends on it.
run "udr_with_hub_half_created_by_hub_owner" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                     = "aks"
    generator_compute                      = "aks"
    network_mode                           = "private"
    aks_outbound_type                      = "userDefinedRouting"
    egress_firewall_private_ip             = "10.50.0.4"
    aks_web_app_routing_enabled            = false
    hub_vnet_id                            = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
    egress_firewall_connectivity_confirmed = true
  }

  assert {
    condition     = azurerm_virtual_network_peering.spoke_to_hub[0].name == "apexload-prod-to-hub" && azurerm_virtual_network_peering.spoke_to_hub[0].virtual_network_name == "apexload-prod-vnet" && azurerm_virtual_network_peering.spoke_to_hub[0].remote_virtual_network_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
    error_message = "The managed VNet must be peered to the hub."
  }

  assert {
    condition     = azurerm_virtual_network_peering.spoke_to_hub[0].allow_forwarded_traffic && !azurerm_virtual_network_peering.spoke_to_hub[0].use_remote_gateways && length(azurerm_virtual_network_peering.hub_to_spoke) == 0
    error_message = "The hub half must not be created unless asked for."
  }

}

run "hub_peering_reverse_half_with_gateway_transit" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute              = "aks"
    generator_compute               = "aks"
    network_mode                    = "private"
    aks_outbound_type               = "userDefinedRouting"
    egress_firewall_private_ip      = "10.50.0.4"
    aks_web_app_routing_enabled     = false
    hub_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
    hub_peering_create_reverse      = true
    hub_peering_use_remote_gateways = true
  }

  assert {
    condition     = azurerm_virtual_network_peering.hub_to_spoke[0].resource_group_name == "hub-rg" && azurerm_virtual_network_peering.hub_to_spoke[0].virtual_network_name == "hub-vnet" && azurerm_virtual_network_peering.hub_to_spoke[0].remote_virtual_network_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet"
    error_message = "The reverse half must be created on the hub VNet and point at the managed VNet."
  }

  assert {
    condition     = azurerm_virtual_network_peering.hub_to_spoke[0].allow_gateway_transit && azurerm_virtual_network_peering.spoke_to_hub[0].use_remote_gateways
    error_message = "Gateway use must be enabled on both halves."
  }

}

run "udr_with_confirmed_connectivity" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                     = "aks"
    generator_compute                      = "aks"
    network_mode                           = "private"
    aks_outbound_type                      = "userDefinedRouting"
    egress_firewall_private_ip             = "10.50.0.4"
    aks_web_app_routing_enabled            = false
    egress_firewall_connectivity_confirmed = true
  }

  assert {
    condition     = length(azurerm_virtual_network_peering.spoke_to_hub) == 0 && one(azurerm_route_table.aks_egress[0].route).next_hop_in_ip_address == "10.50.0.4"
    error_message = "An acknowledged external path must be accepted without a peering."
  }

}

run "reject_unreachable_firewall_on_managed_vnet" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.50.0.4"
    aks_web_app_routing_enabled = false
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_hub_peering_with_byo_vnet" {
  command = plan

  plan_options {
    target = [
      azurerm_resource_group.main,
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    aks_outbound_type                    = "userDefinedRouting"
    aks_web_app_routing_enabled          = false
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    hub_vnet_id                          = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
  }

  expect_failures = [azurerm_resource_group.main]
}

run "reject_reverse_peering_to_other_subscription" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
    hub_vnet_id                 = "/subscriptions/00000000-0000-0000-0000-000000000009/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
    hub_peering_create_reverse  = true
  }

  expect_failures = [azurerm_virtual_network_peering.hub_to_spoke]
}

# --- Existing private DNS zones (H6) -----------------------------------------

run "existing_zones_are_linked_to_managed_vnet" {
  command = plan

  plan_options {
    target = [
      azurerm_private_dns_zone_virtual_network_link.existing_zones,
    ]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "private"
    existing_private_dns_zone_ids = {
      postgres = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.postgres.database.azure.com"
      vault    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.vaultcore.azure.net"
      acr      = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.azurecr.io"
    }
  }

  assert {
    condition     = toset(keys(azurerm_private_dns_zone_virtual_network_link.existing_zones)) == toset(["postgres", "keyvault"])
    error_message = "Exactly the supplied zones that this deployment uses must be linked."
  }

  assert {
    condition     = azurerm_private_dns_zone_virtual_network_link.existing_zones["postgres"].resource_group_name == "dns-rg" && azurerm_private_dns_zone_virtual_network_link.existing_zones["postgres"].private_dns_zone_name == "privatelink.postgres.database.azure.com" && azurerm_private_dns_zone_virtual_network_link.existing_zones["postgres"].virtual_network_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet" && azurerm_private_dns_zone_virtual_network_link.existing_zones["keyvault"].private_dns_zone_name == "privatelink.vaultcore.azure.net"
    error_message = "Links must be created in the zone's resource group and point at the managed VNet."
  }

  assert {
    condition     = alltrue([for l in values(azurerm_private_dns_zone_virtual_network_link.existing_zones) : l.registration_enabled == false])
    error_message = "VM auto-registration must stay off in customer zones."
  }

}

run "existing_zone_links_can_be_managed_centrally" {
  command = plan

  plan_options {
    target = [
      azurerm_private_dns_zone_virtual_network_link.existing_zones,
    ]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "private"
    existing_private_dns_zone_ids = {
      postgres = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.postgres.database.azure.com"
      vault    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.vaultcore.azure.net"
      acr      = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.azurecr.io"
    }
    existing_private_dns_zone_vnet_links_enabled = false
  }

  assert {
    condition     = length(azurerm_private_dns_zone_virtual_network_link.existing_zones) == 0
    error_message = "Opting out must create no links."
  }

}

run "existing_zones_are_not_linked_to_byo_vnet" {
  command = plan

  plan_options {
    target = [
      azurerm_private_dns_zone_virtual_network_link.existing_zones,
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    aks_outbound_type                    = "userDefinedRouting"
    aks_web_app_routing_enabled          = false
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    existing_private_dns_zone_ids = {
      postgres = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.postgres.database.azure.com"
      vault    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.vaultcore.azure.net"
      acr      = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.azurecr.io"
    }
  }

  assert {
    condition     = length(azurerm_private_dns_zone_virtual_network_link.existing_zones) == 0
    error_message = "The landing zone owns DNS links for its own VNet."
  }

}

run "reject_existing_zone_link_in_other_subscription" {
  command = plan

  plan_options {
    target = [
      azurerm_private_dns_zone_virtual_network_link.existing_zones,
    ]
  }

  variables {
    controller_compute            = "aks"
    generator_compute             = "aks"
    network_mode                  = "private"
    existing_private_dns_zone_ids = { blob = "/subscriptions/00000000-0000-0000-0000-000000000009/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.blob.core.windows.net" }
  }

  expect_failures = [azurerm_private_dns_zone_virtual_network_link.existing_zones]
}

run "reject_malformed_existing_zone_id" {
  command = plan

  plan_options {
    target = [
      azurerm_private_dns_zone_virtual_network_link.existing_zones,
    ]
  }

  variables {
    controller_compute            = "aks"
    generator_compute             = "aks"
    network_mode                  = "private"
    existing_private_dns_zone_ids = { blob = "privatelink.blob.core.windows.net" }
  }

  expect_failures = [var.existing_private_dns_zone_ids]
}

# --- Bootstrap registry (H7) -------------------------------------------------

# Targets only the cluster: the endpoint is planned because the cluster depends on it.
run "customer_bootstrap_registry_joins_module_dns_zone" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
  }

  assert {
    condition     = one(azurerm_private_endpoint.bootstrap_registry[0].private_service_connection).private_connection_resource_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr" && one(azurerm_private_endpoint.bootstrap_registry[0].private_service_connection).subresource_names == tolist(["registry"]) && one(azurerm_private_endpoint.bootstrap_registry[0].private_dns_zone_group).private_dns_zone_ids == tolist(["/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/privateDnsZones/privatelink.azurecr.io"])
    error_message = "The bootstrap registry must get an endpoint whose records land in the module zone."
  }

  assert {
    condition     = azurerm_private_endpoint.bootstrap_registry[0].subnet_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/private-endpoints" && azurerm_kubernetes_cluster.main[0].bootstrap_profile[0].container_registry_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    error_message = "The endpoint must sit in the Private Endpoints subnet and the cluster must use the registry."
  }

}

run "customer_bootstrap_registry_with_central_zone" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
    existing_private_dns_zone_ids       = { acr = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.azurecr.io" }
  }

  assert {
    condition     = length(azurerm_private_endpoint.bootstrap_registry) == 0 && length(azurerm_private_dns_zone.acr) == 0 && azurerm_private_dns_zone_virtual_network_link.existing_zones["acr"].private_dns_zone_name == "privatelink.azurecr.io"
    error_message = "A central zone that holds the records must be linked, with no second endpoint."
  }

}

run "aks_managed_bootstrap_registry" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute            = "aks"
    generator_compute             = "aks"
    network_mode                  = "private"
    aks_private_cluster_enabled   = true
    aks_web_app_routing_enabled   = false
    aks_outbound_type             = "none"
    aks_bootstrap_artifact_source = "Cache"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].bootstrap_profile[0].artifact_source == "Cache" && azurerm_kubernetes_cluster.main[0].bootstrap_profile[0].container_registry_id == null && length(azurerm_private_endpoint.bootstrap_registry) == 0 && length(azurerm_private_dns_zone.acr) == 0
    error_message = "Without a registry ID, AKS must manage the registry and the module must create no competing zone."
  }

  assert {
    condition     = length(azurerm_user_assigned_identity.aks_kubelet) == 0 && length(azurerm_kubernetes_cluster.main[0].kubelet_identity) == 0 && length(azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull) == 0 && !contains(keys(azurerm_role_assignment.aks_control_plane), "kubelet-identity")
    error_message = "The AKS-managed registry needs no kubelet identity from this module."
  }

}

run "reject_aks_managed_registry_with_module_acr_zone" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute            = "aks"
    generator_compute             = "aks"
    network_mode                  = "private"
    aks_private_cluster_enabled   = true
    aks_web_app_routing_enabled   = false
    aks_outbound_type             = "none"
    aks_bootstrap_artifact_source = "Cache"
    acr_private_endpoint_enabled  = true
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_bootstrap_registry_missing_from_module_zone" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                              = "aks"
    generator_compute                               = "aks"
    network_mode                                    = "private"
    aks_private_cluster_enabled                     = true
    aks_web_app_routing_enabled                     = false
    aks_outbound_type                               = "none"
    aks_bootstrap_artifact_source                   = "Cache"
    aks_bootstrap_container_registry_id             = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled                    = true
    aks_bootstrap_registry_private_endpoint_enabled = false
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_isolated_cluster_with_package_downloads" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
    aks_node_os_upgrade_channel         = "SecurityPatch"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

# --- Managed NSG inbound rules (H8) ------------------------------------------

run "inbound_sources_are_enforced_on_both_node_nsgs" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_network_security_group_association.aks_system,
      azurerm_subnet_network_security_group_association.aks_generators,
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
    inbound_source_cidrs        = ["10.50.2.0/24"]
  }

  assert {
    condition     = azurerm_network_security_rule.aks_system_allow_customer_inbound[0].priority == 100 && toset(azurerm_network_security_rule.aks_system_allow_customer_inbound[0].source_address_prefixes) == toset(["10.50.2.0/24"]) && toset(azurerm_network_security_rule.aks_system_allow_customer_inbound[0].destination_port_ranges) == toset(["80", "443"]) && azurerm_network_security_rule.aks_system_allow_customer_inbound[0].destination_address_prefix == "*"
    error_message = "aks_system: clients must be allowed to any destination (Floating IP keeps the frontend IP)."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_system_allow_load_balancer_inbound[0].access == "Allow" && azurerm_network_security_rule.aks_system_allow_load_balancer_inbound[0].direction == "Inbound" && azurerm_network_security_rule.aks_system_allow_load_balancer_inbound[0].priority == 110 && azurerm_network_security_rule.aks_system_allow_load_balancer_inbound[0].source_address_prefix == "AzureLoadBalancer"
    error_message = "aks_system: load balancer probes must be allowed above the deny."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_system_allow_intra_aks_inbound[0].priority == 120 && toset(azurerm_network_security_rule.aks_system_allow_intra_aks_inbound[0].source_address_prefixes) == toset(["10.42.0.0/22", "10.42.4.0/22"]) && azurerm_network_security_rule.aks_system_allow_intra_aks_inbound[0].destination_address_prefix == "*"
    error_message = "aks_system: node traffic to nodes, pods and load balancer frontends must be allowed above the deny."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_system_allow_pod_cidr_inbound[0].access == "Allow" && azurerm_network_security_rule.aks_system_allow_pod_cidr_inbound[0].priority == 125 && toset(azurerm_network_security_rule.aks_system_allow_pod_cidr_inbound[0].source_address_prefixes) == toset(["10.244.0.0/16"]) && azurerm_network_security_rule.aks_system_allow_pod_cidr_inbound[0].destination_address_prefix == "*"
    error_message = "aks_system: traffic from pods must be allowed above the deny."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_system_deny_vnet_inbound[0].access == "Deny" && azurerm_network_security_rule.aks_system_deny_vnet_inbound[0].direction == "Inbound" && azurerm_network_security_rule.aks_system_deny_vnet_inbound[0].priority == 4000 && azurerm_network_security_rule.aks_system_deny_vnet_inbound[0].protocol == "*" && azurerm_network_security_rule.aks_system_deny_vnet_inbound[0].source_address_prefix == "VirtualNetwork" && azurerm_network_security_rule.aks_system_deny_vnet_inbound[0].destination_address_prefix == "*"
    error_message = "aks_system: every other VirtualNetwork source must be denied."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_system_allow_outbound_private_endpoints[0].access == "Allow"
    error_message = "aks_system: outbound rules must stay allow-only."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_generators_allow_customer_inbound[0].priority == 100 && toset(azurerm_network_security_rule.aks_generators_allow_customer_inbound[0].source_address_prefixes) == toset(["10.50.2.0/24"]) && toset(azurerm_network_security_rule.aks_generators_allow_customer_inbound[0].destination_port_ranges) == toset(["80", "443"]) && azurerm_network_security_rule.aks_generators_allow_customer_inbound[0].destination_address_prefix == "*"
    error_message = "aks_generators: clients must be allowed to any destination (Floating IP keeps the frontend IP)."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_generators_allow_load_balancer_inbound[0].access == "Allow" && azurerm_network_security_rule.aks_generators_allow_load_balancer_inbound[0].direction == "Inbound" && azurerm_network_security_rule.aks_generators_allow_load_balancer_inbound[0].priority == 110 && azurerm_network_security_rule.aks_generators_allow_load_balancer_inbound[0].source_address_prefix == "AzureLoadBalancer"
    error_message = "aks_generators: load balancer probes must be allowed above the deny."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_generators_allow_intra_aks_inbound[0].priority == 120 && toset(azurerm_network_security_rule.aks_generators_allow_intra_aks_inbound[0].source_address_prefixes) == toset(["10.42.0.0/22", "10.42.4.0/22"]) && azurerm_network_security_rule.aks_generators_allow_intra_aks_inbound[0].destination_address_prefix == "*"
    error_message = "aks_generators: node traffic to nodes, pods and load balancer frontends must be allowed above the deny."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_generators_allow_pod_cidr_inbound[0].access == "Allow" && azurerm_network_security_rule.aks_generators_allow_pod_cidr_inbound[0].priority == 125 && toset(azurerm_network_security_rule.aks_generators_allow_pod_cidr_inbound[0].source_address_prefixes) == toset(["10.244.0.0/16"]) && azurerm_network_security_rule.aks_generators_allow_pod_cidr_inbound[0].destination_address_prefix == "*"
    error_message = "aks_generators: traffic from pods must be allowed above the deny."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_generators_deny_vnet_inbound[0].access == "Deny" && azurerm_network_security_rule.aks_generators_deny_vnet_inbound[0].direction == "Inbound" && azurerm_network_security_rule.aks_generators_deny_vnet_inbound[0].priority == 4000 && azurerm_network_security_rule.aks_generators_deny_vnet_inbound[0].protocol == "*" && azurerm_network_security_rule.aks_generators_deny_vnet_inbound[0].source_address_prefix == "VirtualNetwork" && azurerm_network_security_rule.aks_generators_deny_vnet_inbound[0].destination_address_prefix == "*"
    error_message = "aks_generators: every other VirtualNetwork source must be denied."
  }

  assert {
    condition     = azurerm_network_security_rule.aks_generators_allow_outbound_private_endpoints[0].access == "Allow"
    error_message = "aks_generators: outbound rules must stay allow-only."
  }

}

run "managed_nsgs_without_sources_are_unchanged" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_network_security_group_association.aks_system,
      azurerm_subnet_network_security_group_association.aks_generators,
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
  }

  assert {
    condition     = length(azurerm_network_security_rule.aks_system_allow_customer_inbound) == 0 && length(azurerm_network_security_rule.aks_system_allow_load_balancer_inbound) == 0 && length(azurerm_network_security_rule.aks_system_allow_pod_cidr_inbound) == 0 && length(azurerm_network_security_rule.aks_system_deny_vnet_inbound) == 0 && length(azurerm_network_security_rule.aks_generators_allow_customer_inbound) == 0 && length(azurerm_network_security_rule.aks_generators_allow_load_balancer_inbound) == 0 && length(azurerm_network_security_rule.aks_generators_allow_pod_cidr_inbound) == 0 && length(azurerm_network_security_rule.aks_generators_deny_vnet_inbound) == 0 && azurerm_network_security_rule.aks_system_allow_intra_aks_inbound[0].priority == 120 && toset(azurerm_network_security_rule.aks_system_allow_intra_aks_inbound[0].destination_address_prefixes) == toset(["10.42.0.0/22"]) && toset(azurerm_network_security_rule.aks_generators_allow_intra_aks_inbound[0].destination_address_prefixes) == toset(["10.42.4.0/22"])
    error_message = "Managed NSGs without inbound_source_cidrs must keep the previous rule set."
  }

}

run "inbound_deny_can_be_turned_off" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_network_security_group_association.aks_system,
      azurerm_subnet_network_security_group_association.aks_generators,
    ]
  }

  variables {
    controller_compute                 = "aks"
    generator_compute                  = "aks"
    network_mode                       = "private"
    aks_outbound_type                  = "userDefinedRouting"
    egress_firewall_private_ip         = "10.42.20.4"
    aks_web_app_routing_enabled        = false
    inbound_source_cidrs               = ["10.50.2.0/24"]
    inbound_deny_unlisted_vnet_sources = false
  }

  assert {
    condition     = length(azurerm_network_security_rule.aks_system_allow_customer_inbound) == 1 && length(azurerm_network_security_rule.aks_system_deny_vnet_inbound) == 0 && length(azurerm_network_security_rule.aks_generators_deny_vnet_inbound) == 0
    error_message = "The deny must be optional."
  }

}

run "inbound_deny_without_client_sources" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_network_security_group_association.aks_system,
      azurerm_subnet_network_security_group_association.aks_generators,
    ]
  }

  variables {
    controller_compute                 = "aks"
    generator_compute                  = "aks"
    network_mode                       = "private"
    aks_outbound_type                  = "userDefinedRouting"
    egress_firewall_private_ip         = "10.42.20.4"
    aks_web_app_routing_enabled        = false
    inbound_deny_unlisted_vnet_sources = true
  }

  assert {
    condition     = length(azurerm_network_security_rule.aks_system_allow_customer_inbound) == 0 && azurerm_network_security_rule.aks_system_deny_vnet_inbound[0].access == "Deny" && length(azurerm_network_security_rule.aks_system_allow_load_balancer_inbound) == 1
    error_message = "The client rule must stay optional when the deny is forced on."
  }

}

run "custom_pod_cidr_reaches_cluster_and_nsgs" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_network_security_group_association.aks_system,
      azurerm_subnet_network_security_group_association.aks_generators,
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
    inbound_source_cidrs        = ["10.50.2.0/24"]
    aks_pod_cidr                = "100.64.0.0/14"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].network_profile[0].pod_cidr == "100.64.0.0/14" && alltrue([for r in [azurerm_network_security_rule.aks_system_allow_pod_cidr_inbound[0], azurerm_network_security_rule.aks_generators_allow_pod_cidr_inbound[0]] : toset(r.source_address_prefixes) == toset(["100.64.0.0/14"])])
    error_message = "The cluster and the NSG rules must use the same pod CIDR."
  }

}

run "container_apps_generators_can_reach_the_controller" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_network_security_group_association.aks_system,
      azurerm_subnet_network_security_group_association.aks_generators,
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "container_apps"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
    inbound_source_cidrs        = ["10.50.2.0/24"]
  }

  assert {
    condition     = azurerm_network_security_rule.aks_system_allow_paas_generators_inbound[0].priority == 130 && toset(azurerm_network_security_rule.aks_system_allow_paas_generators_inbound[0].source_address_prefixes) == toset(["10.42.12.0/23"]) && toset(azurerm_network_security_rule.aks_system_allow_paas_generators_inbound[0].destination_port_ranges) == toset(["80", "443"])
    error_message = "In-VNet Container Apps generators must stay able to reach the controller ingress."
  }

}

run "reject_deny_that_hides_internal_managed_nginx" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                 = "aks"
    generator_compute                  = "aks"
    network_mode                       = "private"
    aks_outbound_type                  = "userDefinedRouting"
    egress_firewall_private_ip         = "10.42.20.4"
    aks_web_app_routing_enabled        = true
    inbound_deny_unlisted_vnet_sources = true
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

# --- Managed NGINX, node proxy, Private Endpoint ports -----------------------

run "managed_nginx_is_internal_under_udr" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = true
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].web_app_routing[0].default_nginx_controller == "Internal"
    error_message = "Managed NGINX must default to an internal load balancer under UDR."
  }

}

run "managed_nginx_controller_type_can_be_set" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                           = "aks"
    generator_compute                            = "aks"
    network_mode                                 = "private"
    aks_web_app_routing_default_nginx_controller = "None"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].web_app_routing[0].default_nginx_controller == "None"
    error_message = "The configured controller type must reach the cluster."
  }

}

run "https_proxy_may_use_https_scheme" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "private"
    aks_http_proxy_config = {
      http_proxy  = "http://proxy.corp.internal:3128"
      https_proxy = "https://proxy.corp.internal:3129"
    }
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].http_proxy_config[0].https_proxy == "https://proxy.corp.internal:3129"
    error_message = "AKS accepts an https:// URL for httpsProxy."
  }

}

run "reject_https_scheme_for_http_proxy" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute    = "aks"
    generator_compute     = "aks"
    network_mode          = "private"
    aks_http_proxy_config = { http_proxy = "https://proxy.corp.internal:3128" }
  }

  expect_failures = [var.aks_http_proxy_config]
}

run "reject_proxy_without_scheme" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute    = "aks"
    generator_compute     = "aks"
    network_mode          = "private"
    aks_http_proxy_config = { https_proxy = "proxy.corp.internal:3128" }
  }

  expect_failures = [var.aks_http_proxy_config]
}

# --- Hub peering halves -------------------------------------------------------

run "reject_firewall_behind_half_a_peering" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.50.0.4"
    aks_web_app_routing_enabled = false
    hub_vnet_id                 = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "hub_peering_reverse_half_defaults" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.50.0.4"
    aks_web_app_routing_enabled = false
    hub_vnet_id                 = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
    hub_peering_create_reverse  = true
  }

  assert {
    condition     = !azurerm_virtual_network_peering.hub_to_spoke[0].allow_gateway_transit && !azurerm_virtual_network_peering.hub_to_spoke[0].allow_forwarded_traffic && !azurerm_virtual_network_peering.hub_to_spoke[0].use_remote_gateways && azurerm_virtual_network_peering.hub_to_spoke[0].allow_virtual_network_access
    error_message = "The hub half must not offer its gateway or accept forwarded traffic unless asked."
  }
}

run "reject_hub_reverse_flag_without_hub" {
  command = plan

  plan_options {
    target = [
      azurerm_resource_group.main,
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
    hub_peering_create_reverse  = true
  }

  expect_failures = [azurerm_resource_group.main]
}

run "reject_hub_gateway_flag_without_hub" {
  command = plan

  plan_options {
    target = [
      azurerm_resource_group.main,
    ]
  }

  variables {
    controller_compute              = "aks"
    generator_compute               = "aks"
    network_mode                    = "private"
    aks_outbound_type               = "userDefinedRouting"
    egress_firewall_private_ip      = "10.42.20.4"
    aks_web_app_routing_enabled     = false
    hub_peering_use_remote_gateways = true
  }

  expect_failures = [azurerm_resource_group.main]
}

# --- Which clusters get which identity and roles ------------------------------

run "byo_vnet_with_load_balancer_outbound_uses_user_assigned_identity" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].identity[0].type == "UserAssigned" && azurerm_role_assignment.aks_control_plane["aks-system"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system" && azurerm_role_assignment.aks_control_plane["aks-generators"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    error_message = "A bring-your-own VNet needs the identity and roles whatever the outbound type."
  }
}

run "explicit_user_assigned_identity_on_default_cluster_gets_roles" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute              = "aks"
    generator_compute               = "aks"
    network_mode                    = "private"
    aks_control_plane_identity_type = "UserAssigned"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].identity[0].type == "UserAssigned" && toset(keys(azurerm_role_assignment.aks_control_plane)) == toset(["aks-system", "aks-generators"]) && azurerm_role_assignment.aks_control_plane["aks-system"].principal_id == "00000000-0000-0000-0000-0000000000c1"
    error_message = "A user-assigned identity must get its network roles on a default cluster too."
  }
}

run "reject_existing_identity_with_system_assigned_type" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                               = "aks"
    generator_compute                                = "aks"
    network_mode                                     = "private"
    existing_vnet_id                                 = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id                    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id                 = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id             = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    existing_aks_control_plane_identity_id           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/id-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/customer-aks"
    existing_aks_control_plane_identity_principal_id = "00000000-0000-0000-0000-0000000000c2"
    aks_control_plane_identity_type                  = "SystemAssigned"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_principal_id_without_existing_identity" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                               = "aks"
    generator_compute                                = "aks"
    network_mode                                     = "private"
    aks_outbound_type                                = "userDefinedRouting"
    egress_firewall_private_ip                       = "10.42.20.4"
    aks_web_app_routing_enabled                      = false
    existing_aks_control_plane_identity_principal_id = "00000000-0000-0000-0000-0000000000c2"
  }

  expect_failures = [var.existing_aks_control_plane_identity_principal_id]
}

run "internal_managed_nginx_on_default_cluster_gets_roles" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane_system_assigned,
    ]
  }

  variables {
    controller_compute                           = "aks"
    generator_compute                            = "aks"
    network_mode                                 = "private"
    aks_web_app_routing_default_nginx_controller = "Internal"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].identity[0].type == "SystemAssigned" && toset(keys(azurerm_role_assignment.aks_control_plane_system_assigned)) == toset(["aks-system", "aks-generators"]) && azurerm_role_assignment.aks_control_plane_system_assigned["aks-system"].role_definition_name == "Network Contributor"
    error_message = "Internal managed NGINX must bring the roles its load balancer needs, without an identity switch."
  }
}

run "load_balancer_subnet_gets_role" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane_system_assigned,
    ]
  }

  variables {
    controller_compute           = "aks"
    generator_compute            = "aks"
    network_mode                 = "private"
    aks_load_balancer_subnet_ids = { ingress = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/ingress" }
  }

  assert {
    condition     = azurerm_role_assignment.aks_control_plane_system_assigned["load-balancer-subnet:ingress"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/ingress" && azurerm_role_assignment.aks_control_plane_system_assigned["load-balancer-subnet:ingress"].role_definition_name == "Network Contributor" && azurerm_role_assignment.aks_control_plane_system_assigned["aks-system"].role_definition_name == "Network Contributor"
    error_message = "A separate load balancer subnet must be granted together with the node subnets."
  }
}

run "load_balancer_subnet_is_listed_when_roles_are_skipped" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    aks_manage_network_role_assignments  = false
    aks_load_balancer_subnet_ids         = { ingress = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/ingress" }
  }

  assert {
    condition     = length(azurerm_role_assignment.aks_control_plane) == 0 && output.aks_control_plane_required_role_assignments["load-balancer-subnet:ingress"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/ingress" && output.aks_control_plane_required_role_assignments["load-balancer-subnet:ingress"].principal_id == "00000000-0000-0000-0000-0000000000c1"
    error_message = "The required-grants output must include the load balancer subnet."
  }
}

# --- Kubelet identity for a customer bootstrap registry -----------------------

run "customer_bootstrap_registry_uses_kubelet_identity" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].kubelet_identity[0].user_assigned_identity_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-kubelet" && azurerm_kubernetes_cluster.main[0].kubelet_identity[0].client_id == "00000000-0000-0000-0000-0000000000d1" && azurerm_kubernetes_cluster.main[0].kubelet_identity[0].object_id == "00000000-0000-0000-0000-0000000000d2"
    error_message = "The cluster must run with the pre-created kubelet identity."
  }

  assert {
    condition     = azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull[0].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr" && azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull[0].role_definition_name == "AcrPull" && azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull[0].principal_id == "00000000-0000-0000-0000-0000000000d2"
    error_message = "The cluster must depend on AcrPull for that identity on the bootstrap registry."
  }

  assert {
    condition     = azurerm_role_assignment.aks_control_plane["kubelet-identity"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-kubelet" && azurerm_role_assignment.aks_control_plane["kubelet-identity"].role_definition_name == "Managed Identity Operator" && azurerm_role_assignment.aks_control_plane["kubelet-identity"].principal_id == "00000000-0000-0000-0000-0000000000c1"
    error_message = "The control plane must be allowed to assign the kubelet identity."
  }
}

run "apex_registry_pull_follows_the_kubelet_identity" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_acr_pull,
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
  }

  assert {
    condition     = azurerm_role_assignment.aks_acr_pull[0].principal_id == "00000000-0000-0000-0000-0000000000d2" && azurerm_role_assignment.aks_acr_pull[0].role_definition_name == "AcrPull"
    error_message = "The APEX Load registry must grant AcrPull to the kubelet identity in effect."
  }
}

run "customer_registry_on_load_balancer_cluster_gets_identities" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].identity[0].type == "UserAssigned" && azurerm_kubernetes_cluster.main[0].kubelet_identity[0].object_id == "00000000-0000-0000-0000-0000000000d2" && azurerm_role_assignment.aks_control_plane["kubelet-identity"].role_definition_name == "Managed Identity Operator"
    error_message = "A pre-created kubelet identity needs a user-assigned control plane in every outbound mode."
  }
}

run "existing_kubelet_identity_and_abac_pull_role" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
    existing_aks_kubelet_identity = {
      id           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/id-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/customer-kubelet"
      client_id    = "00000000-0000-0000-0000-0000000000e1"
      principal_id = "00000000-0000-0000-0000-0000000000e2"
    }
    aks_bootstrap_registry_pull_role = "Container Registry Repository Reader"
  }

  assert {
    condition     = length(azurerm_user_assigned_identity.aks_kubelet) == 0 && azurerm_kubernetes_cluster.main[0].kubelet_identity[0].object_id == "00000000-0000-0000-0000-0000000000e2" && azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull[0].principal_id == "00000000-0000-0000-0000-0000000000e2" && azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull[0].role_definition_name == "Container Registry Repository Reader" && endswith(azurerm_role_assignment.aks_control_plane["kubelet-identity"].scope, "/customer-kubelet")
    error_message = "A supplied kubelet identity must be used and granted instead of a new one."
  }
}

run "kubelet_roles_can_be_granted_by_someone_else" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_control_plane,
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
    aks_manage_network_role_assignments = false
  }

  assert {
    condition     = length(azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull) == 0 && length(azurerm_role_assignment.aks_control_plane) == 0 && output.aks_control_plane_required_role_assignments["bootstrap-registry-pull"].principal_id == "00000000-0000-0000-0000-0000000000d2" && output.aks_control_plane_required_role_assignments["bootstrap-registry-pull"].identity == "kubelet" && !output.aks_control_plane_required_role_assignments["bootstrap-registry-pull"].managed_by_terraform && output.aks_control_plane_required_role_assignments["kubelet-identity"].principal_id == "00000000-0000-0000-0000-0000000000c1"
    error_message = "The output must list the kubelet grants with the right principal for each."
  }
}

run "reject_kubelet_identity_with_system_assigned_control_plane" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
    aks_control_plane_identity_type     = "SystemAssigned"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

# --- NSG inputs where no node NSG is managed ----------------------------------

run "reject_forced_deny_on_default_cluster" {
  command = plan

  plan_options {
    target = [
      azurerm_resource_group.main,
    ]
  }

  variables {
    controller_compute                 = "aks"
    generator_compute                  = "aks"
    network_mode                       = "private"
    inbound_deny_unlisted_vnet_sources = true
  }

  expect_failures = [azurerm_resource_group.main]
}

run "reject_forced_deny_on_byo_vnet" {
  command = plan

  plan_options {
    target = [
      azurerm_resource_group.main,
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    inbound_deny_unlisted_vnet_sources   = true
  }

  expect_failures = [azurerm_resource_group.main]
}

# Check blocks are skipped in targeted plans, so this run plans everything. The
# registry is there only because the mocks need a kubelet identity for that.
run "warn_when_inbound_sources_are_not_enforced" {
  command = plan

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    inbound_source_cidrs                = ["10.50.2.0/24"]
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
  }

  expect_failures = [check.inbound_source_cidrs_enforced]
}

run "no_warning_when_inbound_sources_are_enforced" {
  command = plan

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    manage_nsgs                         = true
    inbound_source_cidrs                = ["10.50.2.0/24"]
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
  }

  assert {
    condition     = azurerm_network_security_rule.aks_system_deny_vnet_inbound[0].access == "Deny"
    error_message = "manage_nsgs=true must make inbound_source_cidrs effective on a default loadBalancer cluster."
  }
}

run "container_instances_generators_can_reach_the_controller" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_network_security_group_association.aks_system,
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "container_instances"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
    inbound_source_cidrs        = ["10.50.2.0/24"]
  }

  assert {
    condition     = azurerm_network_security_rule.aks_system_allow_paas_generators_inbound[0].priority == 130 && toset(azurerm_network_security_rule.aks_system_allow_paas_generators_inbound[0].source_address_prefixes) == toset(["10.42.16.0/24"])
    error_message = "In-VNet Container Instances generators must stay able to reach the controller ingress."
  }
}

run "no_paas_generator_rule_without_a_controller_on_aks" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_network_security_group_association.aks_system,
    ]
  }

  variables {
    controller_compute          = "external"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
    inbound_source_cidrs        = ["10.50.2.0/24"]
  }

  assert {
    condition     = length(azurerm_network_security_rule.aks_system_allow_paas_generators_inbound) == 0 && length(azurerm_network_security_rule.aks_system_deny_vnet_inbound) == 1
    error_message = "Nothing on the system pool listens for in-VNet generators when the controller is elsewhere."
  }
}

# --- Input validation ---------------------------------------------------------

run "reject_public_fqdn_on_public_cluster" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                      = "aks"
    generator_compute                       = "aks"
    network_mode                            = "private"
    aks_private_cluster_public_fqdn_enabled = true
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "aks_dns_subzone_is_accepted" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_private_cluster_enabled = true
    aks_private_dns_zone_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/team1.privatelink.eastus2.azmk8s.io"
  }

  assert {
    condition     = endswith(azurerm_kubernetes_cluster.main[0].private_dns_zone_id, "/team1.privatelink.eastus2.azmk8s.io")
    error_message = "AKS supports a subzone of the regional zone."
  }
}

run "reject_aks_dns_zone_other_service_name" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_private_cluster_enabled = true
    aks_private_dns_zone_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.blob.core.windows.net"
  }

  expect_failures = [var.aks_private_dns_zone_id]
}

run "reject_aks_dns_zone_long_subzone_name" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_private_cluster_enabled = true
    aks_private_dns_zone_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.privatelink.eastus2.azmk8s.io"
  }

  expect_failures = [var.aks_private_dns_zone_id]
}

run "reject_aks_dns_zone_vnet_integration_name" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_private_cluster_enabled = true
    aks_private_dns_zone_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/private.eastus2.azmk8s.io"
  }

  expect_failures = [var.aks_private_dns_zone_id]
}

run "reject_existing_aks_zone_of_another_service" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute            = "aks"
    generator_compute             = "aks"
    network_mode                  = "private"
    aks_private_cluster_enabled   = true
    existing_private_dns_zone_ids = { aks = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.blob.core.windows.net" }
  }

  expect_failures = [var.existing_private_dns_zone_ids]
}

run "reject_resource_id_casing_the_provider_rejects" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
    hub_vnet_id                 = "/subscriptions/00000000-0000-0000-0000-000000000003/resourcegroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
  }

  expect_failures = [var.hub_vnet_id]
}

run "reject_subnet_id_casing_the_provider_rejects" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/Subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
  }

  expect_failures = [var.existing_aks_system_subnet_id]
}

run "reject_pod_cidr_inside_vnet" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute          = "aks"
    generator_compute           = "aks"
    network_mode                = "private"
    aks_outbound_type           = "userDefinedRouting"
    egress_firewall_private_ip  = "10.42.20.4"
    aks_web_app_routing_enabled = false
    aks_pod_cidr                = "10.42.128.0/17"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_pod_cidr_containing_service_cidr" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    aks_pod_cidr                         = "10.0.0.0/14"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_credentials_in_http_proxy" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute    = "aks"
    generator_compute     = "aks"
    network_mode          = "private"
    aks_http_proxy_config = { http_proxy = "http://user:example@proxy.corp.internal:3128" }
  }

  expect_failures = [var.aks_http_proxy_config]
}

run "reject_credentials_in_https_proxy" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute    = "aks"
    generator_compute     = "aks"
    network_mode          = "private"
    aks_http_proxy_config = { https_proxy = "http://user:example@proxy.corp.internal:3128" }
  }

  expect_failures = [var.aks_http_proxy_config]
}

# --- Keeping, handing over and opting out of the kubelet identity -------------

run "kubelet_identity_survives_switch_to_direct" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
      azurerm_user_assigned_identity.aks_kubelet,
      azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_acr_pull,
    ]
  }

  variables {
    controller_compute                     = "aks"
    generator_compute                      = "aks"
    network_mode                           = "private"
    aks_bootstrap_artifact_source          = "Direct"
    aks_bootstrap_container_registry_id    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    aks_bootstrap_kubelet_identity_enabled = true
  }

  assert {
    condition     = length(azurerm_user_assigned_identity.aks_kubelet) == 1 && azurerm_kubernetes_cluster.main[0].kubelet_identity[0].user_assigned_identity_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-kubelet" && azurerm_kubernetes_cluster.main[0].identity[0].type == "UserAssigned"
    error_message = "The cluster still uses its kubelet identity, so neither it nor the control-plane type may change."
  }

  assert {
    condition     = azurerm_role_assignment.aks_control_plane["kubelet-identity"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-kubelet" && azurerm_role_assignment.aks_control_plane["kubelet-identity"].role_definition_name == "Managed Identity Operator" && azurerm_role_assignment.aks_acr_pull[0].principal_id == "00000000-0000-0000-0000-0000000000d2"
    error_message = "Managed Identity Operator and the APEX registry pull role must stay."
  }

  assert {
    condition     = length(azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull) == 0 && length(azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull) == 0
    error_message = "No role may be planned on a registry that is no longer used."
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].bootstrap_profile[0].artifact_source == "Direct" && azurerm_kubernetes_cluster.main[0].bootstrap_profile[0].container_registry_id == null
    error_message = "Direct must be sent explicitly, because the provider ignores a removed block."
  }
}

run "kubelet_identity_survives_registry_removal" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
      azurerm_user_assigned_identity.aks_kubelet,
      azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_acr_pull,
    ]
  }

  variables {
    controller_compute                     = "aks"
    generator_compute                      = "aks"
    network_mode                           = "private"
    aks_bootstrap_kubelet_identity_enabled = true
    aks_bootstrap_artifact_source          = "Direct"
  }

  assert {
    condition     = length(azurerm_user_assigned_identity.aks_kubelet) == 1 && azurerm_kubernetes_cluster.main[0].kubelet_identity[0].user_assigned_identity_id == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-kubelet" && azurerm_kubernetes_cluster.main[0].identity[0].type == "UserAssigned"
    error_message = "The cluster still uses its kubelet identity, so neither it nor the control-plane type may change."
  }

  assert {
    condition     = azurerm_role_assignment.aks_control_plane["kubelet-identity"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-kubelet" && azurerm_role_assignment.aks_control_plane["kubelet-identity"].role_definition_name == "Managed Identity Operator" && azurerm_role_assignment.aks_acr_pull[0].principal_id == "00000000-0000-0000-0000-0000000000d2"
    error_message = "Managed Identity Operator and the APEX registry pull role must stay."
  }

  assert {
    condition     = length(azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull) == 0 && length(azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull) == 0
    error_message = "No role may be planned on a registry that is no longer used."
  }
}

run "existing_kubelet_identity_works_without_registry" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute            = "aks"
    generator_compute             = "aks"
    network_mode                  = "private"
    aks_bootstrap_artifact_source = "Direct"
    existing_aks_kubelet_identity = {
      id           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/id-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/customer-kubelet"
      client_id    = "00000000-0000-0000-0000-0000000000e1"
      principal_id = "00000000-0000-0000-0000-0000000000e2"
    }
  }

  assert {
    condition     = length(azurerm_user_assigned_identity.aks_kubelet) == 0 && azurerm_kubernetes_cluster.main[0].kubelet_identity[0].object_id == "00000000-0000-0000-0000-0000000000e2" && azurerm_kubernetes_cluster.main[0].identity[0].type == "UserAssigned" && endswith(azurerm_role_assignment.aks_control_plane["kubelet-identity"].scope, "/customer-kubelet")
    error_message = "A supplied kubelet identity must stay in use after the registry is gone."
  }
}

run "reject_existing_kubelet_identity_when_turned_off" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                     = "aks"
    generator_compute                      = "aks"
    network_mode                           = "private"
    aks_private_cluster_enabled            = true
    aks_web_app_routing_enabled            = false
    aks_outbound_type                      = "none"
    aks_bootstrap_artifact_source          = "Cache"
    aks_bootstrap_container_registry_id    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled           = true
    aks_bootstrap_kubelet_identity_enabled = false
    existing_aks_kubelet_identity = {
      id           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/id-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/customer-kubelet"
      client_id    = "00000000-0000-0000-0000-0000000000e1"
      principal_id = "00000000-0000-0000-0000-0000000000e2"
    }
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "existing_cluster_can_keep_its_kubelet_identity" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
      azurerm_user_assigned_identity.aks_kubelet,
      azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull,
    ]
  }

  variables {
    controller_compute                     = "aks"
    generator_compute                      = "aks"
    network_mode                           = "private"
    aks_private_cluster_enabled            = true
    aks_web_app_routing_enabled            = false
    aks_outbound_type                      = "none"
    aks_bootstrap_artifact_source          = "Cache"
    aks_bootstrap_container_registry_id    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled           = true
    aks_bootstrap_kubelet_identity_enabled = false
    aks_bootstrap_registry_pull_role       = "Container Registry Repository Reader"
  }

  assert {
    condition     = length(azurerm_kubernetes_cluster.main[0].kubelet_identity) == 0 && length(azurerm_user_assigned_identity.aks_kubelet) == 0 && length(azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull) == 0 && !contains(keys(azurerm_role_assignment.aks_control_plane), "kubelet-identity")
    error_message = "Opting out must not configure a kubelet identity, which would replace the cluster."
  }

  assert {
    condition     = azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull[0].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr" && azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull[0].role_definition_name == "Container Registry Repository Reader"
    error_message = "The kubelet identity the cluster already has must get the configured pull role."
  }
}

run "grants_are_listed_before_the_cluster_exists" {
  command = plan

  plan_options {
    target = [
      azurerm_user_assigned_identity.aks_control_plane,
      azurerm_user_assigned_identity.aks_kubelet,
      azurerm_subnet.aks_system,
      azurerm_subnet.aks_generators,
      azurerm_route_table.aks_egress,
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
    aks_manage_network_role_assignments = false
  }

  assert {
    condition     = output.aks_control_plane_required_role_assignments["aks-system"].principal_id == "00000000-0000-0000-0000-0000000000c1" && output.aks_control_plane_required_role_assignments["aks-system"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/aks-system" && output.aks_control_plane_required_role_assignments["kubelet-identity"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-kubelet" && output.aks_control_plane_required_role_assignments["kubelet-identity"].principal_id == "00000000-0000-0000-0000-0000000000c1" && output.aks_control_plane_required_role_assignments["bootstrap-registry-pull"].principal_id == "00000000-0000-0000-0000-0000000000d2" && output.aks_control_plane_required_role_assignments["bootstrap-registry-pull"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    error_message = "The first step must already give the owner every scope and principal to grant."
  }
}

run "grants_are_listed_before_the_cluster_exists_on_byo_vnet" {
  command = plan

  plan_options {
    target = [
      azurerm_user_assigned_identity.aks_control_plane,
      azurerm_user_assigned_identity.aks_kubelet,
      azurerm_subnet.aks_system,
      azurerm_subnet.aks_generators,
      azurerm_route_table.aks_egress,
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    aks_private_cluster_enabled          = true
    aks_web_app_routing_enabled          = false
    aks_outbound_type                    = "none"
    aks_bootstrap_artifact_source        = "Cache"
    aks_bootstrap_container_registry_id  = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled         = true
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    aks_manage_network_role_assignments  = false
  }

  assert {
    condition     = output.aks_control_plane_required_role_assignments["aks-system"].principal_id == "00000000-0000-0000-0000-0000000000c1" && output.aks_control_plane_required_role_assignments["aks-system"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system" && output.aks_control_plane_required_role_assignments["kubelet-identity"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/apexload-prod-aks-kubelet" && output.aks_control_plane_required_role_assignments["kubelet-identity"].principal_id == "00000000-0000-0000-0000-0000000000c1" && output.aks_control_plane_required_role_assignments["bootstrap-registry-pull"].principal_id == "00000000-0000-0000-0000-0000000000d2" && output.aks_control_plane_required_role_assignments["bootstrap-registry-pull"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    error_message = "The first step must already give the owner every scope and principal to grant."
  }
}

run "reject_registry_without_an_explicit_artifact_source" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
      azurerm_user_assigned_identity.aks_kubelet,
      azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_acr_pull,
    ]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_kept_kubelet_identity_without_an_explicit_artifact_source" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
      azurerm_user_assigned_identity.aks_kubelet,
      azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_managed_kubelet_bootstrap_registry_pull,
      azurerm_role_assignment.aks_acr_pull,
    ]
  }

  variables {
    controller_compute                     = "aks"
    generator_compute                      = "aks"
    network_mode                           = "private"
    aks_bootstrap_kubelet_identity_enabled = true
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

# Check blocks are skipped in targeted plans, so these runs plan everything.

run "warn_when_new_identities_cannot_be_granted_in_time" {
  command = plan

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
    aks_manage_network_role_assignments = false
  }

  expect_failures = [check.bootstrap_registry_roles_granted_before_cluster]
}

run "no_warning_with_pre_granted_identities" {
  command = plan

  variables {
    controller_compute                               = "aks"
    generator_compute                                = "aks"
    network_mode                                     = "private"
    aks_private_cluster_enabled                      = true
    aks_web_app_routing_enabled                      = false
    aks_outbound_type                                = "none"
    aks_bootstrap_artifact_source                    = "Cache"
    aks_bootstrap_container_registry_id              = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled                     = true
    aks_manage_network_role_assignments              = false
    existing_aks_control_plane_identity_id           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/id-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/customer-aks"
    existing_aks_control_plane_identity_principal_id = "00000000-0000-0000-0000-0000000000c2"
    existing_aks_kubelet_identity = {
      id           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/id-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/customer-kubelet"
      client_id    = "00000000-0000-0000-0000-0000000000e1"
      principal_id = "00000000-0000-0000-0000-0000000000e2"
    }
  }

  assert {
    condition     = length(azurerm_role_assignment.aks_control_plane) == 0 && length(azurerm_role_assignment.aks_kubelet_bootstrap_registry_pull) == 0 && length(azurerm_user_assigned_identity.aks_kubelet) == 0 && azurerm_kubernetes_cluster.main[0].kubelet_identity[0].object_id == "00000000-0000-0000-0000-0000000000e2"
    error_message = "Pre-granted identities must be used as they are, without new assignments."
  }
}

run "warn_when_a_kubelet_identity_without_registry_cannot_be_granted_in_time" {
  command = plan

  variables {
    controller_compute                     = "aks"
    generator_compute                      = "aks"
    network_mode                           = "private"
    aks_bootstrap_artifact_source          = "Direct"
    aks_bootstrap_kubelet_identity_enabled = true
    aks_manage_network_role_assignments    = false
  }

  expect_failures = [check.bootstrap_registry_roles_granted_before_cluster]
}

# Imported assignments have no value for this field and the provider cannot update it.
# A plan against mocks cannot show that, so the source is checked instead.
run "role_assignments_can_be_imported" {
  command = plan

  plan_options {
    target = [
      azurerm_resource_group.main,
    ]
  }

  assert {
    condition = alltrue([
      for f in fileset(path.module, "*.tf") :
      length(regexall("skip_service_principal_aad_check\\s*= true", file("${path.module}/${f}"))) == length(regexall("ignore_changes = \\[skip_service_principal_aad_check\\]", file("${path.module}/${f}")))
    ]) && length(regexall("skip_service_principal_aad_check\\s*= true", file("${path.module}/identity.tf"))) > 0
    error_message = "Every role assignment that sets skip_service_principal_aad_check must ignore changes to it."
  }
}

# --- Duplicate role assignment scopes -----------------------------------------

run "reject_load_balancer_subnet_that_is_a_created_aks_subnet" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute           = "aks"
    generator_compute            = "aks"
    network_mode                 = "private"
    aks_load_balancer_subnet_ids = { ingress = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/aks-generators" }
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_load_balancer_subnet_that_is_a_byo_aks_subnet" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    aks_load_balancer_subnet_ids         = { ingress = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/AKS-system" }
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_load_balancer_subnet_that_is_the_created_system_subnet" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute           = "aks"
    generator_compute            = "aks"
    network_mode                 = "private"
    aks_load_balancer_subnet_ids = { ingress = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/apexload-prod-rg/providers/Microsoft.Network/virtualNetworks/apexload-prod-vnet/subnets/aks-system" }
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "load_balancer_subnet_may_be_the_generator_subnet_when_generators_run_elsewhere" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_role_assignment.aks_control_plane,
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "container_instances"
    existing_aci_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aci"
    network_mode                         = "private"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    aks_load_balancer_subnet_ids         = { ingress = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators" }
  }

  assert {
    condition     = azurerm_role_assignment.aks_control_plane["load-balancer-subnet:ingress"].scope == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators" && !contains(keys(azurerm_role_assignment.aks_control_plane), "aks-generators")
    error_message = "Without AKS generators that subnet gets no role of its own, so it is a valid load balancer subnet."
  }
}

run "reject_duplicate_load_balancer_subnets" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    aks_load_balancer_subnet_ids         = { a = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/ingress", b = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/Ingress" }
  }

  expect_failures = [var.aks_load_balancer_subnet_ids]
}

run "reject_duplicate_route_tables" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/customer-vnet/subnets/private-endpoints"
    existing_aks_route_table_ids         = { a = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/routeTables/rt", b = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/routeTables/rt" }
  }

  expect_failures = [var.existing_aks_route_table_ids]
}

# Applies against mocks, so the next run plans a change to an existing cluster.
run "proxy_first_apply_sends_no_proxy" {
  command = apply

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "public"
    aks_http_proxy_config = {
      http_proxy = "http://proxy.corp.internal:3128"
      no_proxy   = ["corp.internal"]
    }
  }

  assert {
    condition     = nonsensitive(tolist(azurerm_kubernetes_cluster.main[0].http_proxy_config[0].no_proxy)) == tolist(["corp.internal"])
    error_message = "The configured no_proxy must reach a new cluster."
  }

}

run "no_proxy_differences_do_not_plan_a_change" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
    ]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "public"
    aks_http_proxy_config = {
      http_proxy = "http://proxy.corp.internal:3128"
      no_proxy   = ["corp.internal", "10.42.0.0/16"]
    }
  }

  assert {
    condition     = nonsensitive(tolist(azurerm_kubernetes_cluster.main[0].http_proxy_config[0].no_proxy)) == tolist(["corp.internal"])
    error_message = "A no_proxy difference (AKS appends entries) must not change an existing cluster."
  }

}

run "pe_source_ports_follow_managed_redis_and_files" {
  command = plan

  plan_options {
    target = [
      azurerm_network_security_group.private_endpoints,
    ]
  }

  variables {
    controller_compute                    = "aks"
    generator_compute                     = "aks"
    network_mode                          = "private"
    aks_outbound_type                     = "userDefinedRouting"
    egress_firewall_private_ip            = "10.42.20.4"
    aks_web_app_routing_enabled           = false
    private_endpoint_allowed_source_cidrs = ["10.50.9.0/24"]
  }

  assert {
    condition     = toset(one([for r in azurerm_network_security_group.private_endpoints[0].security_rule : r if r.name == "allow-operators-to-pe"]).destination_port_ranges) == toset(["443", "5432", "10000", "445"])
    error_message = "Extra PE sources must reach Azure Managed Redis and Azure Files, and no undeployed service."
  }

}

run "pe_source_ports_follow_legacy_redis_without_files" {
  command = plan

  plan_options {
    target = [
      azurerm_network_security_group.private_endpoints,
    ]
  }

  variables {
    controller_compute                    = "aks"
    generator_compute                     = "aks"
    network_mode                          = "private"
    aks_outbound_type                     = "userDefinedRouting"
    egress_firewall_private_ip            = "10.42.20.4"
    aks_web_app_routing_enabled           = false
    private_endpoint_allowed_source_cidrs = ["10.50.9.0/24"]
    redis_service                         = "azure_cache_legacy"
    azure_files_private_endpoint_enabled  = false
  }

  assert {
    condition     = toset(one([for r in azurerm_network_security_group.private_endpoints[0].security_rule : r if r.name == "allow-operators-to-pe"]).destination_port_ranges) == toset(["443", "5432", "6380"])
    error_message = "Extra PE sources must reach legacy Redis and not SMB."
  }

}
