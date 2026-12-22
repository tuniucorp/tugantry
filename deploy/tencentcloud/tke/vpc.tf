data "tencentcloud_availability_zones_by_product" "cvm" {
  product = "cvm"
}

locals {
  available_zones_filtered = [
    for z in data.tencentcloud_availability_zones_by_product.cvm.zones : z.name
    if z.state == "AVAILABLE"
  ]

  available_zones_pool = length(local.available_zones_filtered) > 0 ? local.available_zones_filtered : [
    for z in data.tencentcloud_availability_zones_by_product.cvm.zones : z.name
  ]

  zones = length(var.availability_zones) > 0 ? var.availability_zones : slice(
    local.available_zones_pool,
    0,
    min(length(var.private_subnet_cidrs), length(local.available_zones_pool))
  )

  private_subnet_ids = tencentcloud_subnet.private[*].id
}

resource "tencentcloud_vpc" "this" {
  name       = "${var.name_prefix}-vpc"
  cidr_block = var.vpc_cidr
  tags       = var.tags
}

resource "tencentcloud_subnet" "public" {
  vpc_id            = tencentcloud_vpc.this.id
  name              = "${var.name_prefix}-public-${local.zones[0]}"
  cidr_block        = var.public_subnet_cidr
  availability_zone = local.zones[0]
  is_multicast      = false
  tags              = var.tags
}

resource "tencentcloud_subnet" "private" {
  count = length(var.private_subnet_cidrs)

  vpc_id            = tencentcloud_vpc.this.id
  name              = "${var.name_prefix}-private-${count.index}"
  cidr_block        = var.private_subnet_cidrs[count.index]
  availability_zone = local.zones[count.index % length(local.zones)]
  is_multicast      = false
  tags              = var.tags
}

resource "tencentcloud_eip" "nat" {
  name                       = "${var.name_prefix}-nat-eip"
  type                       = "EIP"
  internet_charge_type       = "TRAFFIC_POSTPAID_BY_HOUR"
  internet_max_bandwidth_out = var.nat_eip_bandwidth_mbps
  internet_service_provider  = var.nat_eip_isp
  tags                       = var.tags
}

resource "tencentcloud_nat_gateway" "this" {
  name                = "${var.name_prefix}-nat"
  vpc_id              = tencentcloud_vpc.this.id
  assigned_eip_set    = [tencentcloud_eip.nat.public_ip]
  bandwidth           = var.nat_product_version == 2 ? null : var.nat_bandwidth_mbps
  nat_product_version = var.nat_product_version
  tags                = var.tags
}

resource "tencentcloud_route_table" "private" {
  vpc_id = tencentcloud_vpc.this.id
  name   = "${var.name_prefix}-private-rtb"
  tags   = var.tags
}

resource "tencentcloud_route_table_association" "private" {
  count = length(tencentcloud_subnet.private)

  route_table_id = tencentcloud_route_table.private.id
  subnet_id      = tencentcloud_subnet.private[count.index].id
}

resource "tencentcloud_route_table_entry" "private_nat" {
  route_table_id         = tencentcloud_route_table.private.id
  destination_cidr_block = "0.0.0.0/0"
  next_type              = "NAT"
  next_hub               = tencentcloud_nat_gateway.this.id
  description            = "Outbound internet via NAT Gateway"
}

resource "tencentcloud_security_group" "cluster" {
  name        = "${var.name_prefix}-tke-sg"
  description = "Baseline security group for TuGantry TKE nodes, pods, and internal data plane services"
  tags        = var.tags
}

resource "tencentcloud_security_group_rule" "cluster_ingress_vpc" {
  security_group_id = tencentcloud_security_group.cluster.id
  type              = "ingress"
  policy            = "ACCEPT"
  ip_protocol       = "ALL"
  cidr_ip           = var.vpc_cidr
  description       = "Allow intra-VPC communication across nodes, CLB, PostgreSQL, and TCR"
}

resource "tencentcloud_security_group_rule" "cluster_ingress_pod_cidr" {
  count = var.network_type == "GR" ? 1 : 0

  security_group_id = tencentcloud_security_group.cluster.id
  type              = "ingress"
  policy            = "ACCEPT"
  ip_protocol       = "ALL"
  cidr_ip           = var.pod_cidr
  description       = "Allow GlobalRouter Pod CIDR traffic within TKE cluster"
}

resource "tencentcloud_security_group_rule" "cluster_egress_all" {
  security_group_id = tencentcloud_security_group.cluster.id
  type              = "egress"
  policy            = "ACCEPT"
  ip_protocol       = "ALL"
  cidr_ip           = "0.0.0.0/0"
  description       = "Allow outbound node traffic through NAT"
}

resource "tencentcloud_security_group_rule" "cluster_ingress_apisix_nodeport" {
  for_each = var.enable_apisix_gateway ? toset(distinct(concat(var.apisix_clb_ingress_cidrs, ["100.64.0.0/10"]))) : toset([])

  security_group_id = tencentcloud_security_group.cluster.id
  type              = "ingress"
  policy            = "ACCEPT"
  ip_protocol       = "TCP"
  port_range        = "30000-32767"
  cidr_ip           = each.value
  description       = "Allow APISIX CLB pass-through client and Tencent Cloud CLB probe traffic to TKE NodePorts"
}

resource "tencentcloud_security_group" "apiserver" {
  name        = "${var.name_prefix}-tke-apiserver-sg"
  description = "Security group restricting TKE managed kube-apiserver public internet access"
  tags        = var.tags
}

resource "tencentcloud_security_group_rule" "apiserver_public_https" {
  for_each = var.cluster_public_access ? toset(var.api_server_public_cidrs) : toset([])

  security_group_id = tencentcloud_security_group.apiserver.id
  type              = "ingress"
  policy            = "ACCEPT"
  ip_protocol       = "TCP"
  port_range        = "443"
  cidr_ip           = each.value
  description       = "Allow authorized HTTPS kubectl access to TKE endpoint"
}

resource "tencentcloud_security_group_rule" "apiserver_public_6443" {
  for_each = var.cluster_public_access ? toset(var.api_server_public_cidrs) : toset([])

  security_group_id = tencentcloud_security_group.apiserver.id
  type              = "ingress"
  policy            = "ACCEPT"
  ip_protocol       = "TCP"
  port_range        = "6443"
  cidr_ip           = each.value
  description       = "Allow authorized Kubernetes API port 6443 access to TKE endpoint"
}

resource "tencentcloud_security_group_rule" "apiserver_egress_all" {
  security_group_id = tencentcloud_security_group.apiserver.id
  type              = "egress"
  policy            = "ACCEPT"
  ip_protocol       = "ALL"
  cidr_ip           = "0.0.0.0/0"
  description       = "Allow TKE API endpoint egress"
}
