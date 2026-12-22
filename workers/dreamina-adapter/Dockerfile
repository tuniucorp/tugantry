ARG NODE_BASE_IMAGE=node:24-bookworm-slim
FROM ${NODE_BASE_IMAGE}
ARG DEBIAN_MIRROR=http://deb.debian.org/debian
ARG DREAMINA_CLI_VERSION=1.4.11
ARG DREAMINA_CLI_COMMIT=7fddbed
ARG DREAMINA_CLI_BASE=""
ARG DREAMINA_CLI_SHA256_AMD64=1b82dcdcc5fe608830010d2a235810d68cff8e1ab3ed6c55fb5166b28fcb91db
RUN test -n "$DREAMINA_CLI_BASE" || { echo "DREAMINA_CLI_BASE build-arg is required to build dreamina-adapter" >&2; exit 1; } \
 && if [ "$DEBIAN_MIRROR" != "http://deb.debian.org/debian" ]; then sed -i "s|http://deb.debian.org/debian|$DEBIAN_MIRROR|g" /etc/apt/sources.list.d/debian.sources; fi \
 && apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 -o Acquire::http::Timeout=30 update \
 && apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 install -y --no-install-recommends ca-certificates curl \
 && rm -rf /var/lib/apt/lists/* \
 && curl --retry 3 --retry-all-errors -fsSL "$DREAMINA_CLI_BASE/dreamina-cli-$DREAMINA_CLI_VERSION-linux-amd64.bin" -o /usr/local/bin/dreamina \
 && echo "$DREAMINA_CLI_SHA256_AMD64  /usr/local/bin/dreamina" | sha256sum -c - \
 && chmod 0555 /usr/local/bin/dreamina \
 && dreamina --version 2>/dev/null | grep -q "\"commit\": \"$DREAMINA_CLI_COMMIT\""
COPY workers/worker-lib/http-server.mjs /opt/tugantry/worker-lib/http-server.mjs
COPY workers/dreamina-adapter/server.mjs workers/dreamina-adapter/policy.mjs /opt/tugantry/dreamina-adapter/
USER 10001:10001
ENV HOME=/tmp PORT=8790 DREAMINA_REAL_BINARY=/usr/local/bin/dreamina
WORKDIR /tmp
EXPOSE 8790
ENTRYPOINT ["node", "/opt/tugantry/dreamina-adapter/server.mjs"]
