resource "random_id" "oss_suffix" {
  count       = var.enable_oss_s3 && var.oss_bucket_name == "" ? 1 : 0
  byte_length = 4
}

locals {
  oss_prefix_clean = lower(replace(var.name_prefix, "_", "-"))
  effective_oss_bucket = var.enable_oss_s3 ? (
    var.oss_bucket_name != "" ? var.oss_bucket_name : "${local.oss_prefix_clean}-media-${random_id.oss_suffix[0].hex}"
  ) : ""

  effective_oss_endpoint = var.oss_use_internal_endpoint ? (
    "https://oss-${var.region}-internal.aliyuncs.com"
    ) : (
    "https://oss-${var.region}.aliyuncs.com"
  )
}

resource "alicloud_oss_bucket" "media" {
  count = var.enable_oss_s3 ? 1 : 0

  bucket        = local.effective_oss_bucket
  storage_class = var.oss_storage_class
  force_destroy = !var.delete_protection_enabled
  tags          = local.common_tags
}

resource "alicloud_oss_bucket_acl" "media" {
  count = var.enable_oss_s3 ? 1 : 0

  bucket = alicloud_oss_bucket.media[0].bucket
  acl    = "private"
}

# Dedicated least-privilege RAM sub-user scoped strictly to TuGantry's OSS media bucket.
resource "alicloud_ram_user" "oss_writer" {
  count = var.enable_oss_s3 ? 1 : 0

  name         = "${var.name_prefix}-oss-rw"
  display_name = "${var.name_prefix}-oss-rw"
  comments     = "Least-privilege RAM user scoped to OSS bucket ${local.effective_oss_bucket}"
  force        = true
}

resource "alicloud_ram_policy" "oss_bucket_rw" {
  count = var.enable_oss_s3 ? 1 : 0

  policy_name = "${var.name_prefix}-oss-bucket-rw"
  description = "Allow TuGantry backend S3 operations strictly on ${local.effective_oss_bucket}"
  force       = true
  policy_document = jsonencode({
    Version = "1"
    Statement = [
      {
        Effect = "Allow"
        Action = [
          "oss:ListObjects",
          "oss:GetBucketInfo",
          "oss:GetBucketLocation",
          "oss:ListMultipartUploads",
        ]
        Resource = [
          "acs:oss:*:*:${local.effective_oss_bucket}",
        ]
      },
      {
        Effect = "Allow"
        Action = [
          "oss:GetObject",
          "oss:PutObject",
          "oss:DeleteObject",
          "oss:AbortMultipartUpload",
          "oss:ListParts",
        ]
        Resource = [
          "acs:oss:*:*:${local.effective_oss_bucket}/*",
        ]
      }
    ]
  })
}

resource "alicloud_ram_user_policy_attachment" "oss_writer" {
  count = var.enable_oss_s3 ? 1 : 0

  user_name   = alicloud_ram_user.oss_writer[0].name
  policy_name = alicloud_ram_policy.oss_bucket_rw[0].policy_name
  policy_type = "Custom"
}

resource "alicloud_ram_access_key" "oss_writer" {
  count = var.enable_oss_s3 ? 1 : 0

  user_name = alicloud_ram_user.oss_writer[0].name
  status    = "Active"
}
