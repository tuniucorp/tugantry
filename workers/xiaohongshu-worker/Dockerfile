ARG NODE_BASE_IMAGE=node:24-bookworm-slim
FROM ${NODE_BASE_IMAGE}
ARG DEBIAN_MIRROR=http://deb.debian.org/debian
ARG PYPI_INDEX_URL=https://pypi.org/simple/
ARG PYPI_FALLBACK_INDEX_URL=https://pypi.org/simple/
ARG XHS_CLI_VERSION=0.6.4
ARG CAMOUFOX_BROWSER_VERSION=152.0.4
ARG CAMOUFOX_BROWSER_RELEASE=beta.30
ARG CAMOUFOX_BROWSER_BASE=https://github.com/daijro/camoufox/releases/download/v${CAMOUFOX_BROWSER_VERSION}-${CAMOUFOX_BROWSER_RELEASE}
ARG CAMOUFOX_BROWSER_SHA256_AMD64=5720d45b894ce1770543de024c6f10d514b38be560fa2dc3226b3d8586caf672
USER root
RUN if [ "$DEBIAN_MIRROR" != "http://deb.debian.org/debian" ]; then sed -i "s|http://deb.debian.org/debian|${DEBIAN_MIRROR}|g" /etc/apt/sources.list.d/debian.sources; fi \
 && apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 -o Acquire::http::Timeout=30 update \
 && apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 install -y --no-install-recommends python3 python3-venv ca-certificates curl unzip \
    libasound2 libatk1.0-0 libcairo-gobject2 libcairo2 libdbus-1-3 libdbus-glib-1-2 \
    libfontconfig1 libfreetype6 libgdk-pixbuf-2.0-0 libglib2.0-0 libgtk-3-0 libharfbuzz0b \
    libpango-1.0-0 libpangocairo-1.0-0 libx11-6 libx11-xcb1 libxcb-shm0 libxcb1 \
    libxcomposite1 libxcursor1 libxdamage1 libxext6 libxfixes3 libxi6 libxrandr2 \
    libxrender1 libxtst6 fonts-noto-color-emoji fonts-unifont fonts-liberation \
 && rm -rf /var/lib/apt/lists/*
COPY runtime/xiaohongshu/pyproject.toml runtime/xiaohongshu/uv.lock runtime/xiaohongshu/requirements.lock /tmp/xiaohongshu/
RUN python3 -m venv /opt/tugantry/xiaohongshu/.venv \
 && cd /tmp/xiaohongshu \
 && /opt/tugantry/xiaohongshu/.venv/bin/pip install --no-cache-dir --timeout 300 --retries 5 --index-url "${PYPI_INDEX_URL}" --extra-index-url "${PYPI_FALLBACK_INDEX_URL}" --require-hashes --no-deps -r requirements.lock \
 && /opt/tugantry/xiaohongshu/.venv/bin/pip install --no-cache-dir --timeout 300 --retries 5 --index-url "${PYPI_INDEX_URL}" --extra-index-url "${PYPI_FALLBACK_INDEX_URL}" --no-deps "xiaohongshu-cli==${XHS_CLI_VERSION}" \
 && test "$(/opt/tugantry/xiaohongshu/.venv/bin/xhs --version | sed -n 's/^xhs, version //p')" = "${XHS_CLI_VERSION}" \
 && rm -rf /tmp/xiaohongshu /root/.cache
RUN browser_archive="camoufox-${CAMOUFOX_BROWSER_VERSION}-${CAMOUFOX_BROWSER_RELEASE}-lin.x86_64.zip" \
 && curl --retry 3 --retry-all-errors -fsSL "${CAMOUFOX_BROWSER_BASE}/${browser_archive}" -o /tmp/camoufox.zip \
 && echo "${CAMOUFOX_BROWSER_SHA256_AMD64}  /tmp/camoufox.zip" | sha256sum -c - \
 && mkdir -p /opt/tugantry/xiaohongshu/camoufox \
 && unzip -q /tmp/camoufox.zip -d /opt/tugantry/xiaohongshu/camoufox \
 && printf '{"version":"%s","release":"%s"}\n' "${CAMOUFOX_BROWSER_VERSION}" "${CAMOUFOX_BROWSER_RELEASE}" > /opt/tugantry/xiaohongshu/camoufox/version.json \
 && test -x /opt/tugantry/xiaohongshu/camoufox/camoufox-bin \
 && test -f /opt/tugantry/xiaohongshu/camoufox/properties.json \
 && test -d /opt/tugantry/xiaohongshu/camoufox/fontconfig \
 && rm /tmp/camoufox.zip
COPY runtime/xhs-auth.mjs /opt/tugantry/xiaohongshu/xhs-auth.mjs
COPY runtime/xhs-auth.py /opt/tugantry/xiaohongshu/xhs-auth.py
COPY runtime/xiaohongshu/verification_view.py /opt/tugantry/xiaohongshu/verification_view.py
COPY runtime/xiaohongshu/sms_verification.py /opt/tugantry/xiaohongshu/sms_verification.py
COPY workers/xiaohongshu-worker/server.mjs /opt/tugantry/xiaohongshu/server.mjs
COPY workers/worker-lib/http-server.mjs /opt/tugantry/worker-lib/http-server.mjs
COPY workers/xiaohongshu-worker/auth-sessions.mjs /opt/tugantry/xiaohongshu/auth-sessions.mjs
COPY workers/xiaohongshu-worker/resources.mjs workers/xiaohongshu-worker/resources.test.mjs /opt/tugantry/xiaohongshu/
COPY workers/xiaohongshu-worker/worker.test.mjs /opt/tugantry/xiaohongshu/worker.test.mjs
COPY workers/xiaohongshu-worker/auth-sessions.test.mjs /opt/tugantry/xiaohongshu/auth-sessions.test.mjs
COPY workers/xiaohongshu-worker/sms-diagnostics.test.mjs /opt/tugantry/xiaohongshu/sms-diagnostics.test.mjs
COPY workers/xiaohongshu-worker/sms-message-chain.test.mjs /opt/tugantry/xiaohongshu/sms-message-chain.test.mjs
COPY workers/xiaohongshu-worker/test/sms-dispatch-fixture.py /opt/tugantry/xiaohongshu/test/sms-dispatch-fixture.py
COPY runtime/test/xhs-auth.test.mjs /opt/tugantry/xiaohongshu/test/xhs-auth.test.mjs
COPY workers/xiaohongshu-worker/test/auth-errors.test.py /tmp/xhs-auth-errors.test.py
COPY workers/xiaohongshu-worker/test/auth-recovery.test.py /tmp/xhs-auth-recovery.test.py
COPY workers/xiaohongshu-worker/test/sms-verification.test.py /tmp/xhs-sms-verification.test.py
RUN XIAOHONGSHU_WORKER_SERVER=/opt/tugantry/xiaohongshu/server.mjs XHS_AUTH_MODULE=file:///opt/tugantry/xiaohongshu/xhs-auth.mjs XHS_SMS_MODULE=/opt/tugantry/xiaohongshu/sms_verification.py XHS_PYTHON=/opt/tugantry/xiaohongshu/.venv/bin/python node --test /opt/tugantry/xiaohongshu/worker.test.mjs /opt/tugantry/xiaohongshu/auth-sessions.test.mjs /opt/tugantry/xiaohongshu/resources.test.mjs /opt/tugantry/xiaohongshu/sms-diagnostics.test.mjs /opt/tugantry/xiaohongshu/sms-message-chain.test.mjs /opt/tugantry/xiaohongshu/test/xhs-auth.test.mjs \
 && XHS_AUTH_ADAPTER=/opt/tugantry/xiaohongshu/xhs-auth.py /opt/tugantry/xiaohongshu/.venv/bin/python /tmp/xhs-auth-errors.test.py \
 && XHS_AUTH_ADAPTER=/opt/tugantry/xiaohongshu/xhs-auth.py /opt/tugantry/xiaohongshu/.venv/bin/python /tmp/xhs-auth-recovery.test.py \
 && XHS_SMS_MODULE=/opt/tugantry/xiaohongshu/sms_verification.py /opt/tugantry/xiaohongshu/.venv/bin/python /tmp/xhs-sms-verification.test.py MailboxTest SMSCheckObserverTest SMSDispatchObserverTest SMSDispatchStateTest SMSDispatchMessageTest \
 && rm /tmp/xhs-sms-verification.test.py /opt/tugantry/xiaohongshu/worker.test.mjs /opt/tugantry/xiaohongshu/auth-sessions.test.mjs /opt/tugantry/xiaohongshu/resources.test.mjs /opt/tugantry/xiaohongshu/sms-diagnostics.test.mjs /opt/tugantry/xiaohongshu/sms-message-chain.test.mjs /opt/tugantry/xiaohongshu/test/sms-dispatch-fixture.py /opt/tugantry/xiaohongshu/test/xhs-auth.test.mjs /tmp/xhs-auth-errors.test.py /tmp/xhs-auth-recovery.test.py \
 && chown -R root:root /opt/tugantry \
 && chmod -R go-w /opt/tugantry
USER 10001:10001
WORKDIR /tmp
RUN auth_root="$(mktemp -d /tmp/tugantry-xhs-preflight-XXXXXX)" \
 && mkdir -m 0700 "${auth_root}/cache" "${auth_root}/runtime" "${auth_root}/tmp" \
 && HOME="${auth_root}" XDG_CACHE_HOME="${auth_root}/cache" XDG_RUNTIME_DIR="${auth_root}/runtime" TMPDIR="${auth_root}/tmp" \
    /opt/tugantry/xiaohongshu/.venv/bin/python /opt/tugantry/xiaohongshu/xhs-auth.py --preflight \
 && rm -rf "${auth_root}"
EXPOSE 8795
CMD ["node", "/opt/tugantry/xiaohongshu/server.mjs"]
