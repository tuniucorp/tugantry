resource "random_id" "tos_suffix" {
  count       = var.enable_tos_s3 && var.tos_bucket_name == "" ? 1 : 0
  byte_length = 4
}

locals {
  effective_tos_bucket = var.enable_tos_s3 ? (
    var.tos_bucket_name != "" ? var.tos_bucket_name : "${var.name_prefix}-media-${random_id.tos_suffix[0].hex}"
  ) : ""

  effective_tos_endpoint = var.tos_use_internal_endpoint ? (
    "https://tos-s3-${var.region}.ivolces.com"
    ) : (
    "https://tos-s3-${var.region}.volces.com"
  )
}

resource "volcengine_tos_bucket" "media" {
  count = var.enable_tos_s3 ? 1 : 0

  bucket_name   = local.effective_tos_bucket
  public_acl    = "private"
  storage_class = var.tos_storage_class
}

# Dedicated least-privilege IAM sub-user scoped only to TuGantry's TOS bucket.
# Avoid reusing the deployer administrator AK/SK inside Kubernetes secrets.
resource "volcengine_iam_user" "tos_writer" {
  count = var.enable_tos_s3 ? 1 : 0

  user_name    = "${var.name_prefix}-tos-rw"
  display_name = "${var.name_prefix}-tos-rw"
  description  = "Least-privilege IAM user scoped to TOS bucket ${local.effective_tos_bucket}"
}

resource "volcengine_iam_policy" "tos_bucket_rw" {
  count = var.enable_tos_s3 ? 1 : 0

  policy_name = "${var.name_prefix}-tos-bucket-rw"
  description = "Allow TuGantry backend S3 operations strictly on ${local.effective_tos_bucket}"
  policy_document = jsonencode({
    Statement = [
      {
        Effect = "Allow"
        Action = [
          "tos:ListBucket",
          "tos:GetBucketLocation",
          "tos:HeadBucket",
        ]
        Resource = [
          "trn:tos:::${local.effective_tos_bucket}",
        ]
      },
      {
        Effect = "Allow"
        Action = [
          "tos:GetObject",
          "tos:PutObject",
          "tos:DeleteObject",
          "tos:AbortMultipartUpload",
          "tos:ListMultipartUploadParts",
        ]
        Resource = [
          "trn:tos:::${local.effective_tos_bucket}/*",
        ]
      }
    ]
  })
}

resource "volcengine_iam_user_policy_attachment" "tos_writer" {
  count = var.enable_tos_s3 ? 1 : 0

  user_name   = volcengine_iam_user.tos_writer[0].user_name
  policy_name = volcengine_iam_policy.tos_bucket_rw[0].policy_name
  policy_type = "Custom"
}

resource "volcengine_iam_access_key" "tos_writer" {
  count = var.enable_tos_s3 ? 1 : 0

  user_name = volcengine_iam_user.tos_writer[0].user_name
  status    = "active"
}
