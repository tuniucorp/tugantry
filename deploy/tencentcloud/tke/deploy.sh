#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
CLOUD_DISPLAY_NAME="Tencent Cloud TKE"
CLOUD_AUTH_ENV_HINT="Set TENCENTCLOUD_SECRET_ID/TENCENTCLOUD_SECRET_KEY or configure tencentcloud_secret_id in terraform.tfvars."
TF_ADMIN_PASS_OUTPUT="initial_admin_password"

cloud_validate_credentials() {
  if [[ -n "${TENCENTCLOUD_SECRET_ID:-}" && -n "${TENCENTCLOUD_SECRET_KEY:-}" ]]; then
    return 0
  fi
  if [[ -n "${TF_VAR_tencentcloud_secret_id:-}" && -n "${TF_VAR_tencentcloud_secret_key:-}" ]]; then
    return 0
  fi
  if tfvars_has_key "tencentcloud_secret_id" && tfvars_has_key "tencentcloud_secret_key"; then
    return 0
  fi
  echo "ERROR: Tencent Cloud credentials not configured. ${CLOUD_AUTH_ENV_HINT}" >&2
  exit 1
}

cloud_print_extra_summary() {
  local cos_bucket pg_ep
  cos_bucket="$(tf_output_raw cos_bucket)"
  pg_ep="$(tf_output_raw postgres_endpoint)"
  [[ -n "${cos_bucket}" ]] && echo "COS Bucket:    ${cos_bucket} ($(tf_output_raw cos_endpoint))"
  [[ -n "${pg_ep}" ]] && echo "PG Endpoint:   ${pg_ep}"
  if [[ "${ENABLE_MANAGED_CR:-false}" == "true" ]]; then
    echo "TCR Registry:  $(tf_output_raw tcr_image_registry)"
    echo "TCR Username:  ${TF_BIN} -chdir=${SCRIPT_DIR} output -raw tcr_pull_username"
    echo "TCR Password:  ${TF_BIN} -chdir=${SCRIPT_DIR} output -raw tcr_pull_token"
  fi
}

source "${REPO_ROOT}/deploy/lib/k8s-deploy-common.sh"
