data "volcengine_zones" "available" {}

locals {
  common_tags = merge(
    {
      "managed-by" = "terraform"
      "project"    = "tugantry"
    },
    var.tags
  )

  selected_zones = length(var.zone_ids) > 0 ? var.zone_ids : slice(
    data.volcengine_zones.available.zones[*].id,
    0,
    min(var.az_count, length(var.private_subnet_cidrs), length(data.volcengine_zones.available.zones))
  )

  private_subnet_ids = volcengine_subnet.private[*].id
}

resource "volcengine_vpc" "this" {
  vpc_name     = "${var.name_prefix}-vpc"
  cidr_block   = var.vpc_cidr
  description  = "Dedicated VPC for TuGantry multi-tenant VKE cluster"
  project_name = var.project_name

  dynamic "tags" {
    for_each = local.common_tags
    content {
      key   = tags.key
      value = tags.value
    }
  }
}

resource "volcengine_subnet" "public" {
  subnet_name = "${var.name_prefix}-public"
  cidr_block  = var.public_subnet_cidr
  zone_id     = local.selected_zones[0]
  vpc_id      = volcengine_vpc.this.id
  description = "Public subnet for NAT Gateway and Ingress LoadBalancer"
}

resource "volcengine_subnet" "private" {
  count = length(local.selected_zones)

  subnet_name = "${var.name_prefix}-private-${count.index}"
  cidr_block  = var.private_subnet_cidrs[count.index]
  zone_id     = local.selected_zones[count.index]
  vpc_id      = volcengine_vpc.this.id
  description = "Private subnet for VKE nodes, VpcCniShared pods, and internal data services"

  lifecycle {
    precondition {
      condition     = length(var.private_subnet_cidrs) >= length(local.selected_zones)
      error_message = "private_subnet_cidrs must provide at least one CIDR per selected availability zone."
    }
  }
}

# Outbound internet egress for private worker nodes & pods (image pulls, external LLM/API calls)
resource "volcengine_eip_address" "nat" {
  billing_type = var.nat_eip_billing_type
  bandwidth    = var.nat_eip_bandwidth_mbps
  isp          = "BGP"
  name         = "${var.name_prefix}-nat-eip"
  description  = "Outbound NAT EIP for TuGantry VKE private subnets"
  project_name = var.project_name
}

resource "volcengine_nat_gateway" "this" {
  vpc_id           = volcengine_vpc.this.id
  subnet_id        = volcengine_subnet.public.id
  nat_gateway_name = "${var.name_prefix}-nat"
  spec             = var.nat_gateway_spec
  billing_type     = var.nat_gateway_billing_type
  project_name     = var.project_name
  description      = "Outbound NAT Gateway for TuGantry VKE cluster"
}

resource "volcengine_eip_associate" "nat" {
  allocation_id = volcengine_eip_address.nat.id
  instance_id   = volcengine_nat_gateway.this.id
  instance_type = "Nat"
}

resource "volcengine_snat_entry" "private" {
  count = length(local.private_subnet_ids)

  nat_gateway_id  = volcengine_nat_gateway.this.id
  subnet_id       = local.private_subnet_ids[count.index]
  eip_id          = volcengine_eip_address.nat.id
  snat_entry_name = "${var.name_prefix}-snat-${count.index}"

  depends_on = [volcengine_eip_associate.nat]
}

resource "volcengine_route_table" "private" {
  vpc_id           = volcengine_vpc.this.id
  route_table_name = "${var.name_prefix}-private-rt"
  description      = "Private subnet route table directing internet egress through NAT Gateway"
}

resource "volcengine_route_table_associate" "private" {
  count = length(local.private_subnet_ids)

  route_table_id = volcengine_route_table.private.id
  subnet_id      = local.private_subnet_ids[count.index]
}

resource "volcengine_route_entry" "private_default" {
  route_table_id         = volcengine_route_table.private.id
  destination_cidr_block = "0.0.0.0/0"
  next_hop_type          = "NatGW"
  next_hop_id            = volcengine_nat_gateway.this.id
  route_entry_name       = "${var.name_prefix}-nat-egress"

  depends_on = [volcengine_route_table_associate.private]
}

resource "volcengine_security_group" "cluster" {
  vpc_id              = volcengine_vpc.this.id
  security_group_name = "${var.name_prefix}-vke-nodes-sg"
  description         = "Worker node security group for TuGantry VKE cluster"
  project_name        = var.project_name
}

resource "volcengine_security_group_rule" "vpc_internal_tcp" {
  direction         = "ingress"
  policy            = "accept"
  security_group_id = volcengine_security_group.cluster.id
  protocol          = "tcp"
  port_start        = 1
  port_end          = 65535
  cidr_ip           = var.vpc_cidr
  description       = "Allow intra-VPC TCP communication between nodes, pods, CLB, and RDS"
}

resource "volcengine_security_group_rule" "vpc_internal_udp" {
  direction         = "ingress"
  policy            = "accept"
  security_group_id = volcengine_security_group.cluster.id
  protocol          = "udp"
  port_start        = 1
  port_end          = 65535
  cidr_ip           = var.vpc_cidr
  description       = "Allow intra-VPC UDP communication for cluster DNS and networking"
}

resource "volcengine_security_group_rule" "egress_tcp" {
  direction         = "egress"
  policy            = "accept"
  security_group_id = volcengine_security_group.cluster.id
  protocol          = "tcp"
  port_start        = 1
  port_end          = 65535
  cidr_ip           = "0.0.0.0/0"
  description       = "Allow outbound TCP via NAT to registries and external APIs"
}

resource "volcengine_security_group_rule" "egress_udp" {
  direction         = "egress"
  policy            = "accept"
  security_group_id = volcengine_security_group.cluster.id
  protocol          = "udp"
  port_start        = 1
  port_end          = 65535
  cidr_ip           = "0.0.0.0/0"
  description       = "Allow outbound UDP for DNS resolution"
}
