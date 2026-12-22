resource "random_password" "postgres" {
  length  = 32
  special = false
}

resource "volcengine_rds_postgresql_instance" "this" {
  count = var.enable_rds_postgresql ? 1 : 0

  db_engine_version = var.rds_db_engine_version
  node_spec         = var.rds_node_spec
  primary_zone_id   = local.selected_zones[0]
  secondary_zone_id = local.selected_zones[length(local.selected_zones) > 1 ? 1 : 0]
  storage_space     = var.rds_storage_space_gb
  subnet_id         = local.private_subnet_ids[0]
  instance_name     = "${var.name_prefix}-pg"
  project_name      = var.project_name

  charge_info {
    charge_type = "PostPaid"
  }

  dynamic "tags" {
    for_each = local.common_tags
    content {
      key   = tags.key
      value = tags.value
    }
  }
}

resource "volcengine_rds_postgresql_database" "this" {
  count = var.enable_rds_postgresql ? 1 : 0

  instance_id = volcengine_rds_postgresql_instance.this[0].id
  db_name     = var.rds_db_name
  c_type      = "C"
  collate     = "en_US.utf8"
  owner       = var.rds_db_user

  depends_on = [volcengine_rds_postgresql_account.this]
}

resource "volcengine_rds_postgresql_account" "this" {
  count = var.enable_rds_postgresql ? 1 : 0

  instance_id      = volcengine_rds_postgresql_instance.this[0].id
  account_name     = var.rds_db_user
  account_password = random_password.postgres.result
  account_type     = "Super"
}

resource "volcengine_rds_postgresql_allowlist" "vpc" {
  count = var.enable_rds_postgresql ? 1 : 0

  allow_list_name = "${var.name_prefix}-vpc-cidr"
  allow_list_desc = "Allow VKE cluster VPC CIDR to reach TuGantry PostgreSQL"
  allow_list_type = "IPv4"
  allow_list      = [var.vpc_cidr]
}

resource "volcengine_rds_postgresql_allowlist_associate" "vpc" {
  count = var.enable_rds_postgresql ? 1 : 0

  allow_list_id = volcengine_rds_postgresql_allowlist.vpc[0].id
  instance_id   = volcengine_rds_postgresql_instance.this[0].id
}

locals {
  rds_private_addresses = var.enable_rds_postgresql ? flatten([
    for ep in try(volcengine_rds_postgresql_instance.this[0].endpoints, []) : [
      for addr in try(ep.address, []) : addr if try(addr.network_type, "") == "Private"
    ]
  ]) : []

  rds_private_host = length(local.rds_private_addresses) > 0 ? local.rds_private_addresses[0].domain : ""
  rds_private_port = length(local.rds_private_addresses) > 0 ? tostring(local.rds_private_addresses[0].port) : "5432"

  database_url = var.enable_rds_postgresql ? (
    "postgresql://${var.rds_db_user}:${random_password.postgres.result}@${local.rds_private_host}:${local.rds_private_port}/${var.rds_db_name}?sslmode=${var.rds_ssl_mode}"
    ) : (
    "postgresql://tugantry:${random_password.postgres.result}@tugantry-postgres:5432/tugantry?sslmode=disable"
  )

  # RDS without custom CA cert bundle mounted uses sslmode=require + PG_RELAX_SSL=true;
  # set PG_RELAX_SSL=false only when rds_ssl_mode=verify-full and the RDS CA cert is mounted.
  pg_relax_ssl = var.enable_rds_postgresql && var.rds_ssl_mode == "verify-full" ? "false" : "true"
}
