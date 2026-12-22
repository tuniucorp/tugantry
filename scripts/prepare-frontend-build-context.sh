#!/bin/sh
set -eu
# 契约测试使用的非敏感源码输入，仅用于前端构建阶段。
mkdir -p frontend/.build-inputs/runtime
cp backend/internal/attachmentpolicy/policy.json frontend/.build-inputs/attachment-policy.json
cp runtime/session-history.mjs runtime/artifact-event.mjs runtime/context-usage.mjs runtime/company-model-catalog.mjs frontend/.build-inputs/runtime/
cp backend/internal/modelcatalog/catalog.json frontend/.build-inputs/runtime/company-model-catalog.json
