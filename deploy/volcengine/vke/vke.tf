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
}

resource "volcengine_vke_cluster" "this" {
  name                      = "${var.name_prefix}-vke"
  description               = "TuGantry standard production multi-tenant Kubernetes cluster"
  delete_protection_enabled = var.delete_protection_enabled
  kubernetes_version        = var.kubernetes_version != "" ? var.kubernetes_version : null

  cluster_config {
    subnet_ids                             = local.private_subnet_ids
    api_server_public_access_enabled       = var.cluster_public_access
    resource_public_access_default_enabled = false

    dynamic "api_server_public_access_config" {
      for_each = var.cluster_public_access ? [1] : []
      content {
        public_access_network_config {
          billing_type = "PostPaidByTraffic"
          bandwidth    = var.api_server_eip_bandwidth_mbps
        }
      }
    }
  }

  pods_config {
    pod_network_mode = "VpcCniShared"
    vpc_cni_config {
      subnet_ids = local.private_subnet_ids
    }
  }

  services_config {
    service_cidrsv4 = [var.service_cidr]
  }

  dynamic "tags" {
    for_each = local.common_tags
    content {
      key   = tags.key
      value = tags.value
    }
  }

  depends_on = [
    volcengine_snat_entry.private,
    volcengine_route_entry.private_default,
    volcengine_route_table_associate.private,
  ]
}

resource "volcengine_vke_node_pool" "worker" {
  cluster_id = volcengine_vke_cluster.this.id
  name       = "${var.name_prefix}-workers"

  auto_scaling {
    enabled          = var.node_auto_scaling_enabled
    min_replicas     = var.node_min_replicas
    max_replicas     = var.node_max_replicas
    desired_replicas = var.node_desired_replicas
  }

  node_config {
    instance_charge_type = "PostPaid"
    instance_type_ids    = var.node_instance_type_ids
    subnet_ids           = local.private_subnet_ids

    system_volume {
      type = var.node_system_volume_type
      size = var.node_system_volume_size_gb
    }

    security {
      security_group_ids = [volcengine_security_group.cluster.id]

      login {
        ssh_key_pair_name = var.node_ssh_key_pair_name != "" ? var.node_ssh_key_pair_name : null
        password          = var.node_ssh_key_pair_name == "" ? base64encode(local.effective_node_password) : null
      }
    }
  }

  kubernetes_config {
    cordon = false

    labels {
      key   = "tugantry.io/pool"
      value = "worker"
    }
  }
}

resource "volcengine_vke_addon" "core_dns" {
  count = var.install_coredns_addon ? 1 : 0

  cluster_id       = volcengine_vke_cluster.this.id
  name             = "core-dns"
  deploy_mode      = "Unmanaged"
  deploy_node_type = "Node"
  version          = var.coredns_addon_version != "" ? var.coredns_addon_version : null
  config           = var.coredns_addon_config != "" ? var.coredns_addon_config : null

  depends_on = [volcengine_vke_node_pool.worker]
}

resource "volcengine_vke_addon" "metrics_server" {
  count = var.install_metrics_server_addon ? 1 : 0

  cluster_id       = volcengine_vke_cluster.this.id
  name             = "metrics-server"
  deploy_mode      = "Unmanaged"
  deploy_node_type = "Node"
  version          = var.metrics_server_addon_version != "" ? var.metrics_server_addon_version : null

  depends_on = [volcengine_vke_addon.core_dns, volcengine_vke_node_pool.worker]
}

resource "volcengine_vke_addon" "csi_ebs" {
  count = var.install_csi_ebs_addon ? 1 : 0

  cluster_id       = volcengine_vke_cluster.this.id
  name             = "csi-ebs"
  deploy_mode      = "Unmanaged"
  deploy_node_type = "Node"
  version          = var.csi_ebs_addon_version != "" ? var.csi_ebs_addon_version : null

  depends_on = [volcengine_vke_addon.core_dns, volcengine_vke_node_pool.worker]
}

resource "volcengine_vke_addon" "snapshot_controller" {
  count = var.enable_storage_lifecycle ? 1 : 0

  cluster_id       = volcengine_vke_cluster.this.id
  name             = "snapshot-controller"
  deploy_mode      = "Unmanaged"
  deploy_node_type = "Node"
  version          = var.snapshot_controller_addon_version != "" ? var.snapshot_controller_addon_version : null

  depends_on = [volcengine_vke_addon.core_dns, volcengine_vke_node_pool.worker]
}

resource "volcengine_vke_kubeconfig" "this" {
  cluster_id     = volcengine_vke_cluster.this.id
  type           = var.cluster_public_access ? "Public" : "Private"
  valid_duration = 8760
}

data "volcengine_vke_kubeconfigs" "this" {
  ids = [volcengine_vke_kubeconfig.this.id]
}
