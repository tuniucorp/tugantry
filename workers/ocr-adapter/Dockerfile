ARG ADAPTER_IMAGE_PLATFORM=linux/amd64
ARG NODE_BASE_IMAGE=node:24-bookworm-slim
ARG PYTHON_BASE_IMAGE=python:3.12-slim-bookworm
FROM ${NODE_BASE_IMAGE} AS node

FROM --platform=$ADAPTER_IMAGE_PLATFORM ${PYTHON_BASE_IMAGE}
ARG TCCLI_VERSION=3.1.128.1
ARG PYPI_INDEX=https://pypi.org/simple/
ARG PYPI_FALLBACK_INDEX=https://pypi.org/simple/
ARG PYPI_NO_PROXY=""

COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY workers/ocr-adapter/python/ /opt/tugantry/tencent-ocr/
COPY workers/worker-lib/http-server.mjs /opt/tugantry/worker-lib/http-server.mjs
COPY workers/ocr-adapter/server.mjs /opt/tugantry/ocr-adapter/server.mjs
COPY workers/ocr-adapter/adapter.test.mjs /opt/tugantry/ocr-adapter/adapter.test.mjs

RUN export NO_PROXY="$PYPI_NO_PROXY" no_proxy="$PYPI_NO_PROXY" \
 && unset HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy \
 && test "$(python3 -c 'import sys; print(".".join(map(str, sys.version_info[:2])))')" = "3.12" \
 && grep -Fxq "  \"tccli==$TCCLI_VERSION\"," /opt/tugantry/tencent-ocr/pyproject.toml \
 && python3 -m venv /opt/tugantry/tencent-ocr/.venv \
 && for attempt in 1 2 3; do /opt/tugantry/tencent-ocr/.venv/bin/pip install --no-cache-dir --timeout 300 --retries 5 --require-hashes --no-deps --index-url "$PYPI_INDEX" --extra-index-url "$PYPI_FALLBACK_INDEX" -r /opt/tugantry/tencent-ocr/requirements.lock && break; test "$attempt" -lt 3 || exit 1; done \
 && test "$(/opt/tugantry/tencent-ocr/.venv/bin/tccli --version)" = "$TCCLI_VERSION" \
 && OCR_ADAPTER_SERVER=/opt/tugantry/ocr-adapter/server.mjs node --test /opt/tugantry/ocr-adapter/adapter.test.mjs \
 && rm /opt/tugantry/ocr-adapter/adapter.test.mjs \
 && chmod -R a+rX /opt/tugantry/tencent-ocr \
 && chmod 0555 /opt/tugantry/ocr-adapter/server.mjs /opt/tugantry/worker-lib/http-server.mjs

USER 10001:10001
ENV HOME=/tmp PORT=8792 TCCLI_BIN=/opt/tugantry/tencent-ocr/.venv/bin/tccli PYTHONDONTWRITEBYTECODE=1
WORKDIR /tmp
EXPOSE 8792
HEALTHCHECK --interval=10s --timeout=2s --start-period=5s --retries=3 CMD ["node", "-e", "fetch('http://127.0.0.1:8792/healthz').then(r=>{if(!r.ok)process.exit(1)}).catch(()=>process.exit(1))"]
ENTRYPOINT ["node", "/opt/tugantry/ocr-adapter/server.mjs"]
