#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
CLOUD_DISPLAY_NAME="Volcengine VKE"
CLOUD_AUTH_ENV_HINT="Set VOLCENGINE_ACCESS_KEY/VOLCENGINE_SECRET_KEY or configure volcengine_access_key in terraform.tfvars."
TF_ADMIN_PASS_OUTPUT="admin_initial_password"

cloud_validate_credentials() {
  if [[ -n "${VOLCENGINE_ACCESS_KEY:-}" && -n "${VOLCENGINE_SECRET_KEY:-}" ]]; then
    return 0
  fi
  if [[ -n "${TF_VAR_volcengine_access_key:-}" && -n "${TF_VAR_volcengine_secret_key:-}" ]]; then
    return 0
  fi
  if tfvars_has_key "volcengine_access_key" && tfvars_has_key "volcengine_secret_key"; then
    return 0
  fi
  echo "ERROR: Volcengine credentials not configured. ${CLOUD_AUTH_ENV_HINT}" >&2
  exit 1
}

cloud_pre_destroy_hook() {
  # Required core addons cannot be removed individually before cluster deletion.
  local state_list addr
  state_list="$("${TF_BIN}" -chdir="${SCRIPT_DIR}" state list 2>/dev/null || true)"
  for addr in \
    "volcengine_vke_addon.core_dns[0]" \
    "volcengine_vke_addon.csi_ebs[0]" \
    "volcengine_vke_addon.metrics_server[0]" \
    "volcengine_vke_addon.snapshot_controller[0]"; do
    if echo "${state_list}" | grep -Fxq "${addr}"; then
      "${TF_BIN}" -chdir="${SCRIPT_DIR}" state rm "${addr}" >/dev/null || true
    fi
  done
}

cloud_print_extra_summary() {
  local tos_bucket rds_ep
  tos_bucket="$(tf_output_raw tos_bucket_name)"
  rds_ep="$(tf_output_raw rds_private_endpoint)"
  [[ -n "${tos_bucket}" ]] && echo "TOS Bucket:    ${tos_bucket} ($(tf_output_raw tos_s3_endpoint))"
  [[ -n "${rds_ep}" ]] && echo "RDS Endpoint:  ${rds_ep}"
  if [[ "${ENABLE_MANAGED_CR:-false}" == "true" ]]; then
    echo "CR Registry:   ${CR_REGISTRY_DOMAIN} (image prefix: $(tf_output_raw cr_image_registry))"
    echo "CR Username:   ${CR_REGISTRY_USERNAME}"
  fi
}

source "${REPO_ROOT}/deploy/lib/k8s-deploy-common.sh"
