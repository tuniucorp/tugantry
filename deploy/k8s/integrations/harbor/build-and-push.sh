#!/usr/bin/env bash
# Parameterized Harbor / OCI Registry build-and-push script for TuGantry.
# Builds backend, frontend, and pi-runtime images and prints immutable @sha256 digests.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../../.." && pwd)"
cd "${ROOT_DIR}"

REGISTRY="${HARBOR_REGISTRY:?Set HARBOR_REGISTRY, e.g. harbor.example.com/tugantry}"
TAG="${IMAGE_TAG:-$(git rev-parse --short=12 HEAD 2>/dev/null || echo oss-local)}"
PLATFORM="${BUILD_PLATFORM:-linux/amd64}"

EXTRA_ARGS=()
if [[ -n "${GO_IMAGE:-}" ]]; then EXTRA_ARGS+=(--build-arg "GO_IMAGE=${GO_IMAGE}"); fi
if [[ -n "${DISTROLESS_IMAGE:-}" ]]; then EXTRA_ARGS+=(--build-arg "DISTROLESS_IMAGE=${DISTROLESS_IMAGE}"); fi
if [[ -n "${NODE_ALPINE_IMAGE:-}" ]]; then EXTRA_ARGS+=(--build-arg "NODE_ALPINE_IMAGE=${NODE_ALPINE_IMAGE}"); fi
if [[ -n "${NODE_BASE_IMAGE:-}" ]]; then EXTRA_ARGS+=(--build-arg "NODE_BASE_IMAGE=${NODE_BASE_IMAGE}"); fi
if [[ -n "${PYTHON_BASE_IMAGE:-}" ]]; then EXTRA_ARGS+=(--build-arg "PYTHON_BASE_IMAGE=${PYTHON_BASE_IMAGE}"); fi
if [[ -n "${NPM_REGISTRY:-}" ]]; then EXTRA_ARGS+=(--build-arg "NPM_REGISTRY=${NPM_REGISTRY}"); fi
if [[ -n "${PYPI_INDEX:-}" ]]; then EXTRA_ARGS+=(--build-arg "PYPI_INDEX=${PYPI_INDEX}"); fi
if [[ -n "${DEBIAN_MIRROR:-}" ]]; then EXTRA_ARGS+=(--build-arg "DEBIAN_MIRROR=${DEBIAN_MIRROR}"); fi
if [[ -n "${ALPINE_MIRROR:-}" ]]; then EXTRA_ARGS+=(--build-arg "ALPINE_MIRROR=${ALPINE_MIRROR}"); fi
if [[ -n "${GOPROXY:-}" ]]; then EXTRA_ARGS+=(--build-arg "GOPROXY=${GOPROXY}"); fi

CREATED_FRONTEND_BUILD_INPUTS=0
cleanup() {
  if [[ "${CREATED_FRONTEND_BUILD_INPUTS}" -eq 1 ]]; then
    rm -rf "${ROOT_DIR}/frontend/.build-inputs"
  fi
}
trap cleanup EXIT

if [[ ! -d "${ROOT_DIR}/frontend/.build-inputs" && -x "${ROOT_DIR}/scripts/prepare-frontend-build-context.sh" ]]; then
  "${ROOT_DIR}/scripts/prepare-frontend-build-context.sh"
  CREATED_FRONTEND_BUILD_INPUTS=1
fi

echo "Building TuGantry images for ${REGISTRY} (tag=${TAG}, platform=${PLATFORM})..."

docker buildx build --platform "${PLATFORM}" --push \
  -f backend/Dockerfile "${EXTRA_ARGS[@]}" \
  -t "${REGISTRY}/tugantry-backend:${TAG}" ./backend

docker buildx build --platform "${PLATFORM}" --push \
  -f frontend/Dockerfile "${EXTRA_ARGS[@]}" \
  -t "${REGISTRY}/tugantry-frontend:${TAG}" ./frontend

docker buildx build --platform "${PLATFORM}" --push \
  -f runtime/Dockerfile "${EXTRA_ARGS[@]}" \
  -t "${REGISTRY}/tugantry-pi-runtime:${TAG}" .

echo "Resolved digests:"
for img in tugantry-backend tugantry-frontend tugantry-pi-runtime; do
  docker buildx imagetools inspect "${REGISTRY}/${img}:${TAG}" --format '{{.Manifest.Digest}}' \
    | awk -v ref="${REGISTRY}/${img}" '{print ref "@" $0}'
done
