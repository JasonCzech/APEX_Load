resource "azurerm_container_registry" "main" {
  name                          = "${var.prefix}${var.environment}${random_string.suffix.result}"
  resource_group_name           = azurerm_resource_group.main.name
  location                      = azurerm_resource_group.main.location
  sku                           = local.effective_acr_sku
  admin_enabled                 = false
  public_network_access_enabled = !local.effective_acr_pe_enabled
  tags                          = local.tags
}

# Nodes pull images with the kubelet identity — no imagePullSecrets needed.
resource "azurerm_role_assignment" "aks_acr_pull" {
  count                = local.aks_enabled ? 1 : 0
  scope                = azurerm_container_registry.main.id
  role_definition_name = "AcrPull"
  principal_id         = azurerm_kubernetes_cluster.main[0].kubelet_identity[0].object_id
  # Creation-only; see the note in identity.tf.
  skip_service_principal_aad_check = true

  lifecycle {
    ignore_changes = [skip_service_principal_aad_check]
  }
}

moved {
  from = azurerm_role_assignment.aks_acr_pull
  to   = azurerm_role_assignment.aks_acr_pull[0]
}
