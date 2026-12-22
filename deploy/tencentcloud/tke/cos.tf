data "tencentcloud_user_info" "this" {}

resource "random_id" "cos_suffix" {
  count       = var.enable_cos_bucket ? 1 : 0
  byte_length = 4
}

locals {
  app_id                = data.tencentcloud_user_info.this.app_id
  cos_custom_prefix_raw = lower(replace(var.name_prefix, "_", "-"))
  cos_default_bucket    = "${substr(local.cos_custom_prefix_raw, 0, min(length(local.cos_custom_prefix_raw), 24))}-media-${try(random_id.cos_suffix[0].hex, "00000000")}-${local.app_id}"

  cos_bucket_name_effective = var.enable_cos_bucket ? (
    var.cos_bucket_name != "" ? (
      endswith(var.cos_bucket_name, "-${local.app_id}") ? var.cos_bucket_name : "${var.cos_bucket_name}-${local.app_id}"
    ) : local.cos_default_bucket
  ) : ""

  cos_endpoint_effective = var.cos_use_internal_endpoint ? (
    "https://cos-internal.${var.region}.tencentcos.cn"
    ) : (
    "https://cos.${var.region}.myqcloud.com"
  )

  cos_cam_prefix = substr(local.cos_custom_prefix_raw, 0, min(length(local.cos_custom_prefix_raw), 16))
}

resource "tencentcloud_cos_bucket" "media" {
  count = var.enable_cos_bucket ? 1 : 0

  bucket               = local.cos_bucket_name_effective
  acl                  = "private"
  encryption_algorithm = "AES256"
  force_clean          = !var.delete_protection_enabled
  tags                 = var.tags
}

resource "tencentcloud_cam_user" "cos_rw" {
  count = var.enable_cos_bucket ? 1 : 0

  name          = "${local.cos_cam_prefix}-cos-${random_id.cos_suffix[0].hex}"
  remark        = "TuGantry scoped COS S3 media read/write user (API only)"
  console_login = false
  use_api       = true
  force_delete  = true
  tags          = var.tags
}

resource "tencentcloud_cam_policy" "cos_bucket_rw" {
  count = var.enable_cos_bucket ? 1 : 0

  name        = "${local.cos_cam_prefix}-cos-rw-${random_id.cos_suffix[0].hex}"
  description = "Least-privilege COS S3 read/write policy restricted to the TuGantry media bucket"
  document = jsonencode({
    version = "2.0"
    statement = [
      {
        effect = "allow"
        action = [
          "name/cos:GetBucket",
          "name/cos:GetBucketLocation",
          "name/cos:HeadBucket",
          "name/cos:ListMultipartUploads",
          "name/cos:GetObject",
          "name/cos:HeadObject",
          "name/cos:PutObject",
          "name/cos:DeleteObject",
          "name/cos:InitiateMultipartUpload",
          "name/cos:UploadPart",
          "name/cos:CompleteMultipartUpload",
          "name/cos:AbortMultipartUpload",
          "name/cos:ListParts",
        ]
        resource = [
          "qcs::cos:${var.region}:uid/${local.app_id}:${tencentcloud_cos_bucket.media[0].bucket}",
          "qcs::cos:${var.region}:uid/${local.app_id}:${tencentcloud_cos_bucket.media[0].bucket}/*",
        ]
      }
    ]
  })
  tags = var.tags
}

resource "tencentcloud_cam_user_policy_attachment" "cos_bucket_rw" {
  count = var.enable_cos_bucket ? 1 : 0

  user_name = tencentcloud_cam_user.cos_rw[0].name
  policy_id = tencentcloud_cam_policy.cos_bucket_rw[0].id
}
