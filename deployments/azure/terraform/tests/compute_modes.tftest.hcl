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

# The four AKS-disabled modes below run as complete mocked plans. Modes that
# include AKS target the selected compute roots because the AzureRM mock
# provider does not synthesize AKS's nested computed kubelet-identity block;
# ordinary `terraform validate` plus deployments/k8s render tests cover the
# downstream AKS resources.

run "aks_aks" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
  }

  assert {
    condition     = length(azurerm_kubernetes_cluster.main) == 1
    error_message = "AKS/AKS must provision the shared AKS cluster."
  }
}

run "aks_external" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "external"
  }

  assert {
    condition     = length(azurerm_kubernetes_cluster.main) == 1
    error_message = "AKS/external must retain AKS for the controller."
  }
}

run "container_apps_container_apps" {
  command = plan

  variables {
    controller_compute = "container_apps"
    generator_compute  = "container_apps"
  }

  assert {
    condition     = !local.aks_enabled && local.container_apps_controller && local.container_apps_generators
    error_message = "Container Apps/Container Apps must disable AKS and provision both PaaS roles."
  }
}

run "container_apps_external" {
  command = plan

  variables {
    controller_compute = "container_apps"
    generator_compute  = "external"
  }

  assert {
    condition     = !local.aks_enabled && local.container_apps_controller && !local.container_apps_generators
    error_message = "Container Apps/external must disable AKS and omit managed generator compute."
  }
}

run "external_container_apps" {
  command = plan

  variables {
    controller_compute = "external"
    generator_compute  = "container_apps"
  }

  assert {
    condition     = !local.aks_enabled && !local.container_apps_controller && local.container_apps_generators
    error_message = "External/Container Apps must disable AKS and provision only generator compute."
  }
}

run "external_external" {
  command = plan

  variables {
    controller_compute = "external"
    generator_compute  = "external"
  }

  assert {
    condition     = !local.aks_enabled && !local.container_apps_enabled
    error_message = "External/external must disable AKS and Container Apps."
  }
}

run "aks_container_apps" {
  command = plan

  plan_options {
    target = [azurerm_container_app.generator_warm[0], azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "container_apps"
  }

  assert {
    condition     = length(azurerm_kubernetes_cluster.main) == 1 && length(azurerm_container_app.generator_warm) == 1
    error_message = "AKS/Container Apps must retain AKS and provision only generator Container Apps resources."
  }
}

run "container_apps_aks" {
  command = plan

  plan_options {
    target = [azurerm_container_app.controller[0], azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute = "container_apps"
    generator_compute  = "aks"
  }

  assert {
    condition     = length(azurerm_container_app.controller) == 1 && length(azurerm_kubernetes_cluster.main) == 1
    error_message = "Container Apps/AKS must provision the PaaS controller and retain AKS for generators."
  }
}

run "external_aks" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute = "external"
    generator_compute  = "aks"
  }

  assert {
    condition     = length(azurerm_kubernetes_cluster.main) == 1
    error_message = "External/AKS must retain AKS for generators."
  }
}

run "container_apps_container_instances" {
  command = plan

  variables {
    controller_compute = "container_apps"
    generator_compute  = "container_instances"
  }

  assert {
    condition     = !local.aks_enabled && local.container_apps_controller && local.container_instances_enabled && !local.container_apps_generators
    error_message = "Container Apps/Container Instances must disable AKS and provision ACI generators instead of Container Apps generators."
  }

  # Direct connectivity is only safe on a delegated subnet, so the two must
  # stay in lockstep: a public container group would expose the generator
  # control port to the internet.
  assert {
    condition     = local.container_instances_direct == local.private_network_enabled
    error_message = "Container Instances direct connectivity must track the delegated-subnet network mode."
  }
}

run "external_container_instances" {
  command = plan

  variables {
    controller_compute = "external"
    generator_compute  = "container_instances"
  }

  assert {
    condition     = !local.aks_enabled && local.container_instances_enabled
    error_message = "external/Container Instances must disable AKS and still provision ACI generators."
  }
}

run "customer_udr_nsgs_and_private_endpoints" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_subnet_route_table_association.aks_system[0],
      azurerm_subnet_route_table_association.aks_generators[0],
      azurerm_network_security_group.aks_system[0],
      azurerm_network_security_group.aks_generators[0],
      azurerm_network_security_group.private_endpoints[0],
      azurerm_private_endpoint.acr[0],
      azurerm_private_endpoint.eventhubs[0],
      azurerm_private_endpoint.file[0],
    ]
  }

  variables {
    controller_compute                    = "aks"
    generator_compute                     = "aks"
    network_mode                          = "private"
    aks_outbound_type                     = "userDefinedRouting"
    egress_firewall_private_ip            = "10.50.0.4"
    hub_vnet_id                           = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
    hub_peering_create_reverse            = true
    aks_web_app_routing_enabled           = false
    inbound_source_cidrs                  = ["10.50.2.0/24"]
    inbound_destination_ports             = ["80", "443", "30000-32767"]
    application_proxy_cidrs               = ["10.50.1.10/32"]
    application_proxy_ports               = ["3128"]
    private_endpoint_allowed_source_cidrs = ["10.50.9.0/24"]
    acr_private_endpoint_enabled          = true
    eventhubs_enabled                     = true
    eventhubs_sku                         = "Standard"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].network_profile[0].outbound_type == "userDefinedRouting"
    error_message = "AKS outbound_type must be userDefinedRouting."
  }

  assert {
    condition     = length(azurerm_kubernetes_cluster.main[0].web_app_routing) == 0
    error_message = "web_app_routing must be omitted when aks_web_app_routing_enabled=false."
  }

  assert {
    condition     = length(azurerm_route_table.aks_egress) == 1 && one(azurerm_route_table.aks_egress[0].route).next_hop_in_ip_address == "10.50.0.4" && length(azurerm_subnet_route_table_association.aks_system) == 1 && length(azurerm_subnet_route_table_association.aks_generators) == 1
    error_message = "UDR route table must target 10.50.0.4 and attach to managed AKS subnets."
  }

  assert {
    condition     = azurerm_subnet.private_endpoints[0].private_endpoint_network_policies == "NetworkSecurityGroupEnabled" && length(azurerm_network_security_group.private_endpoints) == 1 && length(azurerm_network_security_rule.aks_system_allow_customer_inbound) == 1 && length(azurerm_network_security_rule.aks_system_allow_outbound_private_endpoints) == 1 && length(azurerm_network_security_rule.aks_system_allow_outbound_app_proxy) == 1 && length(azurerm_network_security_rule.aks_generators_allow_customer_inbound) == 1 && length(azurerm_network_security_rule.aks_generators_allow_outbound_private_endpoints) == 1 && length(azurerm_network_security_rule.aks_generators_allow_outbound_app_proxy) == 1
    error_message = "Private Endpoints subnet must enable NSG policies and standalone AKS system/generator NSG rules must be created."
  }

  assert {
    condition = anytrue([
      for r in azurerm_network_security_group.private_endpoints[0].security_rule :
      r.name == "allow-aks-system-to-pe" && contains(r.destination_port_ranges, "5432") && contains(r.destination_port_ranges, "10000") && contains(r.destination_port_ranges, "443") && contains(r.destination_port_ranges, "445") && contains(r.destination_port_ranges, "5671") && contains(r.destination_port_ranges, "9093")
    ])
    error_message = "PE NSG must allow AKS system subnet to PostgreSQL, Redis, Blob/KV, Azure Files, Event Hubs AMQP and Kafka ports."
  }

  assert {
    condition = anytrue([
      for r in azurerm_network_security_group.private_endpoints[0].security_rule :
      r.name == "allow-operators-to-pe" && toset(r.destination_port_ranges) == toset(["443", "5432", "10000", "445", "5671", "9093"])
      ]) && anytrue([
      for r in azurerm_network_security_group.private_endpoints[0].security_rule :
      r.name == "deny-vnet-to-pe" && r.priority == 4096 && r.access == "Deny"
    ])
    error_message = "PE NSG must allow operator CIDRs on every deployed endpoint port and deny remaining VNet traffic at priority 4096."
  }

  assert {
    condition     = local.effective_acr_sku == "Premium" && azurerm_container_registry.main.sku == "Premium" && azurerm_container_registry.main.public_network_access_enabled == false
    error_message = "ACR PE must promote SKU to Premium and disable public network access."
  }

  assert {
    condition     = azurerm_eventhub_namespace.main[0].public_network_access_enabled == false
    error_message = "Event Hubs must disable public network access in private mode."
  }

  assert {
    condition     = length(azurerm_private_endpoint.acr) == 1 && length(azurerm_private_endpoint.eventhubs) == 1 && length(azurerm_private_endpoint.file) == 1
    error_message = "ACR, Event Hubs, and Azure Files Private Endpoints must all be created."
  }
}

run "customer_byo_vnet_dns_and_hub_link" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_virtual_network.main,
      azurerm_subnet.aks_system,
      azurerm_subnet.private_endpoints,
      azurerm_private_dns_zone.postgres,
      azurerm_private_dns_zone.redis,
      azurerm_private_dns_zone.blob,
      azurerm_private_dns_zone.file,
      azurerm_private_dns_zone.keyvault,
      azurerm_private_endpoint.postgres[0],
      azurerm_private_endpoint.redis[0],
      azurerm_private_endpoint.blob[0],
      azurerm_private_endpoint.file[0],
      azurerm_private_endpoint.keyvault[0],
      azurerm_private_dns_zone_virtual_network_link.hub_links,
      azurerm_network_security_group.private_endpoints,
      azurerm_route_table.aks_egress,
    ]
  }

  variables {
    controller_compute                   = "aks"
    generator_compute                    = "aks"
    network_mode                         = "private"
    aks_outbound_type                    = "userDefinedRouting"
    existing_vnet_id                     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet"
    existing_aks_system_subnet_id        = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id     = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet/subnets/aks-generators"
    existing_private_endpoints_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet/subnets/private-endpoints"
    existing_private_dns_zone_ids = {
      postgres = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.postgres.database.azure.com"
      redis    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.redis.azure.net"
      vault    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.vaultcore.azure.net"
    }
    private_dns_vnet_link_ids = {
      hub = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/virtualNetworks/dns-hub-vnet"
    }
  }

  assert {
    condition     = length(azurerm_virtual_network.main) == 0 && length(azurerm_subnet.aks_system) == 0 && length(azurerm_subnet.private_endpoints) == 0
    error_message = "BYO VNet mode must skip creating managed VNet and provided subnets."
  }

  assert {
    condition     = length(azurerm_private_dns_zone.postgres) == 0 && length(azurerm_private_dns_zone.redis) == 0 && length(azurerm_private_dns_zone.keyvault) == 0 && length(azurerm_private_dns_zone.blob) == 1 && length(azurerm_private_dns_zone.file) == 1
    error_message = "Existing Private DNS zones (including vault alias) must be reused while missing zones are created."
  }

  assert {
    condition     = azurerm_private_endpoint.postgres[0].private_dns_zone_group[0].private_dns_zone_ids[0] == "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.postgres.database.azure.com"
    error_message = "PostgreSQL PE must reference the existing Private DNS zone ID."
  }

  assert {
    condition     = length(azurerm_private_dns_zone_virtual_network_link.hub_links) == 2
    error_message = "Managed zones (blob, file) must link to hub DNS VNet."
  }

  assert {
    condition     = !local.manage_nsgs && length(azurerm_network_security_group.private_endpoints) == 0 && length(azurerm_route_table.aks_egress) == 0
    error_message = "BYO VNet must leave NSGs and route tables unmanaged by default."
  }
}

run "customer_private_cluster_cache_bootstrap_and_pem_proxy_ca" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    authorized_ip_ranges                = ["203.0.113.0/24"]
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
    aks_http_proxy_config = {
      https_proxy = "http://proxy.corp.internal:3128"
      no_proxy    = [".svc.cluster.local", "168.63.129.16"]
      trusted_ca  = "  -----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----  "
    }
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].private_cluster_enabled == true && length(azurerm_kubernetes_cluster.main[0].api_server_access_profile) == 0
    error_message = "Private cluster must omit api_server_access_profile.authorized_ip_ranges."
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].network_profile[0].outbound_type == "none" && azurerm_kubernetes_cluster.main[0].bootstrap_profile[0].artifact_source == "Cache"
    error_message = "Isolated cluster must configure outbound_type=none and bootstrap_profile artifact_source=Cache."
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].http_proxy_config[0].trusted_ca == base64encode("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----")
    error_message = "Raw PEM trusted_ca must be trimmed and automatically base64-encoded."
  }
}

run "default_loadbalancer_leaves_nsgs_disabled" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_network_security_group.private_endpoints,
      azurerm_subnet.private_endpoints[0],
    ]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "private"
  }

  assert {
    condition     = !local.manage_nsgs && length(azurerm_network_security_group.private_endpoints) == 0 && azurerm_subnet.private_endpoints[0].private_endpoint_network_policies == "Disabled"
    error_message = "Default loadBalancer cluster must leave managed NSGs disabled so existing ingress continues to work."
  }
}

run "public_mode_does_not_promote_acr_sku" {
  command = plan

  variables {
    controller_compute           = "external"
    generator_compute            = "external"
    network_mode                 = "public"
    acr_private_endpoint_enabled = true
    acr_sku                      = "Standard"
  }

  assert {
    condition     = !local.effective_acr_pe_enabled && azurerm_container_registry.main.sku == "Standard" && azurerm_container_registry.main.public_network_access_enabled == true
    error_message = "Public mode must not force ACR Premium SKU when no Private Endpoint is created."
  }
}

run "legacy_redis_and_no_azure_files_pe" {
  command = plan

  variables {
    controller_compute                   = "external"
    generator_compute                    = "external"
    network_mode                         = "private"
    redis_service                        = "azure_cache_legacy"
    azure_files_private_endpoint_enabled = false
  }

  assert {
    condition     = local.redis_nsg_port == "6380" && length(azurerm_private_endpoint.file) == 0
    error_message = "Legacy Redis must use port 6380 and azure_files_private_endpoint_enabled=false must omit the file PE."
  }
}

run "reject_proxy_config_without_proxy_url" {
  command = plan

  variables {
    controller_compute = "external"
    generator_compute  = "external"
    aks_http_proxy_config = {
      trusted_ca = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"
    }
  }

  expect_failures = [var.aks_http_proxy_config]
}

run "reject_empty_dns_zone_id_value" {
  command = plan

  variables {
    controller_compute            = "external"
    generator_compute             = "external"
    existing_private_dns_zone_ids = { postgres = "" }
  }

  expect_failures = [var.existing_private_dns_zone_ids]
}

run "reject_unspecified_firewall_ip" {
  command = plan

  variables {
    controller_compute         = "external"
    generator_compute          = "external"
    egress_firewall_private_ip = "0.0.0.0"
  }

  expect_failures = [var.egress_firewall_private_ip]
}

run "reject_firewall_ip_with_loadbalancer_outbound" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute         = "aks"
    generator_compute          = "aks"
    network_mode               = "private"
    aks_outbound_type          = "loadBalancer"
    egress_firewall_private_ip = "10.50.0.4"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_basic_eventhubs_in_private_mode" {
  command = plan

  variables {
    controller_compute = "external"
    generator_compute  = "external"
    network_mode       = "private"
    eventhubs_enabled  = true
    eventhubs_sku      = "Basic"
  }

  expect_failures = [azurerm_eventhub_namespace.main]
}

run "reject_custom_aks_dns_zone_with_system_identity" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute              = "aks"
    generator_compute               = "aks"
    network_mode                    = "private"
    aks_private_cluster_enabled     = true
    aks_control_plane_identity_type = "SystemAssigned"
    aks_private_dns_zone_id         = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.eastus2.azmk8s.io"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "aci_public_grants_acr_pull_and_gateway_token" {
  command = plan

  variables {
    controller_compute      = "external"
    generator_compute       = "container_instances"
    network_mode            = "public"
    generator_gateway_token = ""
  }

  assert {
    condition     = length(azurerm_role_assignment.generator_acr_pull) == 1 && length(random_password.generator_gateway_token) == 1
    error_message = "Public ACI mode must grant AcrPull and generate a reverse gateway token when unset."
  }
}

run "commented_pem_trusted_ca_is_base64_encoded" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "private"
    aks_http_proxy_config = {
      http_proxy  = "  "
      https_proxy = "http://proxy.corp.internal:3128"
      trusted_ca  = "# Corp Root CA\n-----BEGIN TRUSTED CERTIFICATE-----\nMIIB\n-----END TRUSTED CERTIFICATE-----"
    }
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].http_proxy_config[0].http_proxy == null && azurerm_kubernetes_cluster.main[0].http_proxy_config[0].trusted_ca == base64encode("# Corp Root CA\n-----BEGIN TRUSTED CERTIFICATE-----\nMIIB\n-----END TRUSTED CERTIFICATE-----")
    error_message = "Blank http_proxy must normalize to null and commented TRUSTED CERTIFICATE PEM must be base64-encoded."
  }
}

run "no_azure_files_pe_omits_smb_445_port" {
  command = plan

  variables {
    controller_compute                   = "external"
    generator_compute                    = "external"
    network_mode                         = "private"
    azure_files_private_endpoint_enabled = false
  }

  assert {
    condition     = !contains(local.pe_controller_ports, "445")
    error_message = "TCP 445 must be omitted from PE NSG ports when azure_files_private_endpoint_enabled=false."
  }
}

run "reject_conflicting_keyvault_and_vault_dns_keys" {
  command = plan

  variables {
    controller_compute = "external"
    generator_compute  = "external"
    existing_private_dns_zone_ids = {
      keyvault = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/a"
      vault    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/b"
    }
  }

  expect_failures = [var.existing_private_dns_zone_ids]
}

run "reject_invalid_dns_vnet_link_key" {
  command = plan

  variables {
    controller_compute = "external"
    generator_compute  = "external"
    private_dns_vnet_link_ids = {
      "bad/key-" = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/virtualNetworks/hub"
    }
  }

  expect_failures = [var.private_dns_vnet_link_ids]
}

run "reject_none_outbound_with_web_app_routing" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = true
    aks_outbound_type                   = "none"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
    inbound_source_cidrs                = ["10.50.2.0/24"]
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_manage_nsgs_true_on_byo_vnet" {
  command = plan

  variables {
    controller_compute               = "external"
    generator_compute                = "external"
    network_mode                     = "private"
    manage_nsgs                      = true
    existing_vnet_id                 = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet"
    existing_aks_system_subnet_id    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet/subnets/aks-generators"
  }

  expect_failures = [azurerm_resource_group.main]
}

run "crlf_pem_trusted_ca_is_base64_encoded" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "private"
    aks_http_proxy_config = {
      https_proxy = "http://proxy.corp.internal:3128"
      trusted_ca  = "  -----BEGIN CERTIFICATE-----\r\nMIIB\r\n-----END CERTIFICATE-----\r\n"
    }
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].http_proxy_config[0].trusted_ca == base64encode("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----")
    error_message = "CRLF PEM trusted_ca must be normalized to LF and base64-encoded."
  }
}

run "reject_loopback_firewall_ip" {
  command = plan

  variables {
    controller_compute         = "external"
    generator_compute          = "external"
    egress_firewall_private_ip = "127.0.0.1"
  }

  expect_failures = [var.egress_firewall_private_ip]
}

run "reject_firewall_ip_on_byo_vnet" {
  command = plan

  variables {
    controller_compute               = "external"
    generator_compute                = "external"
    network_mode                     = "private"
    aks_outbound_type                = "userDefinedRouting"
    egress_firewall_private_ip       = "10.50.0.4"
    existing_vnet_id                 = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet"
    existing_aks_system_subnet_id    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet/subnets/aks-system"
    existing_aks_generator_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet/subnets/aks-generators"
  }

  expect_failures = [azurerm_resource_group.main]
}

run "byo_vnet_in_public_mode_allows_omitted_aks_subnets" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "public"
    existing_vnet_id   = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet"
  }

  assert {
    condition     = azurerm_kubernetes_cluster.main[0].default_node_pool[0].vnet_subnet_id == null
    error_message = "BYO VNet in public mode must allow omitted AKS subnet IDs."
  }
}

run "reject_manage_nsgs_true_in_public_mode" {
  command = plan

  variables {
    controller_compute = "external"
    generator_compute  = "external"
    network_mode       = "public"
    manage_nsgs        = true
  }

  expect_failures = [azurerm_resource_group.main]
}

run "reject_existing_subnet_without_existing_vnet_in_public_mode" {
  command = plan

  variables {
    controller_compute            = "external"
    generator_compute             = "external"
    network_mode                  = "public"
    existing_aks_system_subnet_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/net-rg/providers/Microsoft.Network/virtualNetworks/hub-spoke-vnet/subnets/aks-system"
  }

  expect_failures = [azurerm_resource_group.main]
}

run "reject_non_ip_firewall_string" {
  command = plan

  variables {
    controller_compute         = "external"
    generator_compute          = "external"
    egress_firewall_private_ip = "not-an-ip"
  }

  expect_failures = [var.egress_firewall_private_ip]
}

run "reject_service_tag_in_inbound_source_cidrs" {
  command = plan

  variables {
    controller_compute   = "external"
    generator_compute    = "external"
    inbound_source_cidrs = ["Internet"]
  }

  expect_failures = [var.inbound_source_cidrs]
}

run "reject_service_tag_in_application_proxy_cidrs" {
  command = plan

  variables {
    controller_compute      = "external"
    generator_compute       = "external"
    application_proxy_cidrs = ["AzureCloud"]
  }

  expect_failures = [var.application_proxy_cidrs]
}

run "reject_service_tag_in_pe_allowed_source_cidrs" {
  command = plan

  variables {
    controller_compute                    = "external"
    generator_compute                     = "external"
    private_endpoint_allowed_source_cidrs = ["VirtualNetwork"]
  }

  expect_failures = [var.private_endpoint_allowed_source_cidrs]
}

run "reject_empty_inbound_ports_when_cidrs_set" {
  command = plan

  variables {
    controller_compute        = "external"
    generator_compute         = "external"
    inbound_source_cidrs      = ["10.50.2.0/24"]
    inbound_destination_ports = []
  }

  expect_failures = [var.inbound_destination_ports]
}

run "reject_empty_proxy_ports_when_cidrs_set" {
  command = plan

  variables {
    controller_compute      = "external"
    generator_compute       = "external"
    application_proxy_cidrs = ["10.50.1.10/32"]
    application_proxy_ports = []
  }

  expect_failures = [var.application_proxy_ports]
}

run "reject_link_local_firewall_ip" {
  command = plan

  variables {
    controller_compute         = "external"
    generator_compute          = "external"
    egress_firewall_private_ip = "169.254.1.1"
  }

  expect_failures = [var.egress_firewall_private_ip]
}

run "reject_multicast_firewall_ip" {
  command = plan

  variables {
    controller_compute         = "external"
    generator_compute          = "external"
    egress_firewall_private_ip = "224.0.0.1"
  }

  expect_failures = [var.egress_firewall_private_ip]
}

run "reject_broadcast_firewall_ip" {
  command = plan

  variables {
    controller_compute         = "external"
    generator_compute          = "external"
    egress_firewall_private_ip = "255.255.255.255"
  }

  expect_failures = [var.egress_firewall_private_ip]
}

run "reject_udr_without_firewall_ip_on_managed_vnet" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute = "aks"
    generator_compute  = "aks"
    network_mode       = "private"
    aks_outbound_type  = "userDefinedRouting"
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_manage_nsgs_with_app_routing_and_empty_inbound_cidrs" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute                           = "aks"
    generator_compute                            = "aks"
    network_mode                                 = "private"
    aks_outbound_type                            = "userDefinedRouting"
    egress_firewall_private_ip                   = "10.50.0.4"
    hub_vnet_id                                  = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
    hub_peering_create_reverse                   = true
    aks_web_app_routing_enabled                  = true
    aks_web_app_routing_default_nginx_controller = "External"
    inbound_source_cidrs                         = []
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_outbound_none_with_firewall_ip" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute                  = "aks"
    generator_compute                   = "aks"
    network_mode                        = "private"
    aks_private_cluster_enabled         = true
    aks_web_app_routing_enabled         = false
    aks_outbound_type                   = "none"
    egress_firewall_private_ip          = "10.50.0.4"
    aks_bootstrap_artifact_source       = "Cache"
    aks_bootstrap_container_registry_id = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/reg-rg/providers/Microsoft.ContainerRegistry/registries/bootstrapacr"
    acr_private_endpoint_enabled        = true
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_outbound_none_without_acr_pe" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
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
    acr_private_endpoint_enabled        = false
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "reject_cache_bootstrap_without_registry_id" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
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

run "reject_custom_aks_zone_via_existing_dns_map_with_system_identity" {
  command = plan

  plan_options {
    target = [azurerm_kubernetes_cluster.main[0]]
  }

  variables {
    controller_compute              = "aks"
    generator_compute               = "aks"
    network_mode                    = "private"
    aks_private_cluster_enabled     = true
    aks_control_plane_identity_type = "SystemAssigned"
    existing_private_dns_zone_ids = {
      aks = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/privateDnsZones/privatelink.eastus2.azmk8s.io"
    }
  }

  expect_failures = [azurerm_kubernetes_cluster.main]
}

run "inbound_allow_generator_subnet_false_omits_generator_inbound_rule" {
  command = plan

  plan_options {
    target = [
      azurerm_kubernetes_cluster.main[0],
      azurerm_network_security_group.aks_system[0],
      azurerm_network_security_group.aks_generators[0],
    ]
  }

  variables {
    controller_compute             = "aks"
    generator_compute              = "aks"
    network_mode                   = "private"
    aks_outbound_type              = "userDefinedRouting"
    egress_firewall_private_ip     = "10.50.0.4"
    hub_vnet_id                    = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/hub-rg/providers/Microsoft.Network/virtualNetworks/hub-vnet"
    hub_peering_create_reverse     = true
    aks_web_app_routing_enabled    = false
    inbound_source_cidrs           = ["10.50.2.0/24"]
    inbound_allow_generator_subnet = false
  }

  assert {
    condition     = length(azurerm_network_security_rule.aks_system_allow_customer_inbound) == 1 && length(azurerm_network_security_rule.aks_generators_allow_customer_inbound) == 0
    error_message = "inbound_allow_generator_subnet=false must keep system inbound rule while omitting generator inbound rule."
  }
}

run "hub_links_include_acr_and_eventhubs_when_enabled" {
  command = plan

  plan_options {
    target = [azurerm_private_dns_zone_virtual_network_link.hub_links]
  }

  variables {
    controller_compute           = "external"
    generator_compute            = "external"
    network_mode                 = "private"
    acr_private_endpoint_enabled = true
    eventhubs_enabled            = true
    eventhubs_sku                = "Standard"
    private_dns_vnet_link_ids = {
      hub = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/virtualNetworks/dns-hub-vnet"
    }
  }

  assert {
    condition     = contains(keys(azurerm_private_dns_zone_virtual_network_link.hub_links), "acr:hub") && contains(keys(azurerm_private_dns_zone_virtual_network_link.hub_links), "eventhubs:hub")
    error_message = "hub_links must include acr and eventhubs zones when enabled."
  }
}

run "reject_non_canonical_inbound_source_cidr" {
  command = plan

  variables {
    controller_compute   = "external"
    generator_compute    = "external"
    inbound_source_cidrs = ["10.50.2.1/24"]
  }

  expect_failures = [var.inbound_source_cidrs]
}

run "reject_mixed_address_families_in_inbound_source_cidrs" {
  command = plan

  variables {
    controller_compute   = "external"
    generator_compute    = "external"
    inbound_source_cidrs = ["10.50.2.0/24", "2001:db8::/32"]
  }

  expect_failures = [var.inbound_source_cidrs]
}

run "reject_non_canonical_application_proxy_cidr" {
  command = plan

  variables {
    controller_compute      = "external"
    generator_compute       = "external"
    application_proxy_cidrs = ["10.50.1.10/24"]
  }

  expect_failures = [var.application_proxy_cidrs]
}

run "reject_mixed_address_families_in_application_proxy_cidrs" {
  command = plan

  variables {
    controller_compute      = "external"
    generator_compute       = "external"
    application_proxy_cidrs = ["10.50.1.10/32", "2001:db8::1/128"]
  }

  expect_failures = [var.application_proxy_cidrs]
}

run "reject_non_canonical_pe_allowed_source_cidr" {
  command = plan

  variables {
    controller_compute                    = "external"
    generator_compute                     = "external"
    private_endpoint_allowed_source_cidrs = ["10.50.9.5/24"]
  }

  expect_failures = [var.private_endpoint_allowed_source_cidrs]
}

run "reject_mixed_address_families_in_pe_allowed_source_cidrs" {
  command = plan

  variables {
    controller_compute                    = "external"
    generator_compute                     = "external"
    private_endpoint_allowed_source_cidrs = ["10.50.9.0/24", "2001:db8::/48"]
  }

  expect_failures = [var.private_endpoint_allowed_source_cidrs]
}

run "reject_non_canonical_ipv6_inbound_source_cidr" {
  command = plan

  variables {
    controller_compute   = "external"
    generator_compute    = "external"
    inbound_source_cidrs = ["2001:db8::1/32"]
  }

  expect_failures = [var.inbound_source_cidrs]
}

run "reject_leading_zero_ipv6_prefix_in_inbound_source_cidrs" {
  command = plan

  variables {
    controller_compute   = "external"
    generator_compute    = "external"
    inbound_source_cidrs = ["2001:db8::/032"]
  }

  expect_failures = [var.inbound_source_cidrs]
}

run "allow_non_rfc5952_ipv6_and_null_cidr_lists" {
  command = plan

  variables {
    controller_compute                    = "external"
    generator_compute                     = "external"
    inbound_source_cidrs                  = ["2001:0db8::/32", "2001:0db8:0:0:0:0:0:0/32"]
    application_proxy_cidrs               = null
    private_endpoint_allowed_source_cidrs = null
  }

  assert {
    condition     = var.inbound_source_cidrs == tolist(["2001:0db8::/32", "2001:0db8:0:0:0:0:0:0/32"]) && length(var.application_proxy_cidrs) == 0 && length(var.private_endpoint_allowed_source_cidrs) == 0
    error_message = "Valid non-RFC-5952/uncompressed IPv6 CIDRs must pass and explicit null CIDR lists must default to empty lists."
  }
}

run "reject_hub_link_name_over_80_chars" {
  command = plan

  plan_options {
    target = [azurerm_private_dns_zone_virtual_network_link.hub_links]
  }

  variables {
    controller_compute = "external"
    generator_compute  = "external"
    network_mode       = "private"
    prefix             = "apexload"
    environment        = "very-long-production-environment-name-for-test"
    private_dns_vnet_link_ids = {
      "hub-resolver-link-key-1234567890" = "/subscriptions/00000000-0000-0000-0000-000000000003/resourceGroups/dns-rg/providers/Microsoft.Network/virtualNetworks/dns-hub-vnet"
    }
  }

  expect_failures = [azurerm_private_dns_zone_virtual_network_link.hub_links]
}
