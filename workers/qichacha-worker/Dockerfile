ARG NODE_BASE_IMAGE=node:24-bookworm-slim
FROM ${NODE_BASE_IMAGE}
ARG QICHACHA_CLI_VERSION=1.0.10
ARG NPM_REGISTRY=https://registry.npmjs.org/
ENV NPM_CONFIG_REGISTRY=$NPM_REGISTRY
WORKDIR /opt/tugantry/workers/qichacha-worker
COPY workers/qichacha-worker/package.json workers/qichacha-worker/package-lock.json ./
RUN npm ci --omit=dev --ignore-scripts \
 && test "$(node -p 'require("./node_modules/qcc-agent-cli/package.json").version')" = "$QICHACHA_CLI_VERSION" \
 && test "$(./node_modules/.bin/qcc --version)" = "$QICHACHA_CLI_VERSION" \
 && npm cache clean --force \
 && rm -rf /root/.npm
COPY runtime/qichacha-policy.mjs /opt/tugantry/runtime/qichacha-policy.mjs
COPY backend/internal/qichachapolicy/catalog.json /opt/tugantry/runtime/qichacha-tools.json
COPY workers/worker-lib/http-server.mjs /opt/tugantry/workers/worker-lib/http-server.mjs
COPY workers/qichacha-worker/server.mjs ./server.mjs
RUN chown -R 10001:10001 /opt/tugantry/workers/qichacha-worker /opt/tugantry/runtime /opt/tugantry/workers/worker-lib && chmod 0555 server.mjs node_modules/.bin/qcc /opt/tugantry/workers/worker-lib/http-server.mjs
USER 10001:10001
ENV NODE_ENV=production PORT=8805
EXPOSE 8805
CMD ["node", "server.mjs"]
