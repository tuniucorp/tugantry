resource "random_password" "node_ssh" {
  length           = 20
  special          = true
  min_upper        = 2
  min_lower        = 2
  min_numeric      = 2
  min_special      = 2
  override_special = "!@#%^*_-+="
}

locals {
  effective_node_password = var.node_ssh_password != "" ? var.node_ssh_password : random_password.node_ssh.result

  ack_network_addon = var.network_mode == "terway-eniip" ? [
    {
      name = "terway-eniip"
      config = jsonencode({
        IPVlan        = "false"
        NetworkPolicy = "true"
      })
    }
    ] : [
    {
      name   = "flannel"
      config = ""
    }
  ]

  ack_storage_addons = compact([
    var.install_csi_addon ? "csi-plugin" : "",
    var.install_csi_addon ? "csi-provisioner" : "",
    var.install_coredns_addon ? "coredns" : "",
    var.install_metrics_server_addon ? "metrics-server" : "",
  ])

  ack_delete_resource_types = var.delete_protection_enabled ? [] : ["SLB", "ALB", "SLS_Data", "SLS_ControlPlane"]
}

resource "alicloud_cs_managed_kubernetes" "this" {
  name                 = "${var.name_prefix}-ack"
  cluster_spec         = var.cluster_spec
  version              = var.kubernetes_version != "" ? var.kubernetes_version : null
  vswitch_ids          = local.private_vswitch_ids
  pod_vswitch_ids      = var.network_mode == "terway-eniip" ? local.pod_vswitch_ids : null
  pod_cidr             = var.network_mode == "flannel" ? var.pod_cidr : null
  service_cidr         = var.service_cidr
  proxy_mode           = "ipvs"
  new_nat_gateway      = false
  slb_internet_enabled = var.cluster_public_access
  load_balancer_spec   = var.api_server_slb_spec
  security_group_id    = alicloud_security_group.cluster.id
  deletion_protection  = var.delete_protection_enabled
  enable_rrsa          = true
  timezone             = "Asia/Shanghai"
  tags                 = local.common_tags

  dynamic "addons" {
    for_each = local.ack_network_addon
    content {
      name   = addons.value.name
      config = addons.value.config
    }
  }

  dynamic "addons" {
    for_each = local.ack_storage_addons
    content {
      name = addons.value
    }
  }

  dynamic "delete_options" {
    for_each = local.ack_delete_resource_types
    content {
      delete_mode   = "delete"
      resource_type = delete_options.value
    }
  }

  depends_on = [
    alicloud_snat_entry.private,
    alicloud_snat_entry.pods,
  ]
}

resource "alicloud_cs_kubernetes_node_pool" "worker" {
  cluster_id                    = alicloud_cs_managed_kubernetes.this.id
  node_pool_name                = "${var.name_prefix}-workers"
  vswitch_ids                   = local.private_vswitch_ids
  instance_types                = var.node_instance_types
  instance_charge_type          = "PostPaid"
  desired_size                  = var.node_auto_scaling_enabled ? null : var.node_desired_replicas
  system_disk_category          = var.node_system_disk_category
  system_disk_performance_level = var.node_system_disk_performance_level
  system_disk_size              = var.node_system_disk_size_gb
  runtime_name                  = "containerd"
  key_name                      = var.node_ssh_key_pair_name != "" ? var.node_ssh_key_pair_name : null
  password                      = var.node_ssh_key_pair_name == "" ? local.effective_node_password : null
  security_group_ids            = [alicloud_security_group.cluster.id]
  install_cloud_monitor         = true
  force_delete                  = !var.delete_protection_enabled
  tags                          = local.common_tags

  dynamic "scaling_config" {
    for_each = var.node_auto_scaling_enabled ? [1] : []
    content {
      enable   = true
      min_size = var.node_min_replicas
      max_size = var.node_max_replicas
      type     = "cpu"
    }
  }

  labels {
    key   = "tugantry.io/pool"
    value = "worker"
  }
}

data "alicloud_cs_cluster_credential" "this" {
  cluster_id                 = alicloud_cs_managed_kubernetes.this.id
  temporary_duration_minutes = var.kubeconfig_temp_duration_minutes > 0 ? var.kubeconfig_temp_duration_minutes : null

  depends_on = [alicloud_cs_kubernetes_node_pool.worker]
}
