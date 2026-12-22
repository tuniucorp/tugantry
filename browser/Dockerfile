ARG PLAYWRIGHT_IMAGE=mcr.microsoft.com/playwright:v1.58.2-noble
FROM ${PLAYWRIGHT_IMAGE}

ARG NPM_REGISTRY=https://registry.npmjs.org/
ARG PLAYWRIGHT_CORE_VERSION=1.62.0-alpha-1783623505000
ARG PLAYWRIGHT_CHROMIUM_REVISION=1232
ARG PLAYWRIGHT_CHROMIUM_VERSION=151.0.7922.10
ENV NPM_CONFIG_REGISTRY=$NPM_REGISTRY \
    PLAYWRIGHT_BROWSERS_PATH=/ms-playwright \
    FONTCONFIG_FILE=/opt/tugantry/browser/fonts.conf \
    HOME=/tmp/home \
    NODE_ENV=production

WORKDIR /opt/tugantry/browser
ARG UBUNTU_MIRROR=""
RUN if [ -n "$UBUNTU_MIRROR" ]; then \
      for f in /etc/apt/sources.list /etc/apt/sources.list.d/ubuntu.sources; do \
        if [ -f "$f" ]; then \
          sed -i -E "s|https?://([a-z0-9.-]+\\.)?ubuntu\\.com/ubuntu|${UBUNTU_MIRROR}|g" "$f"; \
        fi; \
      done; \
    fi
COPY browser/package.json browser/package-lock.json ./
COPY browser/verify-browser.mjs ./
ARG PLAYWRIGHT_DOWNLOAD_HOST=""
ARG PLAYWRIGHT_CHROMIUM_ARCHIVE_URL=""
ARG PLAYWRIGHT_CHROMIUM_ARCHIVE_SHA256=""
# Retry only npm fetches on transient registry errors, never fall back to public
# registries or retry the browser/version verification. Keep each fetch bounded.
RUN npm ci --omit=dev --ignore-scripts --no-audit --no-fund \
      --fetch-retries=4 --fetch-retry-factor=2 \
      --fetch-retry-mintimeout=5000 --fetch-retry-maxtimeout=30000 --fetch-timeout=60000 \
 && if [ -n "$PLAYWRIGHT_CHROMIUM_ARCHIVE_URL" ]; then \
      if ! command -v curl >/dev/null 2>&1 || ! command -v unzip >/dev/null 2>&1; then \
        apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 -o Acquire::http::Timeout=30 update \
        && apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 install -y --no-install-recommends curl unzip \
        && rm -rf /var/lib/apt/lists/*; \
      fi; \
      archive_zip=/tmp/chromium-headless-shell.zip; \
      curl -fsSL --retry 3 --connect-timeout 30 "$PLAYWRIGHT_CHROMIUM_ARCHIVE_URL" -o "$archive_zip"; \
      if [ -n "$PLAYWRIGHT_CHROMIUM_ARCHIVE_SHA256" ]; then \
        echo "${PLAYWRIGHT_CHROMIUM_ARCHIVE_SHA256}  ${archive_zip}" | sha256sum -c -; \
      fi; \
      install_dir="${PLAYWRIGHT_BROWSERS_PATH}/chromium_headless_shell-${PLAYWRIGHT_CHROMIUM_REVISION}"; \
      mkdir -p "$install_dir"; \
      unzip -q -o "$archive_zip" -d "$install_dir"; \
      rm -f "$archive_zip"; \
      touch "${install_dir}/INSTALLATION_COMPLETE"; \
    fi \
 && if [ -n "$PLAYWRIGHT_DOWNLOAD_HOST" ]; then export PLAYWRIGHT_DOWNLOAD_HOST; fi \
 && ./node_modules/.bin/playwright-core install chromium-headless-shell --with-deps \
 && test "$(node -p 'require("./node_modules/@playwright/cli/package.json").version')" = "0.1.17" \
 && test "$(node -p 'require("./node_modules/playwright-core/package.json").version')" = "$PLAYWRIGHT_CORE_VERSION" \
 && PLAYWRIGHT_CHROMIUM_REVISION="$PLAYWRIGHT_CHROMIUM_REVISION" PLAYWRIGHT_CHROMIUM_VERSION="$PLAYWRIGHT_CHROMIUM_VERSION" node verify-browser.mjs

COPY browser/fonts.conf /opt/tugantry/browser/fonts.conf
COPY browser/prepare-oss-fonts.mjs /opt/tugantry/browser/prepare-oss-fonts.mjs
RUN apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 -o Acquire::http::Timeout=30 update \
 && apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 install -y --no-install-recommends \
      poppler-utils \
      fontconfig \
      fonts-wqy-microhei \
      fonts-dejavu-core \
 && rm -rf /var/lib/apt/lists/* \
 && node /opt/tugantry/browser/prepare-oss-fonts.mjs /usr/share/fonts/truetype/wqy/wqy-microhei.ttc /usr/local/share/fonts/tugantry-oss \
 && mkdir -p /opt/tugantry/browser/fontconfig-cache \
 && fc-cache -f /usr/local/share/fonts/tugantry-oss /usr/share/fonts/truetype/dejavu \
 && fc-list : family | grep -q 'WenQuanYi Micro Hei' \
 && find /usr/local/share/fonts/tugantry-oss /usr/share/fonts/truetype/dejavu -type f -iname '*.ttf' -exec fc-scan --format '%{postscriptname}\n%{family}\n%{fullname}\n' {} + > /opt/tugantry/browser/approved-fonts.txt \
 && test -s /opt/tugantry/browser/approved-fonts.txt

COPY browser/cli.config.json browser/pdf-font-policy.mjs browser/worker.mjs ./
RUN chmod 0555 worker.mjs \
 && mkdir -p /browser /tmp/home \
 && chown -R 10001:10001 /browser /tmp/home \
 && chmod -R a+rX /opt/tugantry/browser /ms-playwright

USER 10001:10001
WORKDIR /browser
EXPOSE 8795
ENTRYPOINT ["node", "/opt/tugantry/browser/worker.mjs"]
