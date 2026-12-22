output "kubeconfig_path" {
  value = local_sensitive_file.kubeconfig.filename
}

output "generated_k8s_dir" {
  value = local.generated_k8s_dir
}

output "public_url" {
  value = local.public_url
}

output "effective_image_registry" {
  value = local.effective_image_registry
}

output "effective_image_pull_secret_name" {
  value = local.effective_image_pull_secret_name
}

output "self_signed_https_enabled" {
  value = var.enable_self_signed_https && trimspace(var.ingress_tls_secret_name) == ""
}

output "llm_model_secret_configured" {
  value = nonsensitive(local.llm_api_key_effective != "")
}

output "effective_llm_base_url" {
  value = local.effective_llm_base_url
}

output "effective_admin_password" {
  value     = local.effective_admin_password
  sensitive = true
}

output "keycloak_enabled" {
  value = local.keycloak_enabled
}

output "keycloak_admin_url" {
  value = local.keycloak_enabled ? "${local.public_url}/auth/admin" : ""
}

output "effective_keycloak_admin_password" {
  value     = local.effective_keycloak_admin_password
  sensitive = true
}

output "effective_worker_tag" {
  value = local.effective_worker_tag
}
