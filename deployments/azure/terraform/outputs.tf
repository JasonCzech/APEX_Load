# Each output maps onto a value in deployments/k8s/aks (configmap.yaml,
# serviceaccounts.yaml, kustomization.yaml) — see deployments/k8s/aks/README.md (Azure Terraform) for the wiring.

output "resource_group_name" {
  value = azurerm_resource_group.main.name
}

output "aks_cluster_name" {
  value = try(azurerm_kubernetes_cluster.main[0].name, null)
}

output "aks_oidc_issuer_url" {
  value = try(azurerm_kubernetes_cluster.main[0].oidc_issuer_url, null)
}

output "acr_login_server" {
  description = "kustomization.yaml images newName prefix; docker push target."
  value       = azurerm_container_registry.main.login_server
}

output "workload_identity_client_id" {
  description = "Backward-compatible alias for the controller workload identity client ID."
  value       = azurerm_user_assigned_identity.apexload.client_id
}

output "controller_workload_identity_client_id" {
  description = "azure.workload.identity/client-id annotation on the controller service account."
  value       = azurerm_user_assigned_identity.apexload.client_id
}

output "generator_workload_identity_client_id" {
  description = "azure.workload.identity/client-id annotation on the generator service account."
  value       = azurerm_user_assigned_identity.generator.client_id
}

output "keda_workload_identity_client_id" {
  description = "identityId for the KEDA Azure Monitor TriggerAuthentication."
  value       = azurerm_user_assigned_identity.keda_scaler.client_id
}

output "network_mode" {
  value = var.network_mode
}

output "postgres_fqdn" {
  value = azurerm_postgresql_flexible_server.main.fqdn
}

output "apexload_database_url" {
  description = "APEXLOAD_DATABASE_URL for the apexload-data-platform Secret."
  value       = "postgres://${var.postgres_admin_login}:${random_password.postgres.result}@${azurerm_postgresql_flexible_server.main.fqdn}:5432/${azurerm_postgresql_flexible_server_database.apexload.name}?sslmode=require"
  sensitive   = true
}

output "apexload_redis_url" {
  description = "APEXLOAD_REDIS_URL for the apexload-data-platform Secret (TLS port)."
  value       = "rediss://:${local.redis_access_key}@${local.redis_hostname}:${local.redis_port}/0"
  sensitive   = true
}

output "storage_account_name" {
  description = "AZURE_STORAGE_ACCOUNT in the apexload-data-platform ConfigMap."
  value       = azurerm_storage_account.main.name
}

output "archive_container_name" {
  description = "APEXLOAD_ARCHIVE_CONTAINER in the apexload-data-platform ConfigMap."
  value       = azurerm_storage_container.archives.name
}

output "key_vault_url" {
  description = "APEXLOAD_AZURE_KEY_VAULT_URL in the apexload-data-platform ConfigMap."
  value       = azurerm_key_vault.main.vault_uri
}

output "eventhubs_namespace" {
  description = "APEXLOAD_EVENTHUBS_NAMESPACE (FQDN) for the data-platform ConfigMap; null when eventhubs_enabled=false."
  value       = var.eventhubs_enabled ? "${azurerm_eventhub_namespace.main[0].name}.servicebus.windows.net" : null
}

output "eventhubs_name" {
  description = "Event hub name for config.eventhubs.event_hub; null when eventhubs_enabled=false."
  value       = var.eventhubs_enabled ? azurerm_eventhub.main[0].name : null
}

output "kubeconfig_command" {
  value = local.aks_enabled ? "az aks get-credentials --resource-group ${azurerm_resource_group.main.name} --name ${azurerm_kubernetes_cluster.main[0].name}" : null
}

output "vnet_id" {
  value = local.vnet_id
}

output "aks_system_subnet_id" {
  value = local.aks_system_subnet_id
}

output "aks_generator_subnet_id" {
  value = local.aks_generator_subnet_id
}

output "private_endpoints_subnet_id" {
  value = local.private_endpoints_subnet_id
}

output "egress_route_table_id" {
  value = try(azurerm_route_table.aks_egress[0].id, null)
}

output "acr_private_endpoint_id" {
  value = try(azurerm_private_endpoint.acr[0].id, null)
}

output "eventhubs_private_endpoint_id" {
  value = try(azurerm_private_endpoint.eventhubs[0].id, null)
}

output "azure_files_private_endpoint_id" {
  value = try(azurerm_private_endpoint.file[0].id, null)
}

output "aks_control_plane_identity" {
  description = "Cluster (control-plane) identity type and principal ID; null when AKS is not deployed."
  value = local.aks_enabled ? {
    type         = local.aks_control_plane_identity_type
    principal_id = local.aks_control_plane_user_assigned ? local.aks_control_plane_user_assigned_principal_id : try(azurerm_kubernetes_cluster.main[0].identity[0].principal_id, null)
  } : null
}

output "aks_control_plane_required_role_assignments" {
  description = "Roles the cluster's identities need, by scope: the control-plane identity, and with aks_bootstrap_container_registry_id also the kubelet identity. managed_by_terraform=false means someone else must grant them to principal_id before an internal load balancer, customer DNS zone, or customer bootstrap registry works. principal_id is null for an identity that AKS creates with the cluster: see aks_control_plane_identity and aks_kubelet_identity. Available before the cluster exists (see aks_manage_network_role_assignments)."
  value = local.aks_enabled ? merge(
    {
      for key, item in local.aks_control_plane_role_scopes : key => {
        identity             = "control-plane"
        principal_id         = local.aks_control_plane_user_assigned_principal_id
        scope                = item.scope
        role                 = item.role
        managed_by_terraform = local.aks_manage_network_role_assignments
      }
    },
    local.effective_aks_bootstrap_registry_id != null ? {
      bootstrap-registry-pull = {
        identity             = "kubelet"
        principal_id         = local.aks_kubelet_identity_enabled ? local.aks_kubelet_identity.principal_id : null
        scope                = local.effective_aks_bootstrap_registry_id
        role                 = var.aks_bootstrap_registry_pull_role
        managed_by_terraform = local.aks_manage_bootstrap_registry_pull
      }
    } : {}
  ) : {}
}

output "aks_kubelet_identity" {
  description = "Kubelet identity in effect: whether it was created before the cluster (pre_created) and its principal ID; null when AKS is not deployed."
  value = local.aks_enabled ? {
    pre_created  = local.aks_kubelet_identity_enabled
    principal_id = local.aks_kubelet_identity_enabled ? local.aks_kubelet_identity.principal_id : try(azurerm_kubernetes_cluster.main[0].kubelet_identity[0].object_id, null)
  } : null
}

output "hub_peering_id" {
  description = "Spoke-to-hub peering. It carries traffic only once the hub-to-spoke half exists too."
  value       = try(azurerm_virtual_network_peering.spoke_to_hub[0].id, null)
}

output "aks_bootstrap_registry_private_endpoint_id" {
  value = try(azurerm_private_endpoint.bootstrap_registry[0].id, null)
}
