resource "random_password" "node_ssh" {
  length           = 16
  special          = true
  override_special = "!@#%*-_=+"
  min_lower        = 2
  min_upper        = 2
  min_numeric      = 2
  min_special      = 1
}

locals {
  worker_node_pool_raw  = "${var.name_prefix}-workers"
  worker_node_pool_name = substr(local.worker_node_pool_raw, 0, min(length(local.worker_node_pool_raw), 25))
  service_cidr_prefix   = tonumber(split("/", var.service_cidr)[1])
  cluster_max_services  = pow(2, 32 - local.service_cidr_prefix)
}

resource "tencentcloud_kubernetes_cluster" "this" {
  cluster_name               = "${var.name_prefix}-tke"
  cluster_desc               = "TuGantry multi-tenant Kubernetes cluster (OpenTofu managed)"
  vpc_id                     = tencentcloud_vpc.this.id
  cluster_deploy_type        = "MANAGED_CLUSTER"
  cluster_version            = var.kubernetes_version
  cluster_level              = var.cluster_level
  auto_upgrade_cluster_level = var.auto_upgrade_cluster_level
  container_runtime          = "containerd"
  cluster_ipvs               = true
  network_type               = var.network_type
  cluster_cidr               = var.network_type == "GR" ? var.pod_cidr : null
  service_cidr               = var.service_cidr
  cluster_max_service_num    = local.cluster_max_services
  eni_subnet_ids             = var.network_type == "VPC-CNI" ? local.private_subnet_ids : null
  vpc_cni_type               = var.network_type == "VPC-CNI" ? var.vpc_cni_type : null
  cluster_max_pod_num        = var.max_pods_per_node
  deletion_protection        = var.delete_protection_enabled
  instance_delete_mode       = "terminate"
  tags                       = var.tags

  # Keep retained user workspace CBS volumes if the cluster is destroyed when deletion_protection=true,
  # or allow explicit cleanup in disposable test clusters when delete_protection_enabled=false.
  resource_delete_options {
    resource_type = "CBS"
    delete_mode   = var.delete_protection_enabled ? "retain" : "terminate"
  }
}

resource "tencentcloud_kubernetes_node_pool" "worker" {
  cluster_id               = tencentcloud_kubernetes_cluster.this.id
  name                     = local.worker_node_pool_name
  vpc_id                   = tencentcloud_vpc.this.id
  subnet_ids               = local.private_subnet_ids
  min_size                 = var.node_min_count
  max_size                 = var.node_max_count
  enable_auto_scale        = var.node_enable_auto_scale
  desired_capacity         = var.node_enable_auto_scale ? null : var.node_desired_count
  wait_node_ready          = var.node_enable_auto_scale ? null : true
  delete_keep_instance     = false
  deletion_protection      = var.delete_protection_enabled
  scaling_mode             = "CLASSIC_SCALING"
  multi_zone_subnet_policy = "PRIORITY"
  node_os                  = var.node_os
  labels = {
    "tugantry.io/pool" = "worker"
  }
  tags = var.tags

  auto_scaling_config {
    instance_type              = var.node_instance_type
    backup_instance_types      = length(var.node_backup_instance_types) > 0 ? var.node_backup_instance_types : null
    instance_charge_type       = "POSTPAID_BY_HOUR"
    system_disk_type           = var.node_system_disk_type
    system_disk_size           = var.node_system_disk_size
    public_ip_assigned         = false
    internet_max_bandwidth_out = 0
    orderly_security_group_ids = [tencentcloud_security_group.cluster.id]
    key_ids                    = length(var.node_ssh_key_ids) > 0 ? var.node_ssh_key_ids : null
    password                   = length(var.node_ssh_key_ids) == 0 ? random_password.node_ssh.result : null
  }
}

resource "tencentcloud_kubernetes_cluster_endpoint" "this" {
  cluster_id                      = tencentcloud_kubernetes_cluster.this.id
  cluster_internet                = var.cluster_public_access
  cluster_internet_security_group = var.cluster_public_access ? tencentcloud_security_group.apiserver.id : null
  extensive_parameters = var.cluster_public_access ? jsonencode({
    AddressIPVersion = "IPV4"
    InternetAccessible = {
      InternetChargeType      = "TRAFFIC_POSTPAID_BY_HOUR"
      InternetMaxBandwidthOut = var.api_server_public_bandwidth_mbps
    }
  }) : null
  cluster_intranet                = true
  cluster_intranet_subnet_id      = local.private_subnet_ids[0]
  cluster_intranet_security_group = tencentcloud_security_group.cluster.id

  depends_on = [
    tencentcloud_kubernetes_node_pool.worker,
    tencentcloud_security_group_rule.apiserver_public_https,
    tencentcloud_security_group_rule.apiserver_public_6443,
  ]
}

resource "tencentcloud_kubernetes_addon" "cbs" {
  count = var.install_cbs_addon ? 1 : 0

  cluster_id = tencentcloud_kubernetes_cluster.this.id
  addon_name = "cbs"

  depends_on = [
    tencentcloud_kubernetes_node_pool.worker,
    tencentcloud_kubernetes_cluster_endpoint.this,
  ]
}

resource "tencentcloud_kubernetes_addon" "metrics_server" {
  count = var.install_metrics_server_addon ? 1 : 0

  cluster_id = tencentcloud_kubernetes_cluster.this.id
  addon_name = "metrics-server"

  depends_on = [
    tencentcloud_kubernetes_node_pool.worker,
    tencentcloud_kubernetes_cluster_endpoint.this,
  ]
}
