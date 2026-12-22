locals {
  create_egress_route_table = local.private_network_enabled && local.aks_enabled && var.aks_outbound_type == "userDefinedRouting" && var.egress_firewall_private_ip != null && (
    local.create_aks_system_subnet || local.create_aks_generator_subnet
  )
  pe_controller_ports = compact(concat(["5432", local.redis_nsg_port, "443"], local.effective_azure_files_pe_enabled ? ["445"] : [], var.eventhubs_enabled ? ["5671", "9093"] : []))
  pe_generator_ports  = compact(concat(["443"], var.eventhubs_enabled ? ["5671", "9093"] : []))
  pe_aks_system_ports = var.controller_compute == "aks" ? local.pe_controller_ports : local.pe_generator_ports
  pe_aca_ports        = var.controller_compute == "container_apps" ? local.pe_controller_ports : local.pe_generator_ports
  aks_intra_prefixes  = compact(concat(var.aks_system_subnet_prefixes, var.generator_compute == "aks" ? var.aks_generator_subnet_prefixes : []))
}

# Route table sending AKS node egress through the customer Bastion/NVA firewall
# when using userDefinedRouting on Terraform-managed AKS subnets. Private
# Endpoint /32 system routes automatically take precedence over 0.0.0.0/0.
resource "azurerm_route_table" "aks_egress" {
  count               = local.create_egress_route_table ? 1 : 0
  name                = "${local.name}-aks-egress-rt"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  tags                = local.tags

  route {
    name                   = "default-to-bastion-firewall"
    address_prefix         = "0.0.0.0/0"
    next_hop_type          = "VirtualAppliance"
    next_hop_in_ip_address = var.egress_firewall_private_ip
  }
}

resource "azurerm_subnet_route_table_association" "aks_system" {
  count          = local.create_egress_route_table && local.create_aks_system_subnet ? 1 : 0
  subnet_id      = azurerm_subnet.aks_system[0].id
  route_table_id = azurerm_route_table.aks_egress[0].id
  depends_on     = [azurerm_subnet_network_security_group_association.aks_system]
}

resource "azurerm_subnet_route_table_association" "aks_generators" {
  count          = local.create_egress_route_table && local.create_aks_generator_subnet ? 1 : 0
  subnet_id      = azurerm_subnet.aks_generators[0].id
  route_table_id = azurerm_route_table.aks_egress[0].id
  depends_on     = [azurerm_subnet_network_security_group_association.aks_generators]
}

# Managed NSG for the AKS system node pool subnet. Rules use standalone
# azurerm_network_security_rule resources so Terraform does not overwrite
# cloud-provider-azure k8s-azure-* LoadBalancer rules on subsequent applies.
# Azure's default 65000/65001 outbound rules remain intact so 168.63.129.16,
# Bastion UDR FQDNs, and Cilium overlay traffic are not blocked; egress
# filtering lives on the Bastion firewall UDR and Kubernetes NetworkPolicy,
# while azurerm_network_security_group.private_endpoints enforces 4096 deny.
resource "azurerm_network_security_group" "aks_system" {
  count               = local.manage_nsgs && local.create_aks_system_subnet ? 1 : 0
  name                = "${local.name}-aks-system-nsg"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  tags                = local.tags
}

resource "azurerm_network_security_rule" "aks_system_allow_customer_inbound" {
  count                       = local.manage_nsgs && local.create_aks_system_subnet && length(var.inbound_source_cidrs) > 0 ? 1 : 0
  name                        = "allow-customer-inbound"
  priority                    = 100
  direction                   = "Inbound"
  access                      = "Allow"
  protocol                    = "Tcp"
  source_port_range           = "*"
  destination_port_ranges     = var.inbound_destination_ports
  source_address_prefixes     = var.inbound_source_cidrs
  destination_address_prefix  = "*"
  resource_group_name         = azurerm_resource_group.main.name
  network_security_group_name = azurerm_network_security_group.aks_system[0].name
}

# Azure's default priority 65001 AllowAzureLoadBalancerInBound rule permits LB probes.
resource "azurerm_network_security_rule" "aks_system_allow_intra_aks_inbound" {
  count                        = local.manage_nsgs && local.create_aks_system_subnet ? 1 : 0
  name                         = "allow-intra-aks-inbound"
  priority                     = 120
  direction                    = "Inbound"
  access                       = "Allow"
  protocol                     = "*"
  source_port_range            = "*"
  destination_port_range       = "*"
  source_address_prefixes      = local.aks_intra_prefixes
  destination_address_prefixes = var.aks_system_subnet_prefixes
  resource_group_name          = azurerm_resource_group.main.name
  network_security_group_name  = azurerm_network_security_group.aks_system[0].name
}

resource "azurerm_network_security_rule" "aks_system_allow_outbound_private_endpoints" {
  count                        = local.manage_nsgs && local.create_aks_system_subnet ? 1 : 0
  name                         = "allow-outbound-private-endpoints"
  priority                     = 100
  direction                    = "Outbound"
  access                       = "Allow"
  protocol                     = "Tcp"
  source_port_range            = "*"
  destination_port_ranges      = local.pe_aks_system_ports
  source_address_prefix        = "*"
  destination_address_prefixes = var.private_endpoint_subnet_prefixes
  resource_group_name          = azurerm_resource_group.main.name
  network_security_group_name  = azurerm_network_security_group.aks_system[0].name
}

resource "azurerm_network_security_rule" "aks_system_allow_outbound_app_proxy" {
  count                        = local.manage_nsgs && local.create_aks_system_subnet && length(var.application_proxy_cidrs) > 0 ? 1 : 0
  name                         = "allow-outbound-app-proxy"
  priority                     = 110
  direction                    = "Outbound"
  access                       = "Allow"
  protocol                     = "Tcp"
  source_port_range            = "*"
  destination_port_ranges      = var.application_proxy_ports
  source_address_prefix        = "*"
  destination_address_prefixes = var.application_proxy_cidrs
  resource_group_name          = azurerm_resource_group.main.name
  network_security_group_name  = azurerm_network_security_group.aks_system[0].name
}

resource "azurerm_subnet_network_security_group_association" "aks_system" {
  count                     = local.manage_nsgs && local.create_aks_system_subnet ? 1 : 0
  subnet_id                 = azurerm_subnet.aks_system[0].id
  network_security_group_id = azurerm_network_security_group.aks_system[0].id

  depends_on = [
    azurerm_network_security_rule.aks_system_allow_customer_inbound,
    azurerm_network_security_rule.aks_system_allow_intra_aks_inbound,
    azurerm_network_security_rule.aks_system_allow_outbound_private_endpoints,
    azurerm_network_security_rule.aks_system_allow_outbound_app_proxy,
  ]
}

# Managed NSG for the AKS generator node pool subnet. Rules use standalone
# azurerm_network_security_rule resources to avoid overwriting CCM rules.
resource "azurerm_network_security_group" "aks_generators" {
  count               = local.manage_nsgs && local.create_aks_generator_subnet ? 1 : 0
  name                = "${local.name}-aks-generators-nsg"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  tags                = local.tags
}

resource "azurerm_network_security_rule" "aks_generators_allow_customer_inbound" {
  count                       = local.manage_nsgs && local.create_aks_generator_subnet && var.inbound_allow_generator_subnet && length(var.inbound_source_cidrs) > 0 ? 1 : 0
  name                        = "allow-customer-inbound"
  priority                    = 100
  direction                   = "Inbound"
  access                      = "Allow"
  protocol                    = "Tcp"
  source_port_range           = "*"
  destination_port_ranges     = var.inbound_destination_ports
  source_address_prefixes     = var.inbound_source_cidrs
  destination_address_prefix  = "*"
  resource_group_name         = azurerm_resource_group.main.name
  network_security_group_name = azurerm_network_security_group.aks_generators[0].name
}

# Azure's default priority 65001 AllowAzureLoadBalancerInBound rule permits LB probes.
resource "azurerm_network_security_rule" "aks_generators_allow_intra_aks_inbound" {
  count                        = local.manage_nsgs && local.create_aks_generator_subnet ? 1 : 0
  name                         = "allow-intra-aks-inbound"
  priority                     = 120
  direction                    = "Inbound"
  access                       = "Allow"
  protocol                     = "*"
  source_port_range            = "*"
  destination_port_range       = "*"
  source_address_prefixes      = local.aks_intra_prefixes
  destination_address_prefixes = var.aks_generator_subnet_prefixes
  resource_group_name          = azurerm_resource_group.main.name
  network_security_group_name  = azurerm_network_security_group.aks_generators[0].name
}

resource "azurerm_network_security_rule" "aks_generators_allow_outbound_private_endpoints" {
  count                        = local.manage_nsgs && local.create_aks_generator_subnet ? 1 : 0
  name                         = "allow-outbound-private-endpoints"
  priority                     = 100
  direction                    = "Outbound"
  access                       = "Allow"
  protocol                     = "Tcp"
  source_port_range            = "*"
  destination_port_ranges      = local.pe_generator_ports
  source_address_prefix        = "*"
  destination_address_prefixes = var.private_endpoint_subnet_prefixes
  resource_group_name          = azurerm_resource_group.main.name
  network_security_group_name  = azurerm_network_security_group.aks_generators[0].name
}

resource "azurerm_network_security_rule" "aks_generators_allow_outbound_app_proxy" {
  count                        = local.manage_nsgs && local.create_aks_generator_subnet && length(var.application_proxy_cidrs) > 0 ? 1 : 0
  name                         = "allow-outbound-app-proxy"
  priority                     = 110
  direction                    = "Outbound"
  access                       = "Allow"
  protocol                     = "Tcp"
  source_port_range            = "*"
  destination_port_ranges      = var.application_proxy_ports
  source_address_prefix        = "*"
  destination_address_prefixes = var.application_proxy_cidrs
  resource_group_name          = azurerm_resource_group.main.name
  network_security_group_name  = azurerm_network_security_group.aks_generators[0].name
}

resource "azurerm_subnet_network_security_group_association" "aks_generators" {
  count                     = local.manage_nsgs && local.create_aks_generator_subnet ? 1 : 0
  subnet_id                 = azurerm_subnet.aks_generators[0].id
  network_security_group_id = azurerm_network_security_group.aks_generators[0].id

  depends_on = [
    azurerm_network_security_rule.aks_generators_allow_customer_inbound,
    azurerm_network_security_rule.aks_generators_allow_intra_aks_inbound,
    azurerm_network_security_rule.aks_generators_allow_outbound_private_endpoints,
    azurerm_network_security_rule.aks_generators_allow_outbound_app_proxy,
  ]
}

# Managed NSG for the Private Endpoints subnet. Enforced via
# private_endpoint_network_policies = "NetworkSecurityGroupEnabled".
resource "azurerm_network_security_group" "private_endpoints" {
  count               = local.manage_nsgs && local.create_private_endpoints_subnet ? 1 : 0
  name                = "${local.name}-pe-nsg"
  resource_group_name = azurerm_resource_group.main.name
  location            = azurerm_resource_group.main.location
  tags                = local.tags

  dynamic "security_rule" {
    for_each = local.aks_enabled ? [1] : []
    content {
      name                       = "allow-aks-system-to-pe"
      priority                   = 100
      direction                  = "Inbound"
      access                     = "Allow"
      protocol                   = "Tcp"
      source_port_range          = "*"
      destination_port_ranges    = local.pe_aks_system_ports
      source_address_prefixes    = var.aks_system_subnet_prefixes
      destination_address_prefix = "*"
    }
  }

  dynamic "security_rule" {
    for_each = var.generator_compute == "aks" ? [1] : []
    content {
      name                       = "allow-aks-generators-to-pe"
      priority                   = 110
      direction                  = "Inbound"
      access                     = "Allow"
      protocol                   = "Tcp"
      source_port_range          = "*"
      destination_port_ranges    = local.pe_generator_ports
      source_address_prefixes    = var.aks_generator_subnet_prefixes
      destination_address_prefix = "*"
    }
  }

  dynamic "security_rule" {
    for_each = local.container_apps_enabled ? [1] : []
    content {
      name                       = "allow-aca-to-pe"
      priority                   = 120
      direction                  = "Inbound"
      access                     = "Allow"
      protocol                   = "Tcp"
      source_port_range          = "*"
      destination_port_ranges    = local.pe_aca_ports
      source_address_prefixes    = var.container_apps_subnet_prefixes
      destination_address_prefix = "*"
    }
  }

  dynamic "security_rule" {
    for_each = local.container_instances_enabled ? [1] : []
    content {
      name                       = "allow-aci-to-pe"
      priority                   = 130
      direction                  = "Inbound"
      access                     = "Allow"
      protocol                   = "Tcp"
      source_port_range          = "*"
      destination_port_ranges    = local.pe_generator_ports
      source_address_prefixes    = var.container_instances_subnet_prefixes
      destination_address_prefix = "*"
    }
  }

  dynamic "security_rule" {
    for_each = length(var.private_endpoint_allowed_source_cidrs) > 0 ? [1] : []
    content {
      name                       = "allow-operators-to-pe"
      priority                   = 140
      direction                  = "Inbound"
      access                     = "Allow"
      protocol                   = "Tcp"
      source_port_range          = "*"
      destination_port_ranges    = ["443", "5432"]
      source_address_prefixes    = var.private_endpoint_allowed_source_cidrs
      destination_address_prefix = "*"
    }
  }

  security_rule {
    name                       = "deny-vnet-to-pe"
    priority                   = 4096
    direction                  = "Inbound"
    access                     = "Deny"
    protocol                   = "*"
    source_port_range          = "*"
    destination_port_range     = "*"
    source_address_prefix      = "VirtualNetwork"
    destination_address_prefix = "*"
  }
}

resource "azurerm_subnet_network_security_group_association" "private_endpoints" {
  count                     = local.manage_nsgs && local.create_private_endpoints_subnet ? 1 : 0
  subnet_id                 = azurerm_subnet.private_endpoints[0].id
  network_security_group_id = azurerm_network_security_group.private_endpoints[0].id
}
