#!/bin/sh
# 在本机隔离容器中验收实际镜像；不构建、不推送、不访问员工凭据。
set -eu
if [ "$#" -ne 1 ]; then
  echo "用法：sh scripts/verify-office-render-image.sh 本机镜像引用" >&2
  exit 2
fi
image=$1
repo=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
for memory in 1g 2g; do
  echo "Office 真实镜像验收：memory=$memory"
  docker run --rm --init --user 10001:10001 --read-only \
    --cap-drop ALL --security-opt no-new-privileges --memory "$memory" --cpus 2 \
    --tmpfs /tmp:rw,nosuid,nodev,size=512m,mode=1777 \
    -v "$repo/runtime/test:/verify:ro" \
    -e TUGANTRY_TEST_OFFICE_RENDER=1 --entrypoint node \
    "$image" --test /verify/office-render-linux.test.mjs
done
