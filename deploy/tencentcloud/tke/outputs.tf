output "region" {
  description = "Tencent Cloud region where TuGantry TKE infrastructure was provisioned."
  value       = var.region
}

output "vpc_id" {
  description = "VPC ID."
  value       = tencentcloud_vpc.this.id
}

output "cluster_id" {
  description = "TKE cluster ID."
  value       = tencentcloud_kubernetes_cluster.this.id
}

output "cluster_external_endpoint" {
  description = "TKE kube-apiserver public endpoint (when cluster_public_access=true)."
  value       = tencentcloud_kubernetes_cluster_endpoint.this.cluster_external_endpoint
}

output "cluster_intranet_endpoint" {
  description = "TKE kube-apiserver intranet endpoint."
  value       = tencentcloud_kubernetes_cluster_endpoint.this.pgw_endpoint
}

output "kubeconfig_path" {
  description = "Local path to the rendered kubeconfig file."
  value       = module.k8s_stack.kubeconfig_path
}

output "k8s_kustomize_dir" {
  description = "Local path to the rendered Kustomize overlay directory."
  value       = module.k8s_stack.generated_k8s_dir
}

output "public_url" {
  description = "Configured TuGantry PUBLIC_URL."
  value       = module.k8s_stack.public_url
}

output "self_signed_https_enabled" {
  description = "Whether local self-signed HTTPS certificate generation is enabled."
  value       = module.k8s_stack.self_signed_https_enabled
}

output "auth_mode" {
  description = "Configured TuGantry AUTH_MODE."
  value       = var.auth_mode
}

output "initial_admin_password" {
  description = "Pre-seeded initial password for TuGantry user 'admin' (bundled Keycloak when enabled, or builtin auth mode)."
  value       = module.k8s_stack.effective_admin_password
  sensitive   = true
}

output "keycloak_enabled" {
  description = "Whether the bundled in-cluster Keycloak IdP is enabled."
  value       = module.k8s_stack.keycloak_enabled
}

output "keycloak_admin_url" {
  description = "Keycloak Admin Console base URL when bundled Keycloak is enabled."
  value       = module.k8s_stack.keycloak_admin_url
}

output "keycloak_admin_password" {
  description = "Bootstrap administrator password for Keycloak Admin Console (user 'kcadmin' at /auth/admin)."
  value       = module.k8s_stack.effective_keycloak_admin_password
  sensitive   = true
}

output "cos_bucket" {
  description = "Provisioned private COS bucket name (when enable_cos_bucket=true)."
  value       = var.enable_cos_bucket ? tencentcloud_cos_bucket.media[0].bucket : ""
}

output "cos_endpoint" {
  description = "Configured COS S3 endpoint."
  value       = var.enable_cos_bucket ? local.cos_endpoint_effective : ""
}

output "postgres_endpoint" {
  description = "Managed TencentDB for PostgreSQL private endpoint (when enable_managed_postgres=true)."
  value       = var.enable_managed_postgres ? "${local.managed_pg_host}:${local.managed_pg_port}" : ""
}

output "tcr_instance_id" {
  description = "Managed TCR instance ID (when enable_managed_cr=true)."
  value       = var.enable_managed_cr ? tencentcloud_tcr_instance.this[0].id : ""
}

output "tcr_image_registry" {
  description = "Effective container registry prefix used by TuGantry Pods."
  value       = module.k8s_stack.effective_image_registry
}

output "tcr_pull_username" {
  description = "TCR pull/push token username (when enable_managed_cr=true)."
  value       = var.enable_managed_cr ? tencentcloud_tcr_token.this[0].user_name : ""
  sensitive   = true
}

output "tcr_pull_token" {
  description = "TCR pull/push token password (when enable_managed_cr=true)."
  value       = var.enable_managed_cr ? tencentcloud_tcr_token.this[0].token : ""
  sensitive   = true
}

output "litellm_enabled" {
  description = "Whether the bundled in-cluster LiteLLM Proxy is enabled."
  value       = var.enable_litellm
}

output "litellm_gateway_url" {
  description = "Effective LiteLLM / LLM gateway URL configured for tugantry-backend."
  value       = module.k8s_stack.effective_llm_base_url
}

output "runtime_image_cache_enabled" {
  description = "Whether the node runtime/browser image pre-warming DaemonSet is enabled."
  value       = var.enable_runtime_image_cache
}

output "extension_dir" {
  description = "Configured external extension Kustomize overlay directory (empty if none)."
  value       = trimspace(var.extension_dir)
}
