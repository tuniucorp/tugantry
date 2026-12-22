data "alicloud_zones" "available" {
  available_resource_creation = "VSwitch"
}

locals {
  common_tags = merge(
    {
      "managed-by" = "terraform"
      "project"    = "tugantry"
    },
    var.tags
  )

  selected_zones = length(var.zone_ids) > 0 ? var.zone_ids : slice(
    data.alicloud_zones.available.zones[*].id,
    0,
    min(var.az_count, length(var.private_vswitch_cidrs), length(data.alicloud_zones.available.zones))
  )

  private_vswitch_ids = alicloud_vswitch.private[*].id
  pod_vswitch_ids     = alicloud_vswitch.pods[*].id
}

resource "alicloud_vpc" "this" {
  vpc_name     = "${var.name_prefix}-vpc"
  cidr_block   = var.vpc_cidr
  description  = "Dedicated VPC for TuGantry multi-tenant ACK cluster"
  tags         = local.common_tags
  force_delete = !var.delete_protection_enabled
}

resource "alicloud_vswitch" "public" {
  vswitch_name = "${var.name_prefix}-public"
  cidr_block   = var.public_vswitch_cidr
  zone_id      = local.selected_zones[0]
  vpc_id       = alicloud_vpc.this.id
  description  = "Public VSwitch for Enhanced NAT Gateway"
  tags         = local.common_tags
}

resource "alicloud_vswitch" "private" {
  count = length(local.selected_zones)

  vswitch_name = "${var.name_prefix}-private-${count.index}"
  cidr_block   = var.private_vswitch_cidrs[count.index]
  zone_id      = local.selected_zones[count.index]
  vpc_id       = alicloud_vpc.this.id
  description  = "Private VSwitch for ACK worker nodes and internal data services"
  tags         = local.common_tags

  lifecycle {
    precondition {
      condition     = length(var.private_vswitch_cidrs) >= length(local.selected_zones)
      error_message = "private_vswitch_cidrs must provide at least one CIDR per selected availability zone."
    }
  }
}

resource "alicloud_vswitch" "pods" {
  count = var.network_mode == "terway-eniip" ? length(local.selected_zones) : 0

  vswitch_name = "${var.name_prefix}-pods-${count.index}"
  cidr_block   = var.pod_vswitch_cidrs[count.index]
  zone_id      = local.selected_zones[count.index]
  vpc_id       = alicloud_vpc.this.id
  description  = "Dedicated Terway ENIIP Pod VSwitch for ACK multi-tenant pods"
  tags         = local.common_tags

  lifecycle {
    precondition {
      condition     = length(var.pod_vswitch_cidrs) >= length(local.selected_zones)
      error_message = "pod_vswitch_cidrs must provide at least one CIDR per selected availability zone when network_mode = terway-eniip."
    }
  }
}

resource "alicloud_eip_address" "nat" {
  address_name         = "${var.name_prefix}-nat-eip"
  bandwidth            = var.nat_eip_bandwidth_mbps
  internet_charge_type = "PayByTraffic"
  payment_type         = "PayAsYouGo"
  isp                  = "BGP"
  description          = "Outbound NAT EIP for TuGantry ACK private VSwitches"
  tags                 = local.common_tags
}

resource "alicloud_nat_gateway" "this" {
  vpc_id               = alicloud_vpc.this.id
  vswitch_id           = alicloud_vswitch.public.id
  nat_gateway_name     = "${var.name_prefix}-nat"
  nat_type             = "Enhanced"
  specification        = var.nat_gateway_spec
  payment_type         = "PayAsYouGo"
  internet_charge_type = "PayByLcu"
  deletion_protection  = var.delete_protection_enabled
  force                = !var.delete_protection_enabled
  description          = "Outbound Enhanced NAT Gateway for TuGantry ACK cluster"
  tags                 = local.common_tags
}

resource "alicloud_eip_association" "nat" {
  allocation_id = alicloud_eip_address.nat.id
  instance_id   = alicloud_nat_gateway.this.id
  instance_type = "Nat"
}

resource "alicloud_snat_entry" "private" {
  count = length(local.private_vswitch_ids)

  snat_table_id     = split(",", alicloud_nat_gateway.this.snat_table_ids)[0]
  source_vswitch_id = local.private_vswitch_ids[count.index]
  snat_ip           = alicloud_eip_address.nat.ip_address
  snat_entry_name   = "${var.name_prefix}-snat-node-${count.index}"

  depends_on = [alicloud_eip_association.nat]
}

resource "alicloud_snat_entry" "pods" {
  count = length(local.pod_vswitch_ids)

  snat_table_id     = split(",", alicloud_nat_gateway.this.snat_table_ids)[0]
  source_vswitch_id = local.pod_vswitch_ids[count.index]
  snat_ip           = alicloud_eip_address.nat.ip_address
  snat_entry_name   = "${var.name_prefix}-snat-pod-${count.index}"

  depends_on = [alicloud_eip_association.nat]
}

resource "alicloud_security_group" "cluster" {
  vpc_id              = alicloud_vpc.this.id
  security_group_name = "${var.name_prefix}-ack-sg"
  description         = "Worker node and pod security group for TuGantry ACK cluster"
  tags                = local.common_tags
}

resource "alicloud_security_group_rule" "vpc_internal_all" {
  type              = "ingress"
  ip_protocol       = "all"
  nic_type          = "intranet"
  policy            = "accept"
  port_range        = "-1/-1"
  priority          = 1
  security_group_id = alicloud_security_group.cluster.id
  cidr_ip           = var.vpc_cidr
  description       = "Allow intra-VPC traffic between nodes, pods, CLB, ACR, and RDS"
}

resource "alicloud_security_group_rule" "pod_cidr_all" {
  count = var.network_mode == "flannel" ? 1 : 0

  type              = "ingress"
  ip_protocol       = "all"
  nic_type          = "intranet"
  policy            = "accept"
  port_range        = "-1/-1"
  priority          = 1
  security_group_id = alicloud_security_group.cluster.id
  cidr_ip           = var.pod_cidr
  description       = "Allow Flannel pod CIDR traffic inside ACK cluster"
}

resource "alicloud_security_group_rule" "slb_probe_all" {
  type              = "ingress"
  ip_protocol       = "all"
  nic_type          = "intranet"
  policy            = "accept"
  port_range        = "-1/-1"
  priority          = 1
  security_group_id = alicloud_security_group.cluster.id
  cidr_ip           = "100.64.0.0/10"
  description       = "Allow Alibaba Cloud SLB/CLB health check and service subnet traffic"
}

resource "alicloud_security_group_rule" "apisix_nodeport" {
  for_each = var.install_apisix_helm ? toset(var.apisix_clb_ingress_cidrs) : toset([])

  type              = "ingress"
  ip_protocol       = "tcp"
  nic_type          = "intranet"
  policy            = "accept"
  port_range        = "30000/32767"
  priority          = 10
  security_group_id = alicloud_security_group.cluster.id
  cidr_ip           = each.value
  description       = "Allow external client IP pass-through via Alibaba Cloud CLB to APISIX NodePorts"
}

resource "alicloud_security_group_rule" "egress_all" {
  type              = "egress"
  ip_protocol       = "all"
  nic_type          = "intranet"
  policy            = "accept"
  port_range        = "-1/-1"
  priority          = 1
  security_group_id = alicloud_security_group.cluster.id
  cidr_ip           = "0.0.0.0/0"
  description       = "Allow outbound internet via NAT for registries and external APIs"
}
