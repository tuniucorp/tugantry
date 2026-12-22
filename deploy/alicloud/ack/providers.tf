# Prefer ALICLOUD_ACCESS_KEY and ALICLOUD_SECRET_KEY environment variables
# instead of committing credentials in terraform.tfvars.
provider "alicloud" {
  region     = var.region
  access_key = var.alicloud_access_key != "" ? var.alicloud_access_key : null
  secret_key = var.alicloud_secret_key != "" ? var.alicloud_secret_key : null
}
