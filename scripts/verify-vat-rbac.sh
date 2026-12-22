#!/bin/sh
set -eu

rbac=${1:-deploy/k8s/rbac.yaml}

test -f "$rbac"
grep -q '^  name: tugantry-backend$' "$rbac" || {
  echo "missing tugantry-backend ServiceAccount in $rbac" >&2
  exit 1
}
for req_name in tugantry-runtime tugantry-browser tugantry-storage-controller tugantry-runtime-coordinator; do
  grep -q "^  name: ${req_name}$" "$rbac" || {
    echo "missing ${req_name} in $rbac" >&2
    exit 1
  }
done
grep -q 'serviceAccountName: tugantry-storage-controller' deploy/k8s/storage-controller.yaml || {
  echo "storage-controller Deployment must use ServiceAccount tugantry-storage-controller" >&2
  exit 1
}
if grep -Eq 'ClusterRole|ClusterRoleBinding|"\*"' "$rbac"; then
  echo "RBAC must stay namespaced and free of wildcards" >&2
  exit 1
fi
if awk '/resources: \["secrets"\]/{getline; if ($0 ~ /list|watch/) exit 1}' "$rbac"; then
  :
else
  echo "backend Role must not grant list or watch on secrets" >&2
  exit 1
fi

grep -q 'serviceAccountName: tugantry-backend' deploy/k8s/backend.yaml || {
  echo "backend Deployment must use ServiceAccount tugantry-backend" >&2
  exit 1
}
grep -q 'automountServiceAccountToken: false' deploy/k8s/frontend.yaml || {
  echo "frontend Deployment must disable automountServiceAccountToken" >&2
  exit 1
}

if grep -Eq 'COPY --from=ffmpeg|static-ffmpeg@|TCCLI_VERSION|/opt/(?:niupilot|tugantry)/tencent-ocr|tencent-ocr-adapter|dreamina-cli-|gcx[-_](0\.[0-9]+\.[0-9]+[-_])?linux-|tuniu-rag-cli|TUNIU_RAG_TOKEN|GRAFANA_(SERVER|TOKEN|ORG_ID)' runtime/Dockerfile runtime/Dockerfile.local; then
  echo "employee Runtime images must not contain dedicated worker binaries or internal credentials" >&2
  exit 1
fi

grep -q 'python-docx==1.2.0' runtime/office-python/requirements.in
grep -q 'python-pptx==1.0.2' runtime/office-python/requirements.in
grep -q 'openpyxl==3.1.5' runtime/office-python/requirements.in

grep -q 'ARG FFMPEG_VERSION=8.1.2' workers/media-worker/Dockerfile || {
  echo "media worker image must pin the reviewed FFmpeg version" >&2
  exit 1
}
grep -q 'ARG WECOM_CLI_VERSION=1.1.0' workers/wecom-worker/Dockerfile || {
  echo "wecom worker image must pin WECOM_CLI_VERSION=1.1.0" >&2
  exit 1
}
grep -q 'fonts-wqy-microhei' browser/Dockerfile && grep -q 'fonts-dejavu-core' browser/Dockerfile || {
  echo "browser worker image must use APT open-source fonts" >&2
  exit 1
}

for df in */Dockerfile */Dockerfile.local workers/*/Dockerfile workers/*/Dockerfile.local runtime/Dockerfile runtime/Dockerfile.local backend/Dockerfile* frontend/Dockerfile*; do
  [ -f "$df" ] || continue
  if grep -Eq 'harbor\.infra\.tuniu\.org|npm\.infra\.tuniu\.org|pypi\.infra\.tuniu\.org|maven\.infra\.tuniu\.org|bbt2\.tuniu\.org' "$df"; then
    echo "Dockerfile contains internal registry or repository URL: $df" >&2
    exit 1
  fi
done

echo "RBAC and worker Dockerfile verification passed."
