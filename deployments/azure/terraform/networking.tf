locals {
  create_vnet                       = local.private_network_enabled && !local.byo_vnet
  create_aks_system_subnet          = local.create_vnet && local.aks_enabled && var.existing_aks_system_subnet_id == null
  create_aks_generator_subnet       = local.create_vnet && var.generator_compute == "aks" && var.existing_aks_generator_subnet_id == null
  create_container_apps_subnet      = local.create_vnet && local.container_apps_enabled && var.existing_aca_infra_subnet_id == null
  create_container_instances_subnet = local.create_vnet && local.container_instances_enabled && var.existing_aci_generator_subnet_id == null
  create_private_endpoints_subnet   = local.create_vnet && var.existing_private_endpoints_subnet_id == null

  any_existing_subnet_set = (
    var.existing_aks_system_subnet_id != null ||
    var.existing_aks_generator_subnet_id != null ||
    var.existing_private_endpoints_subnet_id != null ||
    var.existing_aca_infra_subnet_id != null ||
    var.existing_aci_generator_subnet_id != null
  )

  vnet_id                     = local.private_network_enabled ? (var.existing_vnet_id != null ? var.existing_vnet_id : try(azurerm_virtual_network.main[0].id, null)) : null
  aks_system_subnet_id        = local.private_network_enabled && local.aks_enabled ? (var.existing_aks_system_subnet_id != null ? var.existing_aks_system_subnet_id : try(azurerm_subnet.aks_system[0].id, null)) : null
  aks_generator_subnet_id     = local.private_network_enabled && var.generator_compute == "aks" ? (var.existing_aks_generator_subnet_id != null ? var.existing_aks_generator_subnet_id : try(azurerm_subnet.aks_generators[0].id, null)) : null
  aca_infra_subnet_id         = local.private_network_enabled && local.container_apps_enabled ? (var.existing_aca_infra_subnet_id != null ? var.existing_aca_infra_subnet_id : try(azurerm_subnet.container_apps[0].id, null)) : null
  aci_generator_subnet_id     = local.private_network_enabled && local.container_instances_enabled ? (var.existing_aci_generator_subnet_id != null ? var.existing_aci_generator_subnet_id : try(azurerm_subnet.container_instances[0].id, null)) : null
  private_endpoints_subnet_id = local.private_network_enabled ? (var.existing_private_endpoints_subnet_id != null ? var.existing_private_endpoints_subnet_id : try(azurerm_subnet.private_endpoints[0].id, null)) : null

  # Node subnet IDs in a form known at plan time: created subnets have no ID yet, so
  # they are matched by the end of the ID they will get.
  aks_node_subnet_id_suffixes = concat([
    coalesce(var.existing_aks_system_subnet_id, "/resourceGroups/${local.name}-rg/providers/Microsoft.Network/virtualNetworks/${local.name}-vnet/subnets/aks-system"),
    ], var.generator_compute != "aks" ? [] : [
    coalesce(var.existing_aks_generator_subnet_id, "/resourceGroups/${local.name}-rg/providers/Microsoft.Network/virtualNetworks/${local.name}-vnet/subnets/aks-generators"),
  ])

  # The registry zone serves the APEX Load registry and the bootstrap registry.
  acr_dns_zone_needed = local.effective_acr_pe_enabled || local.create_bootstrap_registry_pe

  create_postgres_dns_zone  = local.private_network_enabled && lookup(var.existing_private_dns_zone_ids, "postgres", null) == null
  create_redis_dns_zone     = local.private_network_enabled && lookup(var.existing_private_dns_zone_ids, "redis", null) == null
  create_blob_dns_zone      = local.private_network_enabled && lookup(var.existing_private_dns_zone_ids, "blob", null) == null
  create_file_dns_zone      = local.effective_azure_files_pe_enabled && lookup(var.existing_private_dns_zone_ids, "file", null) == null
  create_keyvault_dns_zone  = local.private_network_enabled && local.existing_keyvault_dns_zone_id == null
  create_acr_dns_zone       = local.acr_dns_zone_needed && lookup(var.existing_private_dns_zone_ids, "acr", null) == null
  create_eventhubs_dns_zone = local.effective_eventhubs_pe_enabled && lookup(var.existing_private_dns_zone_ids, "eventhubs", null) == null

  postgres_dns_zone_id  = local.private_network_enabled ? try(coalesce(lookup(var.existing_private_dns_zone_ids, "postgres", null), try(azurerm_private_dns_zone.postgres[0].id, null)), null) : null
  redis_dns_zone_id     = local.private_network_enabled ? try(coalesce(lookup(var.existing_private_dns_zone_ids, "redis", null), try(azurerm_private_dns_zone.redis[0].id, null)), null) : null
  blob_dns_zone_id      = local.private_network_enabled ? try(coalesce(lookup(var.existing_private_dns_zone_ids, "blob", null), try(azurerm_private_dns_zone.blob[0].id, null)), null) : null
  file_dns_zone_id      = local.effective_azure_files_pe_enabled ? try(coalesce(lookup(var.existing_private_dns_zone_ids, "file", null), try(azurerm_private_dns_zone.file[0].id, null)), null) : null
  keyvault_dns_zone_id  = local.private_network_enabled ? try(coalesce(local.existing_keyvault_dns_zone_id, try(azurerm_private_dns_zone.keyvault[0].id, null)), null) : null
  acr_dns_zone_id       = local.acr_dns_zone_needed ? try(coalesce(lookup(var.existing_private_dns_zone_ids, "acr", null), try(azurerm_private_dns_zone.acr[0].id, null)), null) : null
  eventhubs_dns_zone_id = local.effective_eventhubs_pe_enabled ? try(coalesce(lookup(var.existing_private_dns_zone_ids, "eventhubs", null), try(azurerm_private_dns_zone.eventhubs[0].id, null)), null) : null

  # Customer zones that this deployment's private endpoints use. The managed VNet
  # must be linked to each of them or its nodes cannot resolve the endpoints. The
  # "aks" zone is left out: AKS links that one to the cluster VNet itself.
  existing_dns_zone_ids_in_use = {
    for key, id in {
      postgres  = local.private_network_enabled ? lookup(var.existing_private_dns_zone_ids, "postgres", null) : null
      redis     = local.private_network_enabled ? lookup(var.existing_private_dns_zone_ids, "redis", null) : null
      blob      = local.private_network_enabled ? lookup(var.existing_private_dns_zone_ids, "blob", null) : null
      file      = local.effective_azure_files_pe_enabled ? lookup(var.existing_private_dns_zone_ids, "file", null) : null
      keyvault  = local.private_network_enabled ? local.existing_keyvault_dns_zone_id : null
      acr       = local.acr_dns_zone_needed ? lookup(var.existing_private_dns_zone_ids, "acr", null) : null
      eventhubs = local.effective_eventhubs_pe_enabled ? lookup(var.existing_private_dns_zone_ids, "eventhubs", null) : null
    } : key => id if id != null
  }
  # Azure resource IDs: /subscriptions/<2>/resourceGroups/<4>/providers/.../<8>
  existing_dns_zone_vnet_links = local.create_vnet && var.existing_private_dns_zone_vnet_links_enabled ? {
    for key, id in local.existing_dns_zone_ids_in_use : key => {
      subscription_id = split("/", id)[2]
      resource_group  = split("/", id)[4]
      zone_name       = split("/", id)[8]
    }
  } : {}

  # True when the firewall next hop is inside the managed VNet's address space.
  egress_firewall_in_vnet = var.egress_firewall_private_ip != null && anytrue([
    for cidr in var.vnet_address_space :
    try(cidrhost("${var.egress_firewall_private_ip}/${split("/", cidr)[1]}", 0) == cidrhost(cidr, 0), false)
  ])

  # Deterministic keys for extra hub/DNS-resolver VNet links on managed zones.
  managed_dns_zone_names = merge(
    local.create_postgres_dns_zone ? { postgres = var.private_dns_zone_names.postgres } : {},
    local.create_redis_dns_zone ? { redis = local.redis_private_dns_zone_name } : {},
    local.create_blob_dns_zone ? { blob = var.private_dns_zone_names.blob } : {},
    local.create_file_dns_zone ? { file = var.private_dns_zone_names.file } : {},
    local.create_keyvault_dns_zone ? { keyvault = var.private_dns_zone_names.keyvault } : {},
    local.create_acr_dns_zone ? { acr = var.private_dns_zone_names.acr } : {},
    local.create_eventhubs_dns_zone ? { eventhubs = var.private_dns_zone_names.eventhubs } : {},
  )
  hub_dns_vnet_links = merge([
    for zone_key, zone_name in local.managed_dns_zone_names : {
      for link_key, link_vnet_id in var.private_dns_vnet_link_ids :
      "${zone_key}:${link_key}" => {
        zone_key  = zone_key
        zone_name = zone_name
        link_key  = link_key
        vnet_id   = link_vnet_id
      }
    }
  ]...)
}

resource "azurerm_virtual_network" "main" {
  count               = local.create_vnet ? 1 : 0
  name                = "${local.name}-vnet"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  address_space       = var.vnet_address_space
  tags                = local.tags
}

# Optional peering between the managed VNet and the hub VNet that holds the
# customer firewall. Azure passes traffic only once both halves exist.
resource "azurerm_virtual_network_peering" "spoke_to_hub" {
  count                        = local.create_vnet && var.hub_vnet_id != null ? 1 : 0
  name                         = "${local.name}-to-hub"
  resource_group_name          = azurerm_resource_group.main.name
  virtual_network_name         = azurerm_virtual_network.main[0].name
  remote_virtual_network_id    = var.hub_vnet_id
  allow_virtual_network_access = true
  allow_forwarded_traffic      = var.hub_peering_allow_forwarded_traffic
  allow_gateway_transit        = false
  use_remote_gateways          = var.hub_peering_use_remote_gateways

  # use_remote_gateways is accepted only once the hub half offers its gateway.
  depends_on = [azurerm_virtual_network_peering.hub_to_spoke]
}

resource "azurerm_virtual_network_peering" "hub_to_spoke" {
  count                        = local.create_vnet && var.hub_vnet_id != null && var.hub_peering_create_reverse ? 1 : 0
  name                         = "hub-to-${local.name}"
  resource_group_name          = split("/", var.hub_vnet_id)[4]
  virtual_network_name         = split("/", var.hub_vnet_id)[8]
  remote_virtual_network_id    = azurerm_virtual_network.main[0].id
  allow_virtual_network_access = true
  allow_forwarded_traffic      = false
  allow_gateway_transit        = var.hub_peering_use_remote_gateways
  use_remote_gateways          = false

  lifecycle {
    precondition {
      condition     = lower(split("/", var.hub_vnet_id)[2]) == lower(data.azurerm_client_config.current.subscription_id)
      error_message = "hub_peering_create_reverse=true works only when the hub VNet is in the subscription Terraform deploys to. Set it to false and have the hub owner create the hub-to-spoke half."
    }
  }
}

resource "azurerm_subnet" "aks_system" {
  count                = local.create_aks_system_subnet ? 1 : 0
  name                 = "aks-system"
  resource_group_name  = azurerm_resource_group.main.name
  virtual_network_name = azurerm_virtual_network.main[0].name
  address_prefixes     = var.aks_system_subnet_prefixes
}

resource "azurerm_subnet" "aks_generators" {
  count                = local.create_aks_generator_subnet ? 1 : 0
  name                 = "aks-generators"
  resource_group_name  = azurerm_resource_group.main.name
  virtual_network_name = azurerm_virtual_network.main[0].name
  address_prefixes     = var.aks_generator_subnet_prefixes
}

resource "azurerm_subnet" "container_apps" {
  count                = local.create_container_apps_subnet ? 1 : 0
  name                 = "container-apps"
  resource_group_name  = azurerm_resource_group.main.name
  virtual_network_name = azurerm_virtual_network.main[0].name
  address_prefixes     = var.container_apps_subnet_prefixes

  delegation {
    name = "Microsoft.App.environments"
    service_delegation {
      name    = "Microsoft.App/environments"
      actions = ["Microsoft.Network/virtualNetworks/subnets/join/action"]
    }
  }
}

# Container Instances need their own delegation; a subnet delegated to
# Microsoft.App/environments cannot also host container groups.
resource "azurerm_subnet" "container_instances" {
  count                = local.create_container_instances_subnet ? 1 : 0
  name                 = "container-instances"
  resource_group_name  = azurerm_resource_group.main.name
  virtual_network_name = azurerm_virtual_network.main[0].name
  address_prefixes     = var.container_instances_subnet_prefixes

  delegation {
    name = "Microsoft.ContainerInstance.containerGroups"
    service_delegation {
      name    = "Microsoft.ContainerInstance/containerGroups"
      actions = ["Microsoft.Network/virtualNetworks/subnets/action"]
    }
  }
}

resource "azurerm_subnet" "private_endpoints" {
  count                             = local.create_private_endpoints_subnet ? 1 : 0
  name                              = "private-endpoints"
  resource_group_name               = azurerm_resource_group.main.name
  virtual_network_name              = azurerm_virtual_network.main[0].name
  address_prefixes                  = var.private_endpoint_subnet_prefixes
  private_endpoint_network_policies = local.manage_nsgs ? "NetworkSecurityGroupEnabled" : "Disabled"
}

resource "azurerm_private_dns_zone" "postgres" {
  count               = local.create_postgres_dns_zone ? 1 : 0
  name                = var.private_dns_zone_names.postgres
  resource_group_name = azurerm_resource_group.main.name
  tags                = local.tags
}

resource "azurerm_private_dns_zone" "redis" {
  count               = local.create_redis_dns_zone ? 1 : 0
  name                = local.redis_private_dns_zone_name
  resource_group_name = azurerm_resource_group.main.name
  tags                = local.tags
}

resource "azurerm_private_dns_zone" "blob" {
  count               = local.create_blob_dns_zone ? 1 : 0
  name                = var.private_dns_zone_names.blob
  resource_group_name = azurerm_resource_group.main.name
  tags                = local.tags
}

resource "azurerm_private_dns_zone" "file" {
  count               = local.create_file_dns_zone ? 1 : 0
  name                = var.private_dns_zone_names.file
  resource_group_name = azurerm_resource_group.main.name
  tags                = local.tags
}

resource "azurerm_private_dns_zone" "keyvault" {
  count               = local.create_keyvault_dns_zone ? 1 : 0
  name                = var.private_dns_zone_names.keyvault
  resource_group_name = azurerm_resource_group.main.name
  tags                = local.tags
}

resource "azurerm_private_dns_zone" "acr" {
  count               = local.create_acr_dns_zone ? 1 : 0
  name                = var.private_dns_zone_names.acr
  resource_group_name = azurerm_resource_group.main.name
  tags                = local.tags
}

resource "azurerm_private_dns_zone" "eventhubs" {
  count               = local.create_eventhubs_dns_zone ? 1 : 0
  name                = var.private_dns_zone_names.eventhubs
  resource_group_name = azurerm_resource_group.main.name
  tags                = local.tags
}

resource "azurerm_private_dns_zone_virtual_network_link" "postgres" {
  count                 = local.create_postgres_dns_zone ? 1 : 0
  name                  = "${local.name}-postgres"
  resource_group_name   = azurerm_resource_group.main.name
  private_dns_zone_name = azurerm_private_dns_zone.postgres[0].name
  virtual_network_id    = local.vnet_id
  registration_enabled  = false
  tags                  = local.tags
}

resource "azurerm_private_dns_zone_virtual_network_link" "redis" {
  count                 = local.create_redis_dns_zone ? 1 : 0
  name                  = "${local.name}-redis"
  resource_group_name   = azurerm_resource_group.main.name
  private_dns_zone_name = azurerm_private_dns_zone.redis[0].name
  virtual_network_id    = local.vnet_id
  registration_enabled  = false
  tags                  = local.tags
}

resource "azurerm_private_dns_zone_virtual_network_link" "blob" {
  count                 = local.create_blob_dns_zone ? 1 : 0
  name                  = "${local.name}-blob"
  resource_group_name   = azurerm_resource_group.main.name
  private_dns_zone_name = azurerm_private_dns_zone.blob[0].name
  virtual_network_id    = local.vnet_id
  registration_enabled  = false
  tags                  = local.tags
}

resource "azurerm_private_dns_zone_virtual_network_link" "file" {
  count                 = local.create_file_dns_zone ? 1 : 0
  name                  = "${local.name}-file"
  resource_group_name   = azurerm_resource_group.main.name
  private_dns_zone_name = azurerm_private_dns_zone.file[0].name
  virtual_network_id    = local.vnet_id
  registration_enabled  = false
  tags                  = local.tags
}

resource "azurerm_private_dns_zone_virtual_network_link" "keyvault" {
  count                 = local.create_keyvault_dns_zone ? 1 : 0
  name                  = "${local.name}-keyvault"
  resource_group_name   = azurerm_resource_group.main.name
  private_dns_zone_name = azurerm_private_dns_zone.keyvault[0].name
  virtual_network_id    = local.vnet_id
  registration_enabled  = false
  tags                  = local.tags
}

resource "azurerm_private_dns_zone_virtual_network_link" "acr" {
  count                 = local.create_acr_dns_zone ? 1 : 0
  name                  = "${local.name}-acr"
  resource_group_name   = azurerm_resource_group.main.name
  private_dns_zone_name = azurerm_private_dns_zone.acr[0].name
  virtual_network_id    = local.vnet_id
  registration_enabled  = false
  tags                  = local.tags
}

resource "azurerm_private_dns_zone_virtual_network_link" "eventhubs" {
  count                 = local.create_eventhubs_dns_zone ? 1 : 0
  name                  = "${local.name}-eventhubs"
  resource_group_name   = azurerm_resource_group.main.name
  private_dns_zone_name = azurerm_private_dns_zone.eventhubs[0].name
  virtual_network_id    = local.vnet_id
  registration_enabled  = false
  tags                  = local.tags
}

resource "azurerm_private_dns_zone_virtual_network_link" "hub_links" {
  for_each              = local.hub_dns_vnet_links
  name                  = "${local.name}-${each.value.zone_key}-${each.value.link_key}"
  resource_group_name   = azurerm_resource_group.main.name
  private_dns_zone_name = each.value.zone_name
  virtual_network_id    = each.value.vnet_id
  registration_enabled  = false
  tags                  = local.tags

  depends_on = [
    azurerm_private_dns_zone.postgres,
    azurerm_private_dns_zone.redis,
    azurerm_private_dns_zone.blob,
    azurerm_private_dns_zone.file,
    azurerm_private_dns_zone.keyvault,
    azurerm_private_dns_zone.acr,
    azurerm_private_dns_zone.eventhubs,
  ]

  lifecycle {
    precondition {
      condition     = length("${local.name}-${each.value.zone_key}-${each.value.link_key}") <= 80
      error_message = "Private DNS VNet link name exceeds Azure's 80-character limit; shorten prefix, environment, or the private_dns_vnet_link_ids key."
    }
  }
}

# Links from the managed VNet to customer-owned zones (existing_private_dns_zone_ids),
# created in each zone's own resource group.
resource "azurerm_private_dns_zone_virtual_network_link" "existing_zones" {
  for_each              = local.existing_dns_zone_vnet_links
  name                  = "${local.name}-${each.key}"
  resource_group_name   = each.value.resource_group
  private_dns_zone_name = each.value.zone_name
  virtual_network_id    = local.vnet_id
  registration_enabled  = false
  tags                  = local.tags

  lifecycle {
    precondition {
      condition     = lower(each.value.subscription_id) == lower(data.azurerm_client_config.current.subscription_id)
      error_message = "existing_private_dns_zone_ids[\"${each.key}\"] is in another subscription, where Terraform cannot create the VNet link. Set existing_private_dns_zone_vnet_links_enabled=false and have the zone owner link the VNet (output vnet_id) to every supplied zone."
    }
  }
}

resource "azurerm_private_endpoint" "postgres" {
  count               = local.private_network_enabled ? 1 : 0
  name                = "${local.name}-pg-pe"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  subnet_id           = local.private_endpoints_subnet_id
  tags                = local.tags

  private_service_connection {
    name                           = "${local.name}-pg"
    private_connection_resource_id = azurerm_postgresql_flexible_server.main.id
    subresource_names              = ["postgresqlServer"]
    is_manual_connection           = false
  }

  private_dns_zone_group {
    name                 = "default"
    private_dns_zone_ids = [local.postgres_dns_zone_id]
  }

  depends_on = [azurerm_subnet_network_security_group_association.private_endpoints]

  lifecycle {
    precondition {
      condition     = local.private_endpoints_subnet_id != null
      error_message = "existing_private_endpoints_subnet_id is required when existing_vnet_id is set and network_mode=\"private\"."
    }
  }
}

resource "azurerm_private_endpoint" "redis" {
  count               = local.private_network_enabled ? 1 : 0
  name                = "${local.name}-redis-pe"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  subnet_id           = local.private_endpoints_subnet_id
  tags                = local.tags

  private_service_connection {
    name                           = "${local.name}-redis"
    private_connection_resource_id = local.redis_resource_id
    subresource_names              = [local.redis_private_endpoint_group]
    is_manual_connection           = false
  }

  private_dns_zone_group {
    name                 = "default"
    private_dns_zone_ids = [local.redis_dns_zone_id]
  }

  depends_on = [azurerm_subnet_network_security_group_association.private_endpoints]

  lifecycle {
    precondition {
      condition     = local.private_endpoints_subnet_id != null
      error_message = "existing_private_endpoints_subnet_id is required when existing_vnet_id is set and network_mode=\"private\"."
    }
  }
}

resource "azurerm_private_endpoint" "blob" {
  count               = local.private_network_enabled ? 1 : 0
  name                = "${local.name}-blob-pe"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  subnet_id           = local.private_endpoints_subnet_id
  tags                = local.tags

  private_service_connection {
    name                           = "${local.name}-blob"
    private_connection_resource_id = azurerm_storage_account.main.id
    subresource_names              = ["blob"]
    is_manual_connection           = false
  }

  private_dns_zone_group {
    name                 = "default"
    private_dns_zone_ids = [local.blob_dns_zone_id]
  }

  depends_on = [azurerm_subnet_network_security_group_association.private_endpoints]

  lifecycle {
    precondition {
      condition     = local.private_endpoints_subnet_id != null
      error_message = "existing_private_endpoints_subnet_id is required when existing_vnet_id is set and network_mode=\"private\"."
    }
  }
}

resource "azurerm_private_endpoint" "file" {
  count               = local.effective_azure_files_pe_enabled ? 1 : 0
  name                = "${local.name}-file-pe"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  subnet_id           = local.private_endpoints_subnet_id
  tags                = local.tags

  private_service_connection {
    name                           = "${local.name}-file"
    private_connection_resource_id = azurerm_storage_account.main.id
    subresource_names              = ["file"]
    is_manual_connection           = false
  }

  private_dns_zone_group {
    name                 = "default"
    private_dns_zone_ids = [local.file_dns_zone_id]
  }

  depends_on = [azurerm_subnet_network_security_group_association.private_endpoints]

  lifecycle {
    precondition {
      condition     = local.private_endpoints_subnet_id != null
      error_message = "existing_private_endpoints_subnet_id is required when existing_vnet_id is set and network_mode=\"private\"."
    }
  }
}

resource "azurerm_private_endpoint" "keyvault" {
  count               = local.private_network_enabled ? 1 : 0
  name                = "${local.name}-kv-pe"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  subnet_id           = local.private_endpoints_subnet_id
  tags                = local.tags

  private_service_connection {
    name                           = "${local.name}-kv"
    private_connection_resource_id = azurerm_key_vault.main.id
    subresource_names              = ["vault"]
    is_manual_connection           = false
  }

  private_dns_zone_group {
    name                 = "default"
    private_dns_zone_ids = [local.keyvault_dns_zone_id]
  }

  depends_on = [azurerm_subnet_network_security_group_association.private_endpoints]

  lifecycle {
    precondition {
      condition     = local.private_endpoints_subnet_id != null
      error_message = "existing_private_endpoints_subnet_id is required when existing_vnet_id is set and network_mode=\"private\"."
    }
  }
}

resource "azurerm_private_endpoint" "acr" {
  count               = local.effective_acr_pe_enabled ? 1 : 0
  name                = "${local.name}-acr-pe"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  subnet_id           = local.private_endpoints_subnet_id
  tags                = local.tags

  private_service_connection {
    name                           = "${local.name}-acr"
    private_connection_resource_id = azurerm_container_registry.main.id
    subresource_names              = ["registry"]
    is_manual_connection           = false
  }

  private_dns_zone_group {
    name                 = "default"
    private_dns_zone_ids = [local.acr_dns_zone_id]
  }

  depends_on = [azurerm_subnet_network_security_group_association.private_endpoints]

  lifecycle {
    precondition {
      condition     = local.private_endpoints_subnet_id != null
      error_message = "existing_private_endpoints_subnet_id is required when existing_vnet_id is set and network_mode=\"private\"."
    }
  }
}

# Customer bootstrap registry (aks_bootstrap_container_registry_id), so nodes
# resolve it through the same privatelink.azurecr.io zone as the APEX registry.
resource "azurerm_private_endpoint" "bootstrap_registry" {
  count               = local.create_bootstrap_registry_pe ? 1 : 0
  name                = "${local.name}-bootstrap-acr-pe"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  subnet_id           = local.private_endpoints_subnet_id
  tags                = local.tags

  private_service_connection {
    name                           = "${local.name}-bootstrap-acr"
    private_connection_resource_id = local.effective_aks_bootstrap_registry_id
    subresource_names              = ["registry"]
    is_manual_connection           = false
  }

  private_dns_zone_group {
    name                 = "default"
    private_dns_zone_ids = [local.acr_dns_zone_id]
  }

  depends_on = [azurerm_subnet_network_security_group_association.private_endpoints]

  lifecycle {
    precondition {
      condition     = local.private_endpoints_subnet_id != null
      error_message = "existing_private_endpoints_subnet_id is required when existing_vnet_id is set and network_mode=\"private\"."
    }
  }
}

resource "azurerm_private_endpoint" "eventhubs" {
  count               = local.effective_eventhubs_pe_enabled ? 1 : 0
  name                = "${local.name}-eh-pe"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  subnet_id           = local.private_endpoints_subnet_id
  tags                = local.tags

  private_service_connection {
    name                           = "${local.name}-eh"
    private_connection_resource_id = azurerm_eventhub_namespace.main[0].id
    subresource_names              = ["namespace"]
    is_manual_connection           = false
  }

  private_dns_zone_group {
    name                 = "default"
    private_dns_zone_ids = [local.eventhubs_dns_zone_id]
  }

  depends_on = [azurerm_subnet_network_security_group_association.private_endpoints]

  lifecycle {
    precondition {
      condition     = local.private_endpoints_subnet_id != null
      error_message = "existing_private_endpoints_subnet_id is required when existing_vnet_id is set and network_mode=\"private\"."
    }
  }
}
