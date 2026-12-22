# Prefer VOLCENGINE_ACCESS_KEY and VOLCENGINE_SECRET_KEY environment variables
# instead of committing credentials in terraform.tfvars.
provider "volcengine" {
  region     = var.region
  access_key = var.volcengine_access_key != "" ? var.volcengine_access_key : null
  secret_key = var.volcengine_secret_key != "" ? var.volcengine_secret_key : null
}
