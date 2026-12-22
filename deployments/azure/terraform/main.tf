locals {
  name = "${var.prefix}-${var.environment}"
  tags = merge({
    project     = "apexload"
    environment = var.environment
    managed-by  = "terraform"
  }, var.tags)

  # Kubernetes namespace + service accounts the federated credentials trust.
  # Must match deployments/k8s/aks (namespace.yaml / serviceaccounts.yaml).
  k8s_namespace                    = "apexload"
  controller_service_account       = "apexload-controller"
  generator_service_account        = "apexload-generator"
  keda_operator_namespace          = "kube-system"
  keda_operator_service_account    = "keda-operator"
  private_network_enabled          = var.network_mode == "private"
  aks_enabled                      = var.controller_compute == "aks" || var.generator_compute == "aks"
  byo_vnet                         = var.existing_vnet_id != null
  manage_nsgs                      = coalesce(var.manage_nsgs, local.private_network_enabled && !local.byo_vnet && var.aks_outbound_type != "loadBalancer")
  effective_acr_pe_enabled         = local.private_network_enabled && var.acr_private_endpoint_enabled
  effective_acr_sku                = local.effective_acr_pe_enabled ? "Premium" : var.acr_sku
  effective_eventhubs_pe_enabled   = local.private_network_enabled && var.eventhubs_enabled
  effective_azure_files_pe_enabled = local.private_network_enabled && var.azure_files_private_endpoint_enabled
  redis_nsg_port                   = var.redis_service == "managed_redis" ? "10000" : "6380"

  existing_keyvault_dns_zone_id = try(coalesce(
    lookup(var.existing_private_dns_zone_ids, "keyvault", null),
    lookup(var.existing_private_dns_zone_ids, "vault", null)
  ), null)

  aks_http_proxy_trusted_ca_raw = replace(replace(try(trimspace(var.aks_http_proxy_config.trusted_ca), ""), "\r\n", "\n"), "\r", "\n")
  aks_http_proxy_trusted_ca_b64 = var.aks_http_proxy_config == null || local.aks_http_proxy_trusted_ca_raw == "" ? null : (
    can(regex("(?m)^[ \\t]*-----BEGIN [A-Z0-9 ]+-----[ \\t]*$", local.aks_http_proxy_trusted_ca_raw))
    ? base64encode(local.aks_http_proxy_trusted_ca_raw)
    : local.aks_http_proxy_trusted_ca_raw
  )

  effective_aks_private_dns_zone_id = var.aks_private_cluster_enabled ? try(coalesce(
    var.aks_private_dns_zone_id,
    lookup(var.existing_private_dns_zone_ids, "aks", null),
    "System"
  ), "System") : null

  effective_aks_bootstrap_registry_id = var.aks_bootstrap_artifact_source == "Cache" ? var.aks_bootstrap_container_registry_id : null

  generator_vm_capacity_by_size = {
    Standard_D4s_v5  = { cpu_millicores = 4000, memory_mib = 16384 }
    Standard_D8s_v5  = { cpu_millicores = 8000, memory_mib = 32768 }
    Standard_D16s_v5 = { cpu_millicores = 16000, memory_mib = 65536 }
    Standard_D32s_v5 = { cpu_millicores = 32000, memory_mib = 131072 }
  }
  generator_vm_capacity             = lookup(local.generator_vm_capacity_by_size, var.generator_node_vm_size, null)
  generator_schedulable_cpu_pods    = local.generator_vm_capacity == null ? 0 : floor((var.generator_node_max_count * local.generator_vm_capacity.cpu_millicores * (1 - var.generator_node_reserved_fraction)) / var.generator_pod_cpu_millicores)
  generator_schedulable_memory_pods = local.generator_vm_capacity == null ? 0 : floor((var.generator_node_max_count * local.generator_vm_capacity.memory_mib * (1 - var.generator_node_reserved_fraction)) / var.generator_pod_memory_mib)
  generator_schedulable_pods        = min(local.generator_schedulable_cpu_pods, local.generator_schedulable_memory_pods)
}

data "azurerm_client_config" "current" {}

resource "azurerm_resource_group" "main" {
  name     = "${local.name}-rg"
  location = var.location
  tags     = local.tags

  lifecycle {
    precondition {
      condition     = !(var.manage_nsgs == true && (local.byo_vnet || !local.private_network_enabled))
      error_message = "manage_nsgs=true is only supported on Terraform-managed subnets in network_mode=\"private\"; leave manage_nsgs null or false for BYO VNets or public mode."
    }
    precondition {
      condition     = local.byo_vnet || !local.any_existing_subnet_set
      error_message = "existing_*_subnet_id variables require existing_vnet_id to be set."
    }
    precondition {
      condition     = !(local.byo_vnet && var.egress_firewall_private_ip != null)
      error_message = "egress_firewall_private_ip is only used to create a route table on Terraform-managed AKS subnets; configure the UDR on your BYO subnets directly and leave egress_firewall_private_ip null."
    }
  }
}

# Suffix for resources with global DNS names (storage account, key vault, ACR).
resource "random_string" "suffix" {
  length  = 6
  lower   = true
  upper   = false
  numeric = true
  special = false
}
