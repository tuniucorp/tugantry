output "vpc_id" {
  description = "Created Alibaba Cloud VPC ID."
  value       = alicloud_vpc.this.id
}

output "public_vswitch_id" {
  description = "Public VSwitch ID used by Enhanced NAT Gateway."
  value       = alicloud_vswitch.public.id
}

output "private_vswitch_ids" {
  description = "Private VSwitch IDs used by ACK worker nodes and optional RDS."
  value       = local.private_vswitch_ids
}

output "pod_vswitch_ids" {
  description = "Dedicated Pod VSwitch IDs used by Terway ENIIP pods."
  value       = local.pod_vswitch_ids
}

output "nat_gateway_eip" {
  description = "Outbound NAT Gateway public EIP address."
  value       = alicloud_eip_address.nat.ip_address
}

output "ack_cluster_id" {
  description = "ACK Managed cluster ID."
  value       = alicloud_cs_managed_kubernetes.this.id
}

output "ack_node_pool_id" {
  description = "ACK worker node pool ID."
  value       = alicloud_cs_kubernetes_node_pool.worker.node_pool_id
}

output "oss_bucket_name" {
  description = "Provisioned Alibaba Cloud OSS bucket name (empty if enable_oss_s3 = false)."
  value       = local.effective_oss_bucket
}

output "oss_s3_endpoint" {
  description = "Alibaba Cloud OSS S3-compatible endpoint wired into tugantry-config."
  value       = var.enable_oss_s3 ? local.effective_oss_endpoint : ""
}

output "rds_private_endpoint" {
  description = "Private endpoint host:port for ApsaraDB RDS PostgreSQL (empty when using bundled postgres.yaml)."
  value       = var.enable_rds_postgresql ? "${local.rds_private_host}:${local.rds_private_port}" : ""
}

output "cr_instance_id" {
  description = "Provisioned Alibaba Cloud ACR Enterprise instance ID (empty if enable_alicloud_cr = false)."
  value       = var.enable_alicloud_cr ? alicloud_cr_ee_instance.this[0].id : ""
}

output "cr_instance_name" {
  description = "Provisioned Alibaba Cloud ACR Enterprise instance name (empty if enable_alicloud_cr = false)."
  value       = local.effective_cr_instance_name
}

output "cr_registry_domain" {
  description = "Alibaba Cloud ACR VPC domain used by ACK pods (empty if enable_alicloud_cr = false)."
  value       = local.cr_registry_domain
}

output "cr_registry_public_domain" {
  description = "Alibaba Cloud ACR public domain used by Jenkins/CI outside VPC (empty if enable_alicloud_cr = false)."
  value       = local.cr_registry_public_domain
}

output "cr_image_registry" {
  description = "Full Alibaba Cloud ACR VPC registry/namespace prefix (empty if enable_alicloud_cr = false)."
  value       = local.cr_image_registry
}

output "cr_public_image_registry" {
  description = "Full Alibaba Cloud ACR public registry/namespace prefix for Jenkins pushes (empty if enable_alicloud_cr = false)."
  value       = var.enable_alicloud_cr ? "${local.cr_registry_public_domain}/${var.cr_namespace_name}" : ""
}

output "cr_registry_username" {
  description = "Alibaba Cloud ACR registry login username (empty if enable_alicloud_cr = false)."
  value       = local.cr_registry_username
}

output "cr_registry_password" {
  description = "Alibaba Cloud ACR registry login password (retrieve via `tofu output -raw cr_registry_password`)."
  value       = local.effective_cr_password
  sensitive   = true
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
  description = "Pre-seeded initial password for user 'admin' (retrieve via `tofu output -raw admin_initial_password`)."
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
