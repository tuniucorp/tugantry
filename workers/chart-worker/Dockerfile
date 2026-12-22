ARG NODE_BASE_IMAGE=node:24-bookworm-slim
FROM ${NODE_BASE_IMAGE}
ARG DEBIAN_MIRROR=http://deb.debian.org/debian
ARG NPM_REGISTRY=https://registry.npmjs.org/
ENV NPM_CONFIG_REGISTRY=$NPM_REGISTRY
RUN if [ "$DEBIAN_MIRROR" != "http://deb.debian.org/debian" ]; then sed -i "s|http://deb.debian.org/debian|$DEBIAN_MIRROR|g" /etc/apt/sources.list.d/debian.sources; fi \
 && apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 -o Acquire::http::Timeout=30 update \
 && apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 install -y --no-install-recommends fontconfig fonts-noto-cjk \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /opt/tugantry/chart-worker
COPY workers/chart-worker/package*.json ./
RUN npm ci --omit=dev \
 && test "$(node -p "require('./node_modules/flint-chart-mcp/package.json').version")" = "1.2.2"
COPY workers/worker-lib/http-server.mjs /opt/tugantry/worker-lib/http-server.mjs
COPY workers/chart-worker/server.mjs workers/chart-worker/render.mjs workers/chart-worker/worker.test.mjs ./
RUN CHART_WORKER_TOKEN=0123456789abcdef0123456789abcdef node --test worker.test.mjs \
 && rm worker.test.mjs \
 && chmod -R a+rX /opt/tugantry/chart-worker /opt/tugantry/worker-lib
USER 10001:10001
ENV HOME=/tmp PORT=8802
WORKDIR /tmp
EXPOSE 8802
ENTRYPOINT ["node", "/opt/tugantry/chart-worker/server.mjs"]
