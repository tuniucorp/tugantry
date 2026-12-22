output "vpc_id" {
  description = "Created Volcengine VPC ID."
  value       = volcengine_vpc.this.id
}

output "public_subnet_id" {
  description = "Public subnet ID used by NAT Gateway and public CLB."
  value       = volcengine_subnet.public.id
}

output "private_subnet_ids" {
  description = "Private subnet IDs used by VKE nodes, VPC-CNI pods, and optional RDS."
  value       = local.private_subnet_ids
}

output "nat_gateway_eip" {
  description = "Outbound NAT Gateway public EIP address."
  value       = volcengine_eip_address.nat.eip_address
}

output "vke_cluster_id" {
  description = "VKE cluster ID."
  value       = volcengine_vke_cluster.this.id
}

output "vke_node_pool_id" {
  description = "VKE worker node pool ID."
  value       = volcengine_vke_node_pool.worker.id
}

output "tos_bucket_name" {
  description = "Provisioned Volcengine TOS bucket name (empty if enable_tos_s3 = false)."
  value       = local.effective_tos_bucket
}

output "tos_s3_endpoint" {
  description = "Volcengine TOS S3-compatible endpoint wired into tugantry-config."
  value       = var.enable_tos_s3 ? local.effective_tos_endpoint : ""
}

output "rds_private_endpoint" {
  description = "Private endpoint host:port for RDS PostgreSQL (empty when using bundled postgres.yaml)."
  value       = var.enable_rds_postgresql ? "${local.rds_private_host}:${local.rds_private_port}" : ""
}

output "cr_registry_name" {
  description = "Provisioned Volcengine CR registry instance name (empty if enable_volcengine_cr = false)."
  value       = local.effective_cr_registry_name
}

output "cr_registry_domain" {
  description = "Volcengine CR registry domain (empty if enable_volcengine_cr = false)."
  value       = local.cr_registry_domain
}

output "cr_image_registry" {
  description = "Full Volcengine CR registry/namespace image prefix (empty if enable_volcengine_cr = false)."
  value       = local.cr_image_registry
}

output "cr_registry_username" {
  description = "Volcengine CR registry login username (empty if enable_volcengine_cr = false)."
  value       = local.cr_registry_username
}

output "effective_image_registry" {
  description = "Effective container image registry prefix wired into Kustomize and tugantry-config."
  value       = module.k8s_stack.effective_image_registry
}

output "kubeconfig_path" {
  description = "Rendered kubeconfig file path (mode 0600)."
  value       = module.k8s_stack.kubeconfig_path
}

output "generated_k8s_dir" {
  description = "Rendered Kustomize overlay and secrets directory."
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

output "llm_model_secret_configured" {
  description = "Whether an independent llm_api_key was injected into tugantry-litellm-secrets / tugantry-model-secrets during Terraform apply."
  value       = module.k8s_stack.llm_model_secret_configured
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

output "admin_initial_password" {
  description = "Pre-seeded initial password for user 'admin' (bundled Keycloak when enabled, or builtin auth mode; retrieve via `tofu output -raw admin_initial_password`)."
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

output "workers_enabled" {
  description = "Whether optional modular sidecar workers are enabled."
  value       = var.enable_workers
}

output "worker_image_tag" {
  description = "Effective container image tag applied to optional worker Deployments."
  value       = module.k8s_stack.effective_worker_tag
}

output "video_library_enabled" {
  description = "Whether Video Library and Semantic Image Library are enabled."
  value       = var.enable_workers && var.enable_video_library
}

output "extension_dir" {
  description = "Configured external extension Kustomize overlay directory (empty if none)."
  value       = trimspace(var.extension_dir)
}
