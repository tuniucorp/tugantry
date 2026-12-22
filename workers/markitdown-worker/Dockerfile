ARG NODE_BASE_IMAGE=node:24-bookworm-slim
ARG PYTHON_BASE_IMAGE=python:3.12-slim-bookworm
FROM ${NODE_BASE_IMAGE} AS node
FROM ${PYTHON_BASE_IMAGE}
ARG MARKITDOWN_VERSION=0.1.6
ARG PYPI_INDEX=https://pypi.org/simple/
ARG PYPI_FALLBACK_INDEX=https://pypi.org/simple/
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY runtime/markitdown/ /opt/tugantry/markitdown/
COPY workers/worker-lib/http-server.mjs /opt/tugantry/worker-lib/http-server.mjs
COPY workers/markitdown-worker/server.mjs /opt/tugantry/markitdown-worker/server.mjs
COPY workers/markitdown-worker/worker.test.mjs /opt/tugantry/markitdown-worker/worker.test.mjs
RUN python3 -m venv /opt/tugantry/markitdown/.venv \
 && /opt/tugantry/markitdown/.venv/bin/pip install --no-cache-dir --timeout 300 --retries 5 --require-hashes --no-deps --index-url "$PYPI_INDEX" --extra-index-url "$PYPI_FALLBACK_INDEX" -r /opt/tugantry/markitdown/requirements.lock \
 && test "$(/opt/tugantry/markitdown/.venv/bin/python -c 'from importlib.metadata import version; print(version("markitdown"))')" = "$MARKITDOWN_VERSION" \
 && node --version \
 && MARKITDOWN_WORKER_SERVER=/opt/tugantry/markitdown-worker/server.mjs node --test /opt/tugantry/markitdown-worker/worker.test.mjs \
 && rm /opt/tugantry/markitdown-worker/worker.test.mjs \
 && chmod -R a+rX /opt/tugantry
USER 10001:10001
ENV HOME=/tmp PORT=8794
WORKDIR /tmp
EXPOSE 8794
ENTRYPOINT ["node", "/opt/tugantry/markitdown-worker/server.mjs"]
