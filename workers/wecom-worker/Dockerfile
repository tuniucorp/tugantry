ARG NODE_BASE_IMAGE=node:24-bookworm-slim
FROM ${NODE_BASE_IMAGE} AS base
ARG DEBIAN_MIRROR=http://deb.debian.org/debian
ARG DEBIAN_SECURITY_MIRROR=http://deb.debian.org/debian-security
ARG WECOM_CLI_VERSION=1.1.0
ARG WECOM_AIBOT_SDK_VERSION=1.0.7
ARG NPM_REGISTRY=https://registry.npmjs.org/
ENV NPM_CONFIG_REGISTRY=$NPM_REGISTRY
RUN if [ "$DEBIAN_MIRROR" != "http://deb.debian.org/debian" ]; then sed -i \
      -e "s|http://deb.debian.org/debian-security|${DEBIAN_SECURITY_MIRROR}|g" \
      -e "s|http://deb.debian.org/debian|${DEBIAN_MIRROR}|g" \
      /etc/apt/sources.list.d/debian.sources; fi \
 && apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 -o Acquire::http::Timeout=30 update \
 && apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 install -y --no-install-recommends ca-certificates util-linux \
 && rm -rf /var/lib/apt/lists/*
FROM base AS verified
ARG WECOM_CLI_VERSION=1.1.0
ARG WECOM_AIBOT_SDK_VERSION=1.0.7
COPY workers/wecom-worker/package.json workers/wecom-worker/package-lock.json /opt/tugantry/wecom/
COPY workers/wecom-worker/apply-sdk-patch.mjs workers/wecom-worker/sdk-request-control.js workers/wecom-worker/sdk-patch-inputs.json /opt/tugantry/wecom/
RUN cd /opt/tugantry/wecom \
 && npm ci --omit=dev \
 && test "$(node -p 'require("./node_modules/@wecom/cli/package.json").version')" = "$WECOM_CLI_VERSION" \
 && test "$(node -p 'require("./node_modules/@wecom/aibot-node-sdk/package.json").version')" = "$WECOM_AIBOT_SDK_VERSION" \
 && /opt/tugantry/wecom/node_modules/.bin/wecom-cli --version \
 && npm cache clean --force
COPY workers/worker-lib/http-server.mjs /opt/tugantry/wecom/worker-lib/http-server.mjs
COPY workers/wecom-worker/gateway.mjs workers/wecom-worker/server.mjs workers/wecom-worker/policy.mjs workers/wecom-worker/stream.mjs workers/wecom-worker/stream-reply.mjs workers/wecom-worker/manual-auth.mjs workers/wecom-worker/file-delivery.mjs workers/wecom-worker/file-operation.mjs workers/wecom-worker/execution-failure.mjs /opt/tugantry/wecom/worker/
RUN chmod 0555 /opt/tugantry/wecom/worker/gateway.mjs /opt/tugantry/wecom/worker/server.mjs /opt/tugantry/wecom/worker/policy.mjs /opt/tugantry/wecom/worker/stream.mjs /opt/tugantry/wecom/worker/stream-reply.mjs /opt/tugantry/wecom/worker/manual-auth.mjs /opt/tugantry/wecom/worker/file-delivery.mjs /opt/tugantry/wecom/worker/file-operation.mjs /opt/tugantry/wecom/worker/execution-failure.mjs /opt/tugantry/wecom/worker-lib/http-server.mjs
# Real loopback SDK regression tests are mandatory during every Worker build.
# Tests and fixtures are removed before copying into the final image.
COPY ["workers/wecom-worker/*.test.mjs", "/opt/tugantry/wecom/tests/"]
COPY workers/wecom-worker/test-support/ /opt/tugantry/wecom/tests/test-support/
COPY workers/wecom-worker/Dockerfile /opt/tugantry/wecom/tests/Dockerfile
RUN cp /opt/tugantry/wecom/worker/*.mjs /opt/tugantry/wecom/tests/ \
 && cp /opt/tugantry/wecom/apply-sdk-patch.mjs /opt/tugantry/wecom/sdk-request-control.js /opt/tugantry/wecom/sdk-patch-inputs.json /opt/tugantry/wecom/tests/ \
 && node --test /opt/tugantry/wecom/tests/*.test.mjs \
 && rm -rf /opt/tugantry/wecom/tests

FROM base
COPY --from=verified /opt/tugantry/wecom/ /opt/tugantry/wecom/
# Verify the final stage too: Kaniko previously restored an older COPY layer
# after all tests in the verified stage had passed (Jenkins build 906).
RUN cd /opt/tugantry/wecom \
 && node apply-sdk-patch.mjs \
 && node --input-type=module -e 'import AiBot from "@wecom/aibot-node-sdk"; if (AiBot.WSClient.tugantryCompatibility !== "1.0.7-tugantry.2") throw new Error("wecom_final_image_patch_mismatch");'
USER 10001:10001
ENV HOME=/tmp PORT=8805
WORKDIR /tmp
EXPOSE 8805
ENTRYPOINT ["node", "/opt/tugantry/wecom/worker/server.mjs"]
