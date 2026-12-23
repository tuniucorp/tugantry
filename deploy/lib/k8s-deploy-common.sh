#!/usr/bin/env bash
# Shared OpenTofu + Helm (APISIX) + Kustomize deployment driver for TuGantry K8s clouds.
# Cloud callers set metadata variables + optional hooks and then `source` this file.

set -euo pipefail

: "${SCRIPT_DIR:?SCRIPT_DIR must be set by caller}"
: "${REPO_ROOT:?REPO_ROOT must be set by caller}"
: "${CLOUD_DISPLAY_NAME:=Kubernetes}"
: "${CLOUD_AUTH_ENV_HINT:=Configure cloud provider credentials in environment or terraform.tfvars.}"
: "${TF_ADMIN_PASS_OUTPUT:=admin_initial_password}"

MODE="deploy"
AUTO_APPROVE="false"
EXT_DIR_ARG=""
EXT_SECRET_FILE_ARG=""
EXT_IMAGE_REGISTRY_ARG=""
EXT_IMAGE_TAG_ARG=""

TMP_CLEANUP_DIRS=()
TMP_CLEANUP_FILES=()

cleanup_temp_paths() {
  local d f
  for d in ${TMP_CLEANUP_DIRS[@]+"${TMP_CLEANUP_DIRS[@]}"}; do
    [[ -n "${d}" && -d "${d}" ]] && rm -rf "${d}"
  done
  for f in ${TMP_CLEANUP_FILES[@]+"${TMP_CLEANUP_FILES[@]}"}; do
    [[ -n "${f}" && -f "${f}" ]] && rm -f "${f}"
  done
}
trap cleanup_temp_paths EXIT

usage() {
  cat <<EOF
Usage: ./deploy.sh [OPTIONS]

Deploy TuGantry on ${CLOUD_DISPLAY_NAME} with OpenTofu + Apache APISIX + Kustomize.

Options:
  --plan                        Run OpenTofu init + plan only (no changes applied)
  --infra-only                  Apply OpenTofu infrastructure & render manifests only
  --apply                       Full deployment (infra + APISIX + Kustomize; default)
  --k8s-only                    Skip OpenTofu apply; deploy/update Helm & K8s manifests only
  --extension-dir DIR           Layer an enterprise extension Kustomize directory
  --extension-secret-file FILE  Apply extension Secret YAML before Kustomize resources
  --extension-image-registry R  Override container image registry for extension workloads
  --extension-image-tag TAG     Override container image tag for extension workloads
  --yes, --auto-approve         Skip interactive confirmation prompts
  --destroy                     Clean up K8s LoadBalancer Services and destroy OpenTofu infra
  -h, --help                    Show this help message
EOF
}

if [[ "${TUGANTRY_DEPLOY_COMMON_LIB_ONLY:-0}" != "1" ]]; then
while [[ $# -gt 0 ]]; do
  case "$1" in
    --plan)
      MODE="plan"
      shift
      ;;
    --infra-only)
      MODE="infra-only"
      shift
      ;;
    --apply)
      MODE="deploy"
      shift
      ;;
    --k8s-only)
      MODE="k8s-only"
      shift
      ;;
    --extension-dir)
      [[ $# -ge 2 ]] || { echo "ERROR: --extension-dir requires a value" >&2; exit 1; }
      EXT_DIR_ARG="$2"
      shift 2
      ;;
    --extension-secret-file)
      [[ $# -ge 2 ]] || { echo "ERROR: --extension-secret-file requires a value" >&2; exit 1; }
      EXT_SECRET_FILE_ARG="$2"
      shift 2
      ;;
    --extension-image-registry)
      [[ $# -ge 2 ]] || { echo "ERROR: --extension-image-registry requires a value" >&2; exit 1; }
      EXT_IMAGE_REGISTRY_ARG="$2"
      shift 2
      ;;
    --extension-image-tag)
      [[ $# -ge 2 ]] || { echo "ERROR: --extension-image-tag requires a value" >&2; exit 1; }
      EXT_IMAGE_TAG_ARG="$2"
      shift 2
      ;;
    --yes|--auto-approve)
      AUTO_APPROVE="true"
      shift
      ;;
    --destroy)
      MODE="destroy"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "ERROR: Unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done
fi

log_step() {
  echo ""
  echo "==> $*"
}

require_cmd() {
  local cmd="$1"
  if ! command -v "${cmd}" >/dev/null 2>&1; then
    echo "ERROR: Required command not found in PATH: ${cmd}" >&2
    exit 1
  fi
}

resolve_tf_bin() {
  if command -v tofu >/dev/null 2>&1; then
    echo "tofu"
  elif command -v terraform >/dev/null 2>&1; then
    echo "terraform"
  else
    echo "ERROR: Neither OpenTofu ('tofu') nor Terraform ('terraform') is installed." >&2
    exit 1
  fi
}

resolve_path() {
  local raw="$1"
  local base_dir="${2:-${SCRIPT_DIR}}"
  python3 - "$raw" "$base_dir" <<'PY'
import os, sys
raw, base_dir = sys.argv[1], sys.argv[2]
if not raw:
    print("")
elif os.path.isabs(raw):
    print(os.path.normpath(raw))
else:
    print(os.path.normpath(os.path.join(base_dir, raw)))
PY
}

tf_output_raw() {
  local name="$1"
  "${TF_BIN}" -chdir="${SCRIPT_DIR}" output -raw "${name}" 2>/dev/null || true
}

tfvars_has_key() {
  local key="$1"
  [[ -f "${SCRIPT_DIR}/terraform.tfvars" ]] && grep -Eq "^[[:space:]]*${key}[[:space:]]*=" "${SCRIPT_DIR}/terraform.tfvars"
}

run_tf_action() {
  local action="$1"
  local tf_vars=()
  if [[ -n "${EXT_DIR_ARG}" ]]; then
    tf_vars+=(-var "extension_dir=${EXT_DIR_ARG}")
  fi
  if [[ -n "${EXT_SECRET_FILE_ARG}" ]]; then
    tf_vars+=(-var "extension_secret_file=${EXT_SECRET_FILE_ARG}")
  fi
  if [[ -n "${EXT_IMAGE_REGISTRY_ARG}" ]]; then
    tf_vars+=(-var "extension_image_registry=${EXT_IMAGE_REGISTRY_ARG}")
  fi
  if [[ -n "${EXT_IMAGE_TAG_ARG}" ]]; then
    tf_vars+=(-var "extension_image_tag=${EXT_IMAGE_TAG_ARG}")
  fi

  local approve_flags=()
  if [[ "${AUTO_APPROVE}" == "true" ]]; then
    approve_flags+=(-auto-approve)
  fi

  "${TF_BIN}" -chdir="${SCRIPT_DIR}" "${action}" ${tf_vars[@]+"${tf_vars[@]}"} ${approve_flags[@]+"${approve_flags[@]}"}
}

load_deploy_env() {
  local env_file="${SCRIPT_DIR}/generated/deploy.env"
  if [[ ! -f "${env_file}" ]]; then
    echo "ERROR: Rendered deploy.env not found at ${env_file}. Run OpenTofu apply first." >&2
    exit 1
  fi
  # shellcheck disable=SC1090
  source "${env_file}"

  # Allow CLI extension flags in --k8s-only mode to override persisted deploy.env values.
  if [[ -n "${EXT_DIR_ARG}" ]]; then
    EXTENSION_DIR="${EXT_DIR_ARG}"
  fi
  if [[ -n "${EXT_SECRET_FILE_ARG}" ]]; then
    EXTENSION_SECRET_FILE="${EXT_SECRET_FILE_ARG}"
  fi
  if [[ -n "${EXT_IMAGE_REGISTRY_ARG}" ]]; then
    EXTENSION_IMAGE_REGISTRY="${EXT_IMAGE_REGISTRY_ARG}"
  fi
  if [[ -n "${EXT_IMAGE_TAG_ARG}" ]]; then
    EXTENSION_IMAGE_TAG="${EXT_IMAGE_TAG_ARG}"
  fi

  export KUBECONFIG="${SCRIPT_DIR}/generated/kubeconfig"
  if [[ ! -f "${KUBECONFIG}" ]]; then
    echo "ERROR: Rendered kubeconfig not found at ${KUBECONFIG}." >&2
    exit 1
  fi
}

sync_k8s_base() {
  local target_k8s_dir="$1"
  mkdir -p "${target_k8s_dir}/base"
  rm -rf "${target_k8s_dir}/base/"* "${target_k8s_dir}/workers"

  local f
  for f in "${REPO_ROOT}/deploy/k8s/"*.yaml; do
    local base_name
    base_name="$(basename "${f}")"
    case "${base_name}" in
      kustomization.yaml|secret.example.yaml|apisix-egress.example.yaml)
        continue
        ;;
      *)
        cp "${f}" "${target_k8s_dir}/base/${base_name}"
        ;;
    esac
  done

  if [[ -d "${REPO_ROOT}/deploy/k8s/workers" ]]; then
    cp -R "${REPO_ROOT}/deploy/k8s/workers" "${target_k8s_dir}/workers"
  fi
}

rewrite_public_url_in_kustomize_dir() {
  local k8s_dir="$1"
  local new_url="$2"
  local new_frp_host="${3:-}"
  local placeholder_http="${PUBLIC_SCHEME}://localhost:3000"
  local file
  for file in "${k8s_dir}/patches/configmap.yaml" "${k8s_dir}/patches/keycloak-realm.yaml"; do
    [[ -f "${file}" ]] || continue
    python3 - "${file}" "${placeholder_http}" "${new_url}" "${new_frp_host}" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1])
old, new, frp_host = sys.argv[2], sys.argv[3], sys.argv[4]
text = p.read_text(encoding="utf-8")
if "http://localhost:3000" in text:
    text = text.replace("http://localhost:3000", new)
if "https://localhost:3000" in text:
    text = text.replace("https://localhost:3000", new)
if old in text:
    text = text.replace(old, new)
if frp_host and "pending-clb-ip.tugantry.local" in text:
    text = text.replace("pending-clb-ip.tugantry.local", frp_host)
p.write_text(text, encoding="utf-8")
PY
  done
}

prepare_extension_secrets() {
  local ext_dir_raw="${1:-}"
  local secret_file_raw="${2:-}"
  local resolved_secret=""

  if [[ -n "${secret_file_raw}" ]]; then
    resolved_secret="$(resolve_path "${secret_file_raw}" "${SCRIPT_DIR}")"
    if [[ ! -f "${resolved_secret}" ]]; then
      echo "ERROR: Extension secret file not found: ${resolved_secret}" >&2
      exit 1
    fi
  elif [[ -n "${ext_dir_raw}" ]]; then
    local ext_dir_abs
    ext_dir_abs="$(resolve_path "${ext_dir_raw}" "${SCRIPT_DIR}")"
    if [[ -f "${ext_dir_abs}/secret.local.yaml" ]]; then
      resolved_secret="${ext_dir_abs}/secret.local.yaml"
    elif [[ -f "${ext_dir_abs}/secret.example.yaml" ]]; then
      local rendered_bootstrap
      rendered_bootstrap="$(mktemp "${TMPDIR:-/tmp}/tugantry-ext-bootstrap.XXXXXX.yaml")"
      TMP_CLEANUP_FILES+=("${rendered_bootstrap}")
      python3 - "${ext_dir_abs}/secret.example.yaml" "${NAMESPACE}" "${rendered_bootstrap}" <<'PY'
import pathlib
import re
import secrets
import sys

src = pathlib.Path(sys.argv[1])
namespace = sys.argv[2]
dst = pathlib.Path(sys.argv[3])

internal_token_markers = (
    "worker_token", "worker-token", "internal_token", "internal-token",
    "service_token", "service-token", "auth_token", "auth-token",
)

docs = re.split(r"(?m)^---\s*$", src.read_text(encoding="utf-8"))
out_docs = []
bootstrapped = []
for raw_doc in docs:
    lines = raw_doc.splitlines()
    if not any(ln.strip() and not ln.lstrip().startswith("#") for ln in lines):
        continue
    out_lines = []
    in_metadata = False
    has_namespace = False
    in_data = False
    secret_name = "secret"
    for line in lines:
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            out_lines.append(line)
            continue
        indent = len(line) - len(line.lstrip(" "))
        if indent == 0:
            if in_metadata and not has_namespace:
                out_lines.append(f"  namespace: {namespace}")
                has_namespace = True
            in_metadata = stripped.startswith("metadata:")
            in_data = stripped.startswith("stringData:") or stripped.startswith("data:")
            out_lines.append(line)
            continue
        if in_metadata:
            if stripped.startswith("name:"):
                secret_name = stripped.split(":", 1)[1].strip().strip("'\"")
            if stripped.startswith("namespace:"):
                out_lines.append(f"{' ' * indent}namespace: {namespace}")
                has_namespace = True
                continue
            out_lines.append(line)
            continue
        if in_data and ":" in stripped:
            key, _, val_part = line.partition(":")
            key_clean = key.strip().strip("'\"")
            val_clean = val_part.strip()
            if val_clean.startswith('"') and val_clean.endswith('"'):
                unquoted = val_clean[1:-1]
            elif val_clean.startswith("'") and val_clean.endswith("'"):
                unquoted = val_clean[1:-1]
            else:
                unquoted = val_clean
            lk = key_clean.lower()
            if unquoted.startswith("replace-with-"):
                if any(m in lk for m in internal_token_markers) or lk in ("token", "secret"):
                    new_val = secrets.token_hex(24)
                    out_lines.append(f'{key}: "{new_val}"')
                else:
                    out_lines.append(f'{key}: ""')
                    bootstrapped.append(f"{secret_name}/{key_clean}")
                continue
        out_lines.append(line)
    if in_metadata and not has_namespace:
        out_lines.append(f"  namespace: {namespace}")
    out_docs.append("\n".join(out_lines))

dst.write_text("\n---\n".join(out_docs) + "\n", encoding="utf-8")
dst.chmod(0o600)
if bootstrapped:
    print(f"Bootstrapped extension Secret with empty external keys: {', '.join(bootstrapped)}", file=sys.stderr)
PY
      local sec_names sec_name
      sec_names="$(python3 - "${rendered_bootstrap}" <<'PY'
import pathlib, re, sys
for doc in re.split(r"(?m)^---\s*$", pathlib.Path(sys.argv[1]).read_text(encoding="utf-8")):
    m = re.search(r"(?ms)^metadata:\s*\n(?:[ \t]+[^\n]*\n)*?[ \t]+name:\s*([A-Za-z0-9._-]+)", doc)
    if m:
        print(m.group(1))
PY
)"
      local all_exist="true"
      for sec_name in ${sec_names}; do
        if ! kubectl -n "${NAMESPACE}" get secret "${sec_name}" >/dev/null 2>&1; then
          all_exist="false"
          break
        fi
      done
      if [[ "${all_exist}" == "false" ]]; then
        kubectl -n "${NAMESPACE}" apply -f "${rendered_bootstrap}"
      else
        echo "  Existing extension Secret(s) found in ${NAMESPACE}; preserving current secret values."
      fi
      return 0
    fi
  fi

  [[ -n "${resolved_secret}" ]] || return 0

  local rendered_secret
  rendered_secret="$(mktemp "${TMPDIR:-/tmp}/tugantry-ext-secret.XXXXXX.yaml")"
  TMP_CLEANUP_FILES+=("${rendered_secret}")

  # Normalize namespace cleanly across multi-document Secret YAML without external PyYAML dependency.
  kubectl apply --dry-run=client -n "${NAMESPACE}" -f "${resolved_secret}" -o yaml > "${rendered_secret}"
  kubectl -n "${NAMESPACE}" apply -f "${rendered_secret}"
}

prepare_kustomize_dir() {
  local base_k8s_dir="$1"
  local ext_dir_raw="${2:-}"
  local ext_reg="${3:-}"
  local ext_tag="${4:-}"
  local effective_url="${5:-}"

  local ext_deps_file="${6:-}"
  local effective_frp_host="${7:-}"

  local work_dir
  work_dir="$(mktemp -d "${TMPDIR:-/tmp}/tugantry-kustomize.XXXXXX")"
  TMP_CLEANUP_DIRS+=("${work_dir}")

  mkdir -p "${work_dir}/platform"
  cp -R "${base_k8s_dir}/." "${work_dir}/platform/"
  if [[ -n "${effective_url}" || -n "${effective_frp_host}" ]]; then
    rewrite_public_url_in_kustomize_dir "${work_dir}/platform" "${effective_url:-${PUBLIC_URL}}" "${effective_frp_host}"
  fi

  if [[ -n "${ext_deps_file}" ]]; then
    : > "${ext_deps_file}"
  fi

  if [[ -z "${ext_dir_raw}" ]]; then
    echo "${work_dir}/platform"
    return 0
  fi

  local ext_dir_abs
  ext_dir_abs="$(resolve_path "${ext_dir_raw}" "${SCRIPT_DIR}")"
  if [[ ! -d "${ext_dir_abs}" || ! -f "${ext_dir_abs}/kustomization.yaml" ]]; then
    echo "ERROR: Invalid extension_dir (missing kustomization.yaml): ${ext_dir_abs}" >&2
    exit 1
  fi

  mkdir -p "${work_dir}/extension"
  cp -R "${ext_dir_abs}/." "${work_dir}/extension/"

  local effective_ext_tag="${ext_tag}"
  if [[ -z "${effective_ext_tag}" && -n "${ext_reg}" ]]; then
    effective_ext_tag="${WORKER_IMAGE_TAG:-${IMAGE_TAG}}"
  fi

  python3 - "${work_dir}/extension/kustomization.yaml" "${work_dir}/extension" "${NAMESPACE}" "${ext_reg}" "${effective_ext_tag}" "${IMAGE_PULL_SECRET_NAME:-}" "${ext_deps_file}" <<'PY'
import json
import pathlib
import re
import sys

kust_path = pathlib.Path(sys.argv[1])
ext_dir = pathlib.Path(sys.argv[2])
namespace = sys.argv[3]
ext_reg = sys.argv[4].strip().rstrip("/")
ext_tag = sys.argv[5].strip()
pull_secret = sys.argv[6].strip()
ext_deps_file = sys.argv[7].strip() if len(sys.argv) > 7 else ""

text = kust_path.read_text(encoding="utf-8")

# Replace upstream deploy/k8s reference inside extension's resources list with ../platform.
lines = text.splitlines()
out_lines = []
replaced_base = False
for line in lines:
    if re.match(r"^\s*namespace:\s*\S+", line):
        out_lines.append(f"namespace: {namespace}")
        continue
    m = re.match(r"^(\s*-\s+)(.+?)\s*$", line)
    if m and m.group(2).rstrip("/").endswith("deploy/k8s"):
        if not replaced_base:
            out_lines.append(f"{m.group(1)}../platform")
            replaced_base = True
        continue
    out_lines.append(line)

if not replaced_base:
    # Ensure ../platform is present under resources:
    final_lines = []
    inserted = False
    for line in out_lines:
        final_lines.append(line)
        if not inserted and re.match(r"^resources:\s*$", line):
            final_lines.append("  - ../platform")
            inserted = True
    if not inserted:
        final_lines.extend(["resources:", "  - ../platform"])
    out_lines = final_lines

# Discover extension workload images and workload resources for optional registry/tag/pullSecret injection.
image_rewrites = {}
workloads = []
for yaml_path in sorted(ext_dir.rglob("*.yaml")) + sorted(ext_dir.rglob("*.yml")):
    if yaml_path.name == "kustomization.yaml":
        continue
    content = yaml_path.read_text(encoding="utf-8", errors="ignore")
    for doc in re.split(r"(?m)^---\s*$", content):
        kind_m = re.search(r"(?m)^kind:\s*(Deployment|StatefulSet|DaemonSet)\s*$", doc)
        name_m = re.search(r"(?ms)^metadata:\s*\n(?:[ \t]+[^\n]*\n)*?[ \t]+name:\s*([A-Za-z0-9._-]+)", doc)
        if kind_m and name_m:
            workloads.append((kind_m.group(1), name_m.group(1)))
        for img_m in re.finditer(r"(?m)^\s*-?\s*image:\s*([^\s#]+)", doc):
            full_img = img_m.group(1).strip("'\"")
            if ":" in full_img.rsplit("/", 1)[-1]:
                repo, tag = full_img.rsplit(":", 1)
            else:
                repo, tag = full_img, "latest"
            if ext_reg or ext_tag:
                short_name = repo.rsplit("/", 1)[-1]
                new_repo = f"{ext_reg}/{short_name}" if ext_reg else repo
                new_tag = ext_tag if ext_tag else tag
                image_rewrites[repo] = (new_repo, new_tag)

wrapper_path = ext_dir.parent / "overlay" / "kustomization.yaml"
wrapper_path.parent.mkdir(parents=True, exist_ok=True)
kust_path.write_text("\n".join(out_lines) + "\n", encoding="utf-8")

wrapper = [
    "apiVersion: kustomize.config.k8s.io/v1beta1",
    "kind: Kustomization",
    f"namespace: {namespace}",
    "resources:",
    "  - ../extension",
]
if image_rewrites:
    wrapper.append("images:")
    for old_repo, (new_repo, new_tag) in sorted(image_rewrites.items()):
        wrapper.extend([
            f"  - name: {json.dumps(old_repo)}",
            f"    newName: {json.dumps(new_repo)}",
            f"    newTag: {json.dumps(new_tag)}",
        ])

if pull_secret and workloads:
    wrapper.append("patches:")
    for kind, wname in sorted(set(workloads)):
        wrapper.extend([
            "  - target:",
            "      group: apps",
            "      version: v1",
            f"      kind: {kind}",
            f"      name: {json.dumps(wname)}",
            "    patch: |-",
            "      - op: add",
            "        path: /spec/template/spec/imagePullSecrets",
            "        value:",
            f"          - name: {json.dumps(pull_secret)}",
        ])

wrapper_path.write_text("\n".join(wrapper) + "\n", encoding="utf-8")
if ext_deps_file:
    dep_names = [wname for kind, wname in workloads if kind == "Deployment"]
    pathlib.Path(ext_deps_file).write_text("".join(f"{n}\n" for n in dict.fromkeys(dep_names)), encoding="utf-8")
PY

  echo "${work_dir}/overlay"
}

cleanup_k8s_loadbalancers() {
  local kubeconfig_path="${SCRIPT_DIR}/generated/kubeconfig"
  [[ -f "${kubeconfig_path}" ]] || return 0
  command -v kubectl >/dev/null 2>&1 || return 0

  if [[ -f "${SCRIPT_DIR}/generated/deploy.env" ]]; then
    # shellcheck disable=SC1090
    source "${SCRIPT_DIR}/generated/deploy.env" || true
  fi

  local ns="${NAMESPACE:-tugantry}"
  local apisix_ns="${APISIX_NAMESPACE:-ingress-apisix}"
  export KUBECONFIG="${kubeconfig_path}"

  if ! kubectl version --request-timeout=10s >/dev/null 2>&1; then
    echo "Skipping cluster pre-cleanup: kube-apiserver is unreachable."
    return 0
  fi

  log_step "Cleaning up Kubernetes LoadBalancer Services / Ingresses before destroy"
  kubectl -n "${ns}" delete ingress --all --ignore-not-found --timeout=60s || true

  if [[ "${INSTALL_APISIX_HELM:-false}" == "true" ]] && command -v helm >/dev/null 2>&1; then
    echo "  Uninstalling Helm release ${APISIX_RELEASE_NAME:-apisix} in ${apisix_ns}..."
    helm -n "${apisix_ns}" uninstall "${APISIX_RELEASE_NAME:-apisix}" --wait >/dev/null 2>&1 || true
    local attempt
    for attempt in $(seq 1 24); do
      if ! kubectl -n "${apisix_ns}" get svc "${APISIX_RELEASE_NAME:-apisix}-gateway" >/dev/null 2>&1; then
        break
      fi
      sleep 5
    done
  fi

  local target_ns svc_names svc
  for target_ns in "${ns}" "${apisix_ns}"; do
    svc_names="$(kubectl -n "${target_ns}" get svc -o jsonpath='{range .items[?(@.spec.type=="LoadBalancer")]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)"
    for svc in ${svc_names}; do
      echo "  Deleting LoadBalancer Service ${target_ns}/${svc}..."
      kubectl -n "${target_ns}" delete svc "${svc}" --ignore-not-found --timeout=120s || true
    done
  done

  echo "  Deleting workloads and PVCs in ${ns}..."
  kubectl -n "${ns}" delete deploy,sts,ds,pvc --all --ignore-not-found=true --wait=true --timeout=60s || true
}

install_apisix() {
  [[ "${INSTALL_APISIX_HELM:-false}" == "true" ]] || return 0
  require_cmd helm

  log_step "Installing/upgrading Apache APISIX gateway in namespace ${APISIX_NAMESPACE}"
  kubectl create namespace "${APISIX_NAMESPACE}" --dry-run=client -o yaml | kubectl apply -f -
  helm repo add --force-update apisix https://apache.github.io/apisix-helm-chart >/dev/null 2>&1 || true
  helm repo update apisix >/dev/null

  local version_flags=()
  if [[ -n "${APISIX_CHART_VERSION:-}" ]]; then
    version_flags+=(--version "${APISIX_CHART_VERSION}")
  fi

  # Do not pass --wait before setting publishNotReadyAddresses=true on apisix-admin,
  # otherwise APISIX standalone mode deadlocks waiting for ingress-controller sync.
  helm upgrade --install "${APISIX_RELEASE_NAME}" apisix/apisix \
    -n "${APISIX_NAMESPACE}" \
    -f "${SCRIPT_DIR}/generated/apisix-values.yaml" \
    ${version_flags[@]+"${version_flags[@]}"}

  # Allow ingress-controller / adc to reach APISIX Admin endpoints even before readiness settles.
  local admin_svc="${APISIX_RELEASE_NAME}-admin"
  if kubectl -n "${APISIX_NAMESPACE}" get svc "${admin_svc}" >/dev/null 2>&1; then
    kubectl -n "${APISIX_NAMESPACE}" patch svc "${admin_svc}" \
      --type=merge -p '{"spec":{"publishNotReadyAddresses":true}}' >/dev/null || true
  fi

  # Wait for APISIX CRDs to be Established when bundled.
  local crd
  for crd in httproutes.gateway.networking.k8s.io backendtrafficpolicies.apisix.apache.org apisixroutes.apisix.apache.org apisixupstreams.apisix.apache.org apisixpluginconfigs.apisix.apache.org apisixconsumers.apisix.apache.org; do
    if kubectl get crd "${crd}" >/dev/null 2>&1; then
      kubectl wait --for=condition=Established "crd/${crd}" --timeout=60s >/dev/null || true
    fi
  done

  # Work around initial GatewayProxy targetRefs watch race in apisix-ingress-controller.
  local ctrl_dep="${APISIX_RELEASE_NAME}-ingress-controller"
  if kubectl -n "${APISIX_NAMESPACE}" get deployment "${ctrl_dep}" >/dev/null 2>&1; then
    kubectl -n "${APISIX_NAMESPACE}" rollout status "deployment/${ctrl_dep}" --timeout=10m || true
    local ctrl_logs
    ctrl_logs="$(kubectl -n "${APISIX_NAMESPACE}" logs "deployment/${ctrl_dep}" --all-containers=true --tail=50 2>/dev/null || true)"
    if echo "${ctrl_logs}" | grep -qiE 'targetRefs|GatewayProxy|no matches for kind|failed to sync'; then
      echo "  Restarting ${ctrl_dep} so APISIX GatewayProxy/targetRefs watches settle..."
      kubectl -n "${APISIX_NAMESPACE}" rollout restart "deployment/${ctrl_dep}" >/dev/null
      kubectl -n "${APISIX_NAMESPACE}" rollout status "deployment/${ctrl_dep}" --timeout=10m
    fi
  fi

  if kubectl -n "${APISIX_NAMESPACE}" get deployment "${APISIX_RELEASE_NAME}" >/dev/null 2>&1; then
    kubectl -n "${APISIX_NAMESPACE}" rollout status "deployment/${APISIX_RELEASE_NAME}" --timeout=10m
  fi
}

CLB_HOST=""
wait_for_apisix_clb() {
  [[ "${INSTALL_APISIX_HELM:-false}" == "true" ]] || return 0
  local gw_svc="${APISIX_RELEASE_NAME}-gateway"
  log_step "Waiting for APISIX LoadBalancer external IP/hostname (${APISIX_NAMESPACE}/${gw_svc})"

  local attempt host
  for attempt in $(seq 1 40); do
    host="$(kubectl -n "${APISIX_NAMESPACE}" get svc "${gw_svc}" -o jsonpath='{.status.loadBalancer.ingress[0].ip}' 2>/dev/null || true)"
    if [[ -z "${host}" ]]; then
      host="$(kubectl -n "${APISIX_NAMESPACE}" get svc "${gw_svc}" -o jsonpath='{.status.loadBalancer.ingress[0].hostname}' 2>/dev/null || true)"
    fi
    if [[ -n "${host}" ]]; then
      CLB_HOST="${host}"
      echo "  APISIX CLB endpoint: ${CLB_HOST}"
      return 0
    fi
    sleep 3
  done

  echo "WARNING: Timed out waiting for ${APISIX_NAMESPACE}/${gw_svc} LoadBalancer IP." >&2
}

ensure_cluster_ca() {
  local tls_dir="$1"
  local ca_key="${tls_dir}/ca.key"
  local ca_crt="${tls_dir}/ca.crt"
  local ca_cnf="${tls_dir}/ca.cnf"

  mkdir -p "${tls_dir}"
  chmod 0700 "${tls_dir}"

  if [[ ! -s "${ca_key}" || ! -s "${ca_crt}" ]]; then
    cat > "${ca_cnf}" <<'EOF'
[req]
distinguished_name = dn
x509_extensions = v3_ca
prompt = no

[dn]
CN = TuGantry Self-Signed CA

[v3_ca]
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid:always,issuer
basicConstraints = critical, CA:true
keyUsage = critical, digitalSignature, cRLSign, keyCertSign
EOF
    openssl genrsa -out "${ca_key}" 2048 >/dev/null 2>&1
    chmod 0600 "${ca_key}"
    openssl req -x509 -new -nodes -key "${ca_key}" -sha256 -days 3650 \
      -config "${ca_cnf}" -out "${ca_crt}" >/dev/null 2>&1
    chmod 0644 "${ca_crt}"
    rm -f "${ca_cnf}"
  fi
}

build_san_spec() {
  local endpoint_host="$1"
  local fallback_sni="$2"
  local primary_domain="${3:-}"
  local san_entries=("DNS:${fallback_sni}")
  local cn="${fallback_sni}"
  if [[ -n "${primary_domain}" ]]; then
    san_entries+=("DNS:${primary_domain}")
    cn="${primary_domain}"
  fi
  if [[ "${endpoint_host}" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ || "${endpoint_host}" == *:* ]]; then
    san_entries+=("IP:${endpoint_host}")
    [[ -z "${primary_domain}" ]] && cn="${endpoint_host}"
  elif [[ -n "${endpoint_host}" && "${endpoint_host}" != "${primary_domain}" ]]; then
    san_entries+=("DNS:${endpoint_host}")
    [[ -z "${primary_domain}" ]] && cn="${endpoint_host}"
  fi
  local san_list=""
  local entry
  for entry in "${san_entries[@]}"; do
    san_list="${san_list:+${san_list},}${entry}"
  done
  printf '%s\n%s\n' "${cn}" "${san_list}"
}

issue_signed_server_cert() {
  local tls_dir="$1"
  local prefix="$2"
  local target_id="$3"
  local san_list="$4"
  local cn="$5"

  local ca_key="${tls_dir}/ca.key"
  local ca_crt="${tls_dir}/ca.crt"
  local srv_key="${tls_dir}/${prefix}.key"
  local srv_csr="${tls_dir}/${prefix}.csr"
  local leaf_crt="${tls_dir}/${prefix}.leaf.crt"
  local srv_crt="${tls_dir}/${prefix}.crt"
  local srv_ext="${tls_dir}/${prefix}.ext"
  local marker="${tls_dir}/.${prefix}.target"
  if [[ "${prefix}" == "tls" ]]; then
    marker="${tls_dir}/.target"
  fi

  local prev_target=""
  if [[ -f "${marker}" ]]; then
    prev_target="$(cat "${marker}")"
  fi

  if [[ "${prev_target}" != "${target_id}" || ! -s "${srv_key}" || ! -s "${srv_crt}" ]] || ! openssl x509 -checkend 2592000 -noout -in "${srv_crt}" >/dev/null 2>&1; then
    cat > "${srv_ext}" <<EOF
authorityKeyIdentifier = keyid,issuer
basicConstraints = critical, CA:false
keyUsage = critical, digitalSignature, keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = ${san_list}
EOF
    openssl genrsa -out "${srv_key}" 2048 >/dev/null 2>&1
    chmod 0600 "${srv_key}"
    openssl req -new -key "${srv_key}" -subj "/CN=${cn}" -out "${srv_csr}" >/dev/null 2>&1
    openssl x509 -req -in "${srv_csr}" -CA "${ca_crt}" -CAkey "${ca_key}" -CAcreateserial \
      -out "${leaf_crt}" -days 365 -sha256 -extfile "${srv_ext}" >/dev/null 2>&1
    cat "${leaf_crt}" "${ca_crt}" > "${srv_crt}"
    chmod 0644 "${srv_crt}"
    printf '%s' "${target_id}" > "${marker}"
    rm -f "${srv_csr}" "${leaf_crt}" "${srv_ext}" "${tls_dir}/ca.srl"
  fi
}

ensure_self_signed_tls() {
  [[ "${ENABLE_SELF_SIGNED_HTTPS:-false}" == "true" ]] || return 0
  local endpoint_host="${1:-${PUBLIC_DOMAIN:-}}"
  local secret_name="${SELF_SIGNED_TLS_SECRET_NAME:-tugantry-self-signed-tls}"
  local fallback_sni="${TLS_FALLBACK_SNI:-ip-fallback.tugantry.local}"
  local tls_dir="${SCRIPT_DIR}/generated/tls"

  if [[ -z "${endpoint_host}" ]]; then
    echo "WARNING: enable_self_signed_https=true, but neither public_domain nor CLB host is available; skipping self-signed TLS." >&2
    return 0
  fi

  log_step "Ensuring self-signed CA, HTTPS Secret ${NAMESPACE}/${secret_name}, and OIDC CA ConfigMap"
  ensure_cluster_ca "${tls_dir}"

  local san_meta cn san_list
  san_meta="$(build_san_spec "${endpoint_host}" "${fallback_sni}" "${PUBLIC_DOMAIN:-}")"
  cn="$(echo "${san_meta}" | sed -n '1p')"
  san_list="$(echo "${san_meta}" | sed -n '2p')"
  issue_signed_server_cert "${tls_dir}" "tls" "${endpoint_host}" "${san_list}" "${cn}"

  kubectl -n "${NAMESPACE}" create secret tls "${secret_name}" \
    --cert="${tls_dir}/tls.crt" \
    --key="${tls_dir}/tls.key" \
    --dry-run=client -o yaml | kubectl apply -f -
  kubectl -n "${NAMESPACE}" create configmap tugantry-oidc-ca \
    --from-file=ca.crt="${tls_dir}/ca.crt" \
    --dry-run=client -o yaml | kubectl apply -f -
}

ensure_connector_frp_tls() {
  [[ "${ENABLE_CONNECTOR_FRP:-false}" == "true" ]] || return 0
  local fallback_sni="${TLS_FALLBACK_SNI:-ip-fallback.tugantry.local}"
  local frp_host="${1:-${fallback_sni}}"
  if [[ -z "${frp_host}" ]]; then
    frp_host="${fallback_sni}"
  fi
  local tls_dir="${SCRIPT_DIR}/generated/tls"

  log_step "Ensuring Connector FRP TLS Secret (${NAMESPACE}/tugantry-connector-frp-tls) and CA ConfigMap (${NAMESPACE}/tugantry-connector-ca)"
  ensure_cluster_ca "${tls_dir}"

  local san_meta cn san_list
  san_meta="$(build_san_spec "${frp_host}" "${fallback_sni}" "${PUBLIC_DOMAIN:-}")"
  cn="$(echo "${san_meta}" | sed -n '1p')"
  san_list="$(echo "${san_meta}" | sed -n '2p')"
  issue_signed_server_cert "${tls_dir}" "connector-frp" "${frp_host}" "${san_list}" "${cn}"

  kubectl -n "${NAMESPACE}" create secret tls tugantry-connector-frp-tls \
    --cert="${tls_dir}/connector-frp.crt" \
    --key="${tls_dir}/connector-frp.key" \
    --dry-run=client -o yaml | kubectl apply -f -
  kubectl -n "${NAMESPACE}" create configmap tugantry-connector-ca \
    --from-file=ca.crt="${tls_dir}/ca.crt" \
    --dry-run=client -o yaml | kubectl apply -f -
}

wait_for_workloads() {
  local ext_deps_file="${1:-}"
  log_step "Waiting for TuGantry workloads in namespace ${NAMESPACE}"

  if kubectl -n "${NAMESPACE}" get statefulset tugantry-postgres >/dev/null 2>&1; then
    kubectl -n "${NAMESPACE}" rollout status statefulset/tugantry-postgres --timeout=300s
  fi
  if kubectl -n "${NAMESPACE}" get deployment tugantry-keycloak >/dev/null 2>&1; then
    kubectl -n "${NAMESPACE}" rollout status deployment/tugantry-keycloak --timeout=480s
  fi
  if kubectl -n "${NAMESPACE}" get deployment tugantry-litellm >/dev/null 2>&1; then
    kubectl -n "${NAMESPACE}" rollout status deployment/tugantry-litellm --timeout=300s
  fi

  kubectl -n "${NAMESPACE}" rollout status deployment/tugantry-backend --timeout=300s
  kubectl -n "${NAMESPACE}" rollout status deployment/tugantry-frontend --timeout=300s

  local opt_dep
  for opt_dep in tugantry-storage-controller tugantry-connector-downloads tugantry-android-downloads; do
    if kubectl -n "${NAMESPACE}" get deployment "${opt_dep}" >/dev/null 2>&1; then
      kubectl -n "${NAMESPACE}" rollout status "deployment/${opt_dep}" --timeout=180s
    fi
  done
  if kubectl -n "${NAMESPACE}" get statefulset tugantry-connector-frps >/dev/null 2>&1; then
    kubectl -n "${NAMESPACE}" rollout status statefulset/tugantry-connector-frps --timeout=180s
  fi
  if [[ "${ENABLE_WORKERS:-false}" == "true" ]]; then
    local w_dep
    for w_dep in \
      tugantry-markitdown-worker \
      tugantry-chart-worker \
      tugantry-media-worker \
      tugantry-ocr-adapter \
      tugantry-qichacha-worker \
      tugantry-gcx-worker \
      tugantry-video-index-worker \
      tugantry-xiaohongshu-worker
    do
      if kubectl -n "${NAMESPACE}" get deployment "${w_dep}" >/dev/null 2>&1; then
        kubectl -n "${NAMESPACE}" rollout status "deployment/${w_dep}" --timeout=300s
      fi
    done
  fi
  if [[ -n "${ext_deps_file}" && -f "${ext_deps_file}" ]]; then
    local ext_dep
    while IFS= read -r ext_dep; do
      [[ -n "${ext_dep}" ]] || continue
      if kubectl -n "${NAMESPACE}" get deployment "${ext_dep}" >/dev/null 2>&1; then
        kubectl -n "${NAMESPACE}" rollout status "deployment/${ext_dep}" --timeout=300s
      fi
    done < "${ext_deps_file}"
  fi
}

print_deploy_summary() {
  local effective_url="$1"
  echo ""
  echo "========================================================================"
  echo "TuGantry deployment complete on ${CLOUD_DISPLAY_NAME}"
  echo "========================================================================"
  echo "KUBECONFIG:    ${KUBECONFIG}"
  echo "Namespace:     ${NAMESPACE}"
  echo "Public URL:    ${effective_url}"
  echo "Auth Mode:     ${AUTH_MODE}"
  if [[ -n "${CLB_HOST}" ]]; then
    echo "APISIX CLB:    ${CLB_HOST}"
  fi
  if [[ "${ENABLE_SELF_SIGNED_HTTPS:-false}" == "true" && -f "${SCRIPT_DIR}/generated/tls/ca.crt" ]]; then
    echo "Self-Signed CA: ${SCRIPT_DIR}/generated/tls/ca.crt (${effective_url}/api/v1/connectors/ca.crt)"
  fi
  if [[ "${ENABLE_CONNECTOR_FRP:-false}" == "true" ]]; then
    local effective_frp_host="${CONNECTOR_FRP_HOST:-${PUBLIC_DOMAIN:-${CLB_HOST}}}"
    if [[ -n "${effective_frp_host}" ]]; then
      echo "Connector FRP: ${effective_frp_host}:${CONNECTOR_FRP_PORT:-7000}"
    fi
  fi
  if [[ "${ENABLE_CONNECTOR_DOWNLOADS:-false}" == "true" ]]; then
    echo "Connector DL:  ${effective_url}/downloads/connector/manifest.json"
  fi
  if [[ "${ENABLE_ANDROID_DOWNLOADS:-false}" == "true" ]]; then
    echo "Android DL:    ${effective_url}/downloads/android/"
  fi
  if [[ "${AUTH_MODE}" == "builtin" || "${ENABLE_KEYCLOAK:-false}" == "true" ]]; then
    echo "Admin user:    admin"
    echo "Admin pass:    ${TF_BIN} -chdir=${SCRIPT_DIR} output -raw ${TF_ADMIN_PASS_OUTPUT}"
  fi
  if [[ "${ENABLE_KEYCLOAK:-false}" == "true" ]]; then
    echo "Keycloak URL:  ${effective_url}/auth/admin"
    echo "Keycloak user: kcadmin"
    echo "Keycloak pass: ${TF_BIN} -chdir=${SCRIPT_DIR} output -raw keycloak_admin_password"
  fi
  echo "Image Reg:     ${IMAGE_REGISTRY} (tag: ${IMAGE_TAG})"

  if declare -F cloud_print_extra_summary >/dev/null 2>&1; then
    cloud_print_extra_summary
  fi
  echo "========================================================================"
}

run_k8s_apply() {
  require_cmd kubectl
  require_cmd openssl
  require_cmd python3

  load_deploy_env

  log_step "Running RBAC and agent invariant verification"
  (
    cd "${REPO_ROOT}"
    sh scripts/verify-vat-rbac.sh
    python3 scripts/lint-agent-invariants.py
  )

  local base_k8s_dir="${SCRIPT_DIR}/generated/k8s"
  sync_k8s_base "${base_k8s_dir}"

  install_apisix
  wait_for_apisix_clb

  local effective_url="${PUBLIC_URL}"
  if [[ -z "${PUBLIC_DOMAIN:-}" && -n "${CLB_HOST}" ]]; then
    effective_url="${PUBLIC_SCHEME}://${CLB_HOST}"
  fi
  local effective_frp_host="${CONNECTOR_FRP_HOST:-${PUBLIC_DOMAIN:-${CLB_HOST}}}"

  log_step "Applying Namespace and Secrets in ${NAMESPACE}"
  if [[ "${NAMESPACE}" == "tugantry" ]]; then
    kubectl apply -f "${base_k8s_dir}/base/namespace.yaml"
  else
    kubectl create namespace "${NAMESPACE}" --dry-run=client -o yaml | kubectl apply -f -
  fi

  kubectl -n "${NAMESPACE}" apply -f "${base_k8s_dir}/secret.yaml"
  prepare_extension_secrets "${EXTENSION_DIR:-}" "${EXTENSION_SECRET_FILE:-}"
  ensure_self_signed_tls "${PUBLIC_DOMAIN:-${CLB_HOST}}"
  ensure_connector_frp_tls "${effective_frp_host}"

  if [[ "${ENABLE_SNAPSHOT_CLASS:-false}" == "true" && -f "${base_k8s_dir}/storage-snapshot.yaml" ]]; then
    if kubectl get crd volumesnapshotclasses.snapshot.storage.k8s.io >/dev/null 2>&1; then
      kubectl apply -f "${base_k8s_dir}/storage-snapshot.yaml"
    else
      echo "WARNING: VolumeSnapshotClass CRD not installed yet; skipping storage-snapshot.yaml" >&2
    fi
  fi

  log_step "Applying Kustomize manifests (overlay: ${EXTENSION_DIR:-none})"
  local ext_deps_file="${SCRIPT_DIR}/generated/extension-deployments.txt"
  local apply_dir
  apply_dir="$(prepare_kustomize_dir "${base_k8s_dir}" "${EXTENSION_DIR:-}" "${EXTENSION_IMAGE_REGISTRY:-}" "${EXTENSION_IMAGE_TAG:-}" "${effective_url}" "${ext_deps_file}" "${effective_frp_host}")"
  local rendered_yaml="${SCRIPT_DIR}/generated/rendered.yaml"
  kubectl kustomize "${apply_dir}" > "${rendered_yaml}"
  kubectl apply --server-side --force-conflicts -f "${rendered_yaml}"

  wait_for_workloads "${ext_deps_file}"
  print_deploy_summary "${effective_url}"
}

main() {
  TF_BIN="$(resolve_tf_bin)"
  require_cmd python3

  if declare -F cloud_validate_credentials >/dev/null 2>&1; then
    cloud_validate_credentials
  fi

  case "${MODE}" in
    plan)
      log_step "Initializing and planning OpenTofu (${CLOUD_DISPLAY_NAME})"
      "${TF_BIN}" -chdir="${SCRIPT_DIR}" init -upgrade
      local tf_vars=()
      [[ -n "${EXT_DIR_ARG}" ]] && tf_vars+=(-var "extension_dir=${EXT_DIR_ARG}")
      [[ -n "${EXT_SECRET_FILE_ARG}" ]] && tf_vars+=(-var "extension_secret_file=${EXT_SECRET_FILE_ARG}")
      [[ -n "${EXT_IMAGE_REGISTRY_ARG}" ]] && tf_vars+=(-var "extension_image_registry=${EXT_IMAGE_REGISTRY_ARG}")
      [[ -n "${EXT_IMAGE_TAG_ARG}" ]] && tf_vars+=(-var "extension_image_tag=${EXT_IMAGE_TAG_ARG}")
      "${TF_BIN}" -chdir="${SCRIPT_DIR}" plan ${tf_vars[@]+"${tf_vars[@]}"}
      ;;
    infra-only)
      log_step "Provisioning OpenTofu infrastructure (${CLOUD_DISPLAY_NAME})"
      "${TF_BIN}" -chdir="${SCRIPT_DIR}" init -upgrade
      run_tf_action apply
      echo "Infrastructure ready. Next: ./deploy.sh --k8s-only"
      ;;
    k8s-only)
      run_k8s_apply
      ;;
    deploy)
      log_step "Provisioning OpenTofu infrastructure (${CLOUD_DISPLAY_NAME})"
      "${TF_BIN}" -chdir="${SCRIPT_DIR}" init -upgrade
      run_tf_action apply
      run_k8s_apply
      ;;
    destroy)
      if [[ "${AUTO_APPROVE}" != "true" ]]; then
        echo "WARNING: This will destroy all ${CLOUD_DISPLAY_NAME} infrastructure managed in ${SCRIPT_DIR}."
        read -r -p "Continue? [y/N] " reply
        [[ "${reply}" =~ ^[Yy]$ ]] || exit 1
      fi
      cleanup_k8s_loadbalancers
      if declare -F cloud_pre_destroy_hook >/dev/null 2>&1; then
        cloud_pre_destroy_hook
      fi
      log_step "Destroying OpenTofu infrastructure (${CLOUD_DISPLAY_NAME})"
      run_tf_action destroy
      ;;
  esac
}

if [[ "${TUGANTRY_DEPLOY_COMMON_LIB_ONLY:-0}" != "1" ]]; then
  main
fi
