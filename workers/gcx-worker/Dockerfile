ARG NODE_BASE_IMAGE=node:24-bookworm-slim
FROM ${NODE_BASE_IMAGE}
ARG DEBIAN_MIRROR=http://deb.debian.org/debian
ARG GCX_VERSION=0.4.4
ARG GCX_DOWNLOAD_BASE=https://github.com/grafana/gcx/releases/download
ARG GCX_ARCHIVE_URL=""
ARG GCX_CLI_SHA256_AMD64=3c502999b8132fa4c426af5a9a15b3fc5c879b9a10d0decbb35ac74b713279f1
ARG GCX_CLI_SHA256_ARM64=455a9df73bce901a629cf8843e52e081169b13b79f0063918093d8363197d1c5
ARG TARGETARCH
RUN if [ "$DEBIAN_MIRROR" != "http://deb.debian.org/debian" ]; then sed -i "s|http://deb.debian.org/debian|$DEBIAN_MIRROR|g" /etc/apt/sources.list.d/debian.sources; fi \
 && apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 -o Acquire::http::Timeout=30 update \
 && apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 install -y --no-install-recommends ca-certificates curl \
 && rm -rf /var/lib/apt/lists/* \
 && arch="${TARGETARCH:-$(dpkg --print-architecture)}" \
 && case "$arch" in amd64) sha="$GCX_CLI_SHA256_AMD64" ;; arm64) sha="$GCX_CLI_SHA256_ARM64" ;; *) echo "unsupported arch: $arch" >&2; exit 1 ;; esac \
 && gcx_url="${GCX_ARCHIVE_URL:-${GCX_DOWNLOAD_BASE}/v${GCX_VERSION}/gcx_${GCX_VERSION}_linux_${arch}.tar.gz}" \
 && curl --retry 3 --retry-all-errors -fsSL "$gcx_url" -o /tmp/gcx.tar.gz \
 && echo "$sha  /tmp/gcx.tar.gz" | sha256sum -c - \
 && tar -xzf /tmp/gcx.tar.gz -C /usr/local/bin gcx && rm /tmp/gcx.tar.gz \
 && chmod 0555 /usr/local/bin/gcx && gcx --version | grep -q "gcx version $GCX_VERSION"
WORKDIR /opt/tugantry/workers/gcx-worker
COPY runtime/gcx-policy.mjs /opt/tugantry/runtime/gcx-policy.mjs
COPY workers/worker-lib/http-server.mjs /opt/tugantry/workers/worker-lib/http-server.mjs
COPY workers/gcx-worker/server.mjs ./server.mjs
RUN chown -R 10001:10001 /opt/tugantry/workers/gcx-worker /opt/tugantry/runtime /opt/tugantry/workers/worker-lib && chmod 0555 server.mjs /opt/tugantry/runtime/gcx-policy.mjs /opt/tugantry/workers/worker-lib/http-server.mjs
USER 10001:10001
ENV NODE_ENV=production HOME=/tmp PORT=8797
WORKDIR /tmp
EXPOSE 8797
ENTRYPOINT ["node", "/opt/tugantry/workers/gcx-worker/server.mjs"]
