#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
CLOUD_DISPLAY_NAME="Alibaba Cloud ACK"
CLOUD_AUTH_ENV_HINT="Set ALICLOUD_ACCESS_KEY/ALICLOUD_SECRET_KEY (or ALIBABA_CLOUD_ACCESS_KEY_ID/SECRET) or configure terraform.tfvars."
TF_ADMIN_PASS_OUTPUT="admin_initial_password"

cloud_validate_credentials() {
  if [[ -n "${ALICLOUD_ACCESS_KEY:-}" && -n "${ALICLOUD_SECRET_KEY:-}" ]]; then
    return 0
  fi
  if [[ -n "${ALIBABA_CLOUD_ACCESS_KEY_ID:-}" && -n "${ALIBABA_CLOUD_ACCESS_KEY_SECRET:-}" ]]; then
    return 0
  fi
  if [[ -n "${TF_VAR_alicloud_access_key:-}" && -n "${TF_VAR_alicloud_secret_key:-}" ]]; then
    return 0
  fi
  if tfvars_has_key "alicloud_access_key" && tfvars_has_key "alicloud_secret_key"; then
    return 0
  fi
  echo "ERROR: Alibaba Cloud credentials not configured. ${CLOUD_AUTH_ENV_HINT}" >&2
  exit 1
}

cloud_print_extra_summary() {
  local oss_bucket rds_ep
  oss_bucket="$(tf_output_raw oss_bucket_name)"
  rds_ep="$(tf_output_raw rds_private_endpoint)"
  [[ -n "${oss_bucket}" ]] && echo "OSS Bucket:    ${oss_bucket} ($(tf_output_raw oss_s3_endpoint))"
  [[ -n "${rds_ep}" ]] && echo "RDS Endpoint:  ${rds_ep}"
  if [[ "${ENABLE_MANAGED_CR:-false}" == "true" ]]; then
    echo "ACR VPC Reg:   $(tf_output_raw cr_image_registry)"
    [[ -n "${CR_PUBLIC_IMAGE_REGISTRY:-}" ]] && echo "ACR Push Reg:  ${CR_PUBLIC_IMAGE_REGISTRY}"
    echo "ACR Username:  ${CR_REGISTRY_USERNAME}"
    echo "ACR Password:  ${TF_BIN} -chdir=${SCRIPT_DIR} output -raw cr_registry_password"
  fi
}

source "${REPO_ROOT}/deploy/lib/k8s-deploy-common.sh"
