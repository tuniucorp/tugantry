resource "random_password" "incluster_postgres" {
  length      = 24
  special     = false
  min_lower   = 3
  min_upper   = 3
  min_numeric = 3
}

resource "random_password" "postgres" {
  count = var.enable_managed_postgres ? 1 : 0

  length      = 24
  special     = false
  min_lower   = 3
  min_upper   = 3
  min_numeric = 3
}

resource "tencentcloud_postgresql_instance" "this" {
  count = var.enable_managed_postgres ? 1 : 0

  name                 = "${var.name_prefix}-pg"
  availability_zone    = local.zones[0]
  vpc_id               = tencentcloud_vpc.this.id
  subnet_id            = local.private_subnet_ids[0]
  db_major_version     = var.pg_version
  charset              = "UTF8"
  cpu                  = var.pg_cpu
  memory               = var.pg_memory_gb
  storage              = var.pg_storage_gb
  storage_type         = var.pg_storage_type
  root_user            = "root"
  root_password        = random_password.postgres[0].result
  charge_type          = "POSTPAID_BY_HOUR"
  public_access_switch = false
  delete_protection    = var.delete_protection_enabled
  security_groups      = [tencentcloud_security_group.cluster.id]
  tags                 = var.tags
}

resource "tencentcloud_postgresql_account" "app" {
  count = var.enable_managed_postgres ? 1 : 0

  db_instance_id = tencentcloud_postgresql_instance.this[0].id
  user_name      = var.pg_username
  password       = random_password.postgres[0].result
  type           = "normal"
  remark         = "TuGantry control-plane application user"
}

resource "tencentcloud_postgresql_database" "app" {
  count = var.enable_managed_postgres ? 1 : 0

  db_instance_id = tencentcloud_postgresql_instance.this[0].id
  database_name  = var.pg_db_name
  database_owner = tencentcloud_postgresql_account.app[0].user_name
  encoding       = "UTF8"
  collate        = "en_US.UTF-8"
  ctype          = "en_US.UTF-8"
}

locals {
  use_external_database = var.enable_managed_postgres || var.external_database_url != ""

  managed_pg_host = var.enable_managed_postgres ? tencentcloud_postgresql_instance.this[0].private_access_ip : ""
  managed_pg_port = var.enable_managed_postgres ? tostring(tencentcloud_postgresql_instance.this[0].private_access_port) : "5432"

  managed_database_url = var.enable_managed_postgres ? format(
    "postgresql://%s:%s@%s:%s/%s?sslmode=%s",
    var.pg_username,
    urlencode(random_password.postgres[0].result),
    local.managed_pg_host,
    local.managed_pg_port,
    var.pg_db_name,
    var.pg_ssl_mode,
  ) : ""

  incluster_database_url = format(
    "postgresql://%s:%s@tugantry-postgres:5432/%s?sslmode=disable",
    var.pg_db_name,
    random_password.incluster_postgres.result,
    var.pg_db_name,
  )

  database_url_effective = (
    var.external_database_url != "" ? var.external_database_url :
    var.enable_managed_postgres ? local.managed_database_url :
    local.incluster_database_url
  )

  pg_relax_ssl_effective = var.pg_relax_ssl != null ? var.pg_relax_ssl : (
    var.enable_managed_postgres ? contains(["disable", "require"], var.pg_ssl_mode) :
    (var.external_database_url != "" ? false : true)
  )
}
