# Prefer TENCENTCLOUD_SECRET_ID and TENCENTCLOUD_SECRET_KEY environment variables
# instead of committing credentials in terraform.tfvars.
provider "tencentcloud" {
  region     = var.region
  secret_id  = var.tencentcloud_secret_id != "" ? var.tencentcloud_secret_id : null
  secret_key = var.tencentcloud_secret_key != "" ? var.tencentcloud_secret_key : null
}
