resource "random_password" "postgres" {
  length  = 32
  special = false
}

resource "alicloud_db_instance" "this" {
  count = var.enable_rds_postgresql ? 1 : 0

  engine                   = "PostgreSQL"
  engine_version           = var.rds_engine_version
  instance_type            = var.rds_instance_type
  instance_storage         = var.rds_storage_space_gb
  db_instance_storage_type = var.rds_storage_type
  instance_charge_type     = "Postpaid"
  category                 = var.rds_category
  vpc_id                   = alicloud_vpc.this.id
  vswitch_id               = local.private_vswitch_ids[0]
  zone_id                  = local.selected_zones[0]
  instance_name            = "${var.name_prefix}-pg"
  security_ips             = [var.vpc_cidr]
  deletion_protection      = var.delete_protection_enabled
  force                    = !var.delete_protection_enabled
  tags                     = local.common_tags
}

resource "alicloud_db_account" "this" {
  count = var.enable_rds_postgresql ? 1 : 0

  db_instance_id   = alicloud_db_instance.this[0].id
  account_name     = var.rds_db_user
  account_password = random_password.postgres.result
  account_type     = "Super"
}

resource "alicloud_db_database" "this" {
  count = var.enable_rds_postgresql ? 1 : 0

  instance_id   = alicloud_db_instance.this[0].id
  name          = var.rds_db_name
  character_set = "UTF8"

  depends_on = [alicloud_db_account.this]
}

locals {
  rds_private_host = var.enable_rds_postgresql ? alicloud_db_instance.this[0].connection_string : ""
  rds_private_port = var.enable_rds_postgresql ? tostring(alicloud_db_instance.this[0].port) : "5432"

  database_url = var.enable_rds_postgresql ? (
    "postgresql://${var.rds_db_user}:${random_password.postgres.result}@${local.rds_private_host}:${local.rds_private_port}/${var.rds_db_name}?sslmode=${var.rds_ssl_mode}"
    ) : (
    "postgresql://tugantry:${random_password.postgres.result}@tugantry-postgres:5432/tugantry?sslmode=disable"
  )

  pg_relax_ssl = var.enable_rds_postgresql && var.rds_ssl_mode == "verify-full" ? "false" : "true"
}
