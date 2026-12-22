ARG RUNTIME_IMAGE_PLATFORM=linux/amd64
ARG RUNTIME_ENGINE=pi
ARG PYTHON_BASE_IMAGE=python:3.12.11-slim-bookworm
ARG GO_BOOKWORM_IMAGE=golang:1.26-bookworm
ARG NODE_BASE_IMAGE=node:24-bookworm-slim

FROM ${NODE_BASE_IMAGE} AS node-base

FROM --platform=$RUNTIME_IMAGE_PLATFORM ${PYTHON_BASE_IMAGE} AS sandbox-builder
ARG DEBIAN_MIRROR=http://deb.debian.org/debian
RUN if [ "$DEBIAN_MIRROR" != "http://deb.debian.org/debian" ]; then sed -i "s|http://deb.debian.org/debian|$DEBIAN_MIRROR|g" /etc/apt/sources.list.d/debian.sources; fi \
 && apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 update \
 && apt-get install -y --no-install-recommends gcc libc6-dev \
 && mkdir -p /tmp/office-kit /usr/local/share/tugantry \
 && cd /tmp/office-kit \
 && apt-get download libreofficekit-dev \
 && dpkg-deb -x libreofficekit-dev_*.deb /opt/office-kit-headers \
 && dpkg-deb -f libreofficekit-dev_*.deb Version > /usr/local/share/tugantry/office-kit-version \
 && rm -rf /tmp/office-kit /var/lib/apt/lists/*
COPY runtime/landlock-exec.c runtime/office-convert.c /src/
RUN gcc -std=c11 -O2 -Wall -Wextra -Werror /src/landlock-exec.c -o /usr/local/bin/tugantry-landlock-exec \
 && gcc -std=c11 -O2 -Wall -Wextra -Werror -I/opt/office-kit-headers/usr/include /src/office-convert.c -ldl -o /usr/local/bin/tugantry-office-convert \
 && (cd /src && sha256sum landlock-exec.c office-convert.c) > /usr/local/share/tugantry/native-helper-sources.sha256 \
 && (cd /usr/local/bin && sha256sum tugantry-landlock-exec tugantry-office-convert) > /usr/local/share/tugantry/native-helper-binaries.sha256 \
 && /usr/local/bin/tugantry-office-convert --version \
 && /usr/local/bin/tugantry-landlock-exec --version

FROM ${GO_BOOKWORM_IMAGE} AS go-toolchain

FROM --platform=$RUNTIME_IMAGE_PLATFORM ${PYTHON_BASE_IMAGE} AS runtime-common
ARG TARGETARCH
ARG NPM_REGISTRY=https://registry.npmjs.org/
ARG DEBIAN_MIRROR=http://deb.debian.org/debian
ENV NPM_CONFIG_REGISTRY=$NPM_REGISTRY
COPY --from=node-base /usr/local/ /usr/local/
COPY --from=sandbox-builder /usr/local/bin/tugantry-landlock-exec /usr/local/bin/tugantry-office-convert /usr/local/libexec/
COPY --from=sandbox-builder /usr/local/share/tugantry/office-kit-version /usr/local/share/tugantry/native-helper-sources.sha256 /usr/local/share/tugantry/native-helper-binaries.sha256 /usr/local/share/tugantry/
COPY runtime/landlock-exec.c runtime/office-convert.c /tmp/tugantry-native-helper-sources/
RUN cd /tmp/tugantry-native-helper-sources \
 && sha256sum -c /usr/local/share/tugantry/native-helper-sources.sha256 \
 && cd /usr/local/libexec \
 && sha256sum -c /usr/local/share/tugantry/native-helper-binaries.sha256 \
 && rm -rf /tmp/tugantry-native-helper-sources
RUN case "$TARGETARCH" in amd64|arm64) ;; *) echo "unsupported Runtime architecture: $TARGETARCH" >&2; exit 1 ;; esac \
 && if [ "$DEBIAN_MIRROR" != "http://deb.debian.org/debian" ]; then sed -i "s|http://deb.debian.org/debian|$DEBIAN_MIRROR|g" /etc/apt/sources.list.d/debian.sources; fi \
 && apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 -o Acquire::http::Timeout=30 update \
 && apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 install -y --no-install-recommends ca-certificates curl git jq libgomp1 sqlite3 unzip fontconfig fonts-noto-cjk fonts-wqy-zenhei fonts-liberation poppler-utils libreoffice-writer libreoffice-impress libreoffice-draw \
 && rm -rf /var/lib/apt/lists/* \
 && fc-cache -f \
 && test -n "$(fc-match -f '%{file}' 'Noto Sans CJK SC')" \
 && test "$(python3 -c 'import sys; print(".".join(map(str, sys.version_info[:2])))')" = "3.12" \
 && python --version \
 && pip3 --version \
 && curl --version \
 && git --version \
 && jq --version \
 && sqlite3 --version \
 && pdftotext -v \
 && soffice --headless --version \
 && test "$(dpkg-query -W -f='${Version}\n' libreoffice-writer libreoffice-impress libreoffice-draw libreoffice-core | sort -u | wc -l)" = 1 \
 && test "$(dpkg-query -W -f='${Version}' libreoffice-core)" = "$(cat /usr/local/share/tugantry/office-kit-version)"

# Shared by Pi and Codex; reuse the reviewed Office lock instead of runtime installs.
ARG PYPI_INDEX=https://pypi.org/simple/
COPY runtime/office-python/requirements.lock runtime/office-python/smoke_test.py runtime/office-python/patch_openpyxl.py /opt/tugantry/office-python/
RUN python3 -m pip install --no-cache-dir --no-compile --require-hashes --only-binary=:all: --index-url "$PYPI_INDEX" -r /opt/tugantry/office-python/requirements.lock \
 && python3 /opt/tugantry/office-python/patch_openpyxl.py \
 && python3 -m pip check \
 && python3 /opt/tugantry/office-python/smoke_test.py \
 && python3 -c "from PIL import ImageFont; import subprocess; path = subprocess.check_output(['fc-match', '-f', '%{file}', 'WenQuanYi Zen Hei'], text=True).strip(); f = ImageFont.truetype(path, 24); assert bytes(f.getmask('中')) != bytes(f.getmask('文'))"

FROM runtime-common AS runtime-pi
ARG PI_VERSION=0.84.0
ARG TARGETARCH
RUN npm install -g "@earendil-works/pi-coding-agent@$PI_VERSION" \
 && test "$(node -p 'require("/usr/local/lib/node_modules/@earendil-works/pi-coding-agent/package.json").version')" = "$PI_VERSION" \
 && PI_ROOT=/usr/local/lib/node_modules/@earendil-works/pi-coding-agent \
 && case "$TARGETARCH" in \
      amd64) CLIPBOARD_PACKAGE=clipboard-linux-x64-gnu ;; \
      arm64) CLIPBOARD_PACKAGE=clipboard-linux-arm64-gnu ;; \
    esac \
 && for package in "$PI_ROOT"/node_modules/@mariozechner/clipboard-*; do \
      if [ "$(basename "$package")" != "$CLIPBOARD_PACKAGE" ]; then rm -rf "$package"; fi; \
    done \
 && test -f "$PI_ROOT/node_modules/@mariozechner/$CLIPBOARD_PACKAGE/package.json" \
 && find "$PI_ROOT" -type f -name '*.map' -delete \
 && rm -rf "$PI_ROOT/docs" "$PI_ROOT/examples" \
 && npm cache clean --force \
 && rm -rf /root/.npm

FROM runtime-common AS runtime-codex-agent
ARG CODEX_VERSION=0.172.0
RUN npm install -g "@openai/codex@$CODEX_VERSION" \
 && test "$(node -p 'require("/usr/local/lib/node_modules/@openai/codex/package.json").version')" = "$CODEX_VERSION" \
 && test -x /usr/local/bin/codex \
 && npm cache clean --force \
 && rm -rf /root/.npm

FROM runtime-codex-agent AS runtime-codex
ARG DEBIAN_MIRROR=http://deb.debian.org/debian
ARG GOPROXY=https://proxy.golang.org,direct
COPY --from=go-toolchain /usr/local/go /usr/local/go
ENV GOPATH=/workspace/.tugantry/dev/go GOCACHE=/workspace/.tugantry/dev/go-build GOTOOLCHAIN=local GOPROXY=$GOPROXY PATH=/workspace/.tugantry/dev/go/bin:/usr/local/go/bin:$PATH
RUN if [ "$DEBIAN_MIRROR" != "http://deb.debian.org/debian" ]; then sed -i "s|http://deb.debian.org/debian|$DEBIAN_MIRROR|g" /etc/apt/sources.list.d/debian.sources; fi \
 && apt-get -o APT::Update::Error-Mode=any -o Acquire::Retries=3 -o Acquire::http::Timeout=30 update \
 && apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 install -y --no-install-recommends build-essential pkg-config \
 && rm -rf /var/lib/apt/lists/*

FROM runtime-${RUNTIME_ENGINE} AS runtime-engine
ARG PI_VERSION=0.84.0
ARG CODEX_VERSION=0.172.0
ARG RUNTIME_ENGINE=pi
ARG DWS_CLI_VERSION=1.0.63
ARG XHS_CLI_VERSION=0.6.4
ARG MARKITDOWN_VERSION=0.1.6
ARG NPM_REGISTRY=https://registry.npmjs.org/
ENV NPM_CONFIG_REGISTRY=$NPM_REGISTRY
COPY runtime/dingtalk/package.json runtime/dingtalk/package-lock.json /opt/tugantry/dingtalk/
COPY runtime/package.json runtime/package-lock.json /opt/tugantry/runtime/
RUN cd /opt/tugantry/dingtalk \
 && DWS_SKILL_MODE=mono npm ci --omit=dev \
 && test "$(node -p 'require("./node_modules/dingtalk-workspace-cli/package.json").version')" = "$DWS_CLI_VERSION" \
 && test -x ./node_modules/dingtalk-workspace-cli/vendor/dws \
 && rm -rf ./node_modules/dingtalk-workspace-cli/assets \
 && cd /opt/tugantry/runtime \
 && npm ci --omit=dev --ignore-scripts \
 && mkdir -p /opt/tugantry/runtime/node_modules/@earendil-works \
 && if [ "$RUNTIME_ENGINE" = pi ]; then \
      ln -s /usr/local/lib/node_modules/@earendil-works/pi-coding-agent /opt/tugantry/runtime/node_modules/@earendil-works/pi-coding-agent; \
      ln -s /usr/local/lib/node_modules/@earendil-works/pi-coding-agent/node_modules/@earendil-works/pi-ai /opt/tugantry/runtime/node_modules/@earendil-works/pi-ai; \
    fi \
 && npm cache clean --force \
 && rm -rf /root/.npm \
 && mkdir -p /opt/tugantry/pi/skills /opt/tugantry/mcp-cli /workspace /home/tugantry
COPY runtime/mcp-config.json /opt/tugantry/mcp-cli/config.json
RUN test -f /root/.agents/skills/dws/SKILL.md \
 && mv /root/.agents/skills/dws /opt/tugantry/pi/skills/dws \
 && rm -rf /root/.agents \
 && chown -R 10001:10001 /workspace /home/tugantry
RUN chmod -R a+rX /opt/tugantry/mcp-cli /opt/tugantry/dingtalk /opt/tugantry/pi/skills
COPY runtime/skills/ /opt/tugantry/pi/skills/
RUN cd /opt/tugantry/pi/skills/dws \
 && sed -i -e 's/^description: /description: 钉钉单聊、群聊图片下载和重试使用本技能的取图脚本。/' -e '/^# 钉钉全产品 Skill$/r references/tugantry-chat-images.md' SKILL.md \
 && grep -Fq '/opt/tugantry/pi/skills/dws/scripts/download-chat-image.mjs' SKILL.md \
 && test -r scripts/download-chat-image.mjs \
 && /opt/tugantry/dingtalk/node_modules/dingtalk-workspace-cli/vendor/dws chat +messages-resource-download --help >/dev/null
COPY runtime/dws-cli.mjs /opt/tugantry/runtime/dws-cli.mjs
COPY runtime/office-python/pptx_inspect.py /opt/tugantry/office-python/
COPY runtime/personal-skills.mjs runtime/personal-skill-transfer.mjs runtime/personal-skill-policy.mjs /opt/tugantry/runtime/
COPY backend/internal/personalskillpolicy/policy.json /opt/tugantry/runtime/personal-skill-policy.json
COPY backend/internal/attachmentpolicy/policy.json /opt/tugantry/runtime/attachment-policy.json
COPY runtime/attachment-policy.mjs runtime/attachment-stream.mjs runtime/attachment-document.py /opt/tugantry/runtime/
RUN chmod 0555 /opt/tugantry/runtime/personal-skills.mjs && ln -s /opt/tugantry/runtime/personal-skills.mjs /usr/local/bin/personal-skills
COPY runtime/skill-catalog.json runtime/mcp-config.json /opt/tugantry/runtime/
COPY backend/internal/qichachapolicy/catalog.json /opt/tugantry/runtime/qichacha-tools.json
COPY runtime/wecom-proxy.mjs runtime/wecom-file-request.mjs /opt/tugantry/runtime/
COPY runtime/dingtalk-task-cli.mjs /opt/tugantry/runtime/dingtalk-task-cli.mjs
COPY runtime/model-call-diagnostics.mjs runtime/model-input-bytes.mjs runtime/model-request-limit.mjs runtime/litellm-routing-headers.mjs runtime/compaction-policy.mjs runtime/stable-date-context.mjs /opt/tugantry/runtime/
COPY runtime/pi-image-context.mjs runtime/pi-image-snapshots.mjs /opt/tugantry/runtime/
COPY runtime/scm-diff-snapshot.mjs runtime/scm-patch-redaction.mjs /opt/tugantry/runtime/
COPY runtime/scm-pr-continuation.mjs runtime/scm-pr-recovery-command.mjs /opt/tugantry/runtime/
COPY runtime/bridge.mjs runtime/turn-diagnostics.mjs runtime/runtime-health-diagnostics.mjs runtime/tool-execution-barrier.mjs runtime/structured-log.mjs runtime/telemetry.mjs runtime/turn-runs.mjs runtime/turn-event-batcher.mjs runtime/history-page.mjs runtime/history-index.mjs runtime/history-jsonl.mjs runtime/history-projection.mjs runtime/scm-cli.mjs runtime/scm-gateway-ticket.mjs runtime/scm-pull-request.mjs runtime/gitea-cli.mjs runtime/tugantry-confirm-cli.mjs runtime/niuflux-cli.mjs runtime/minimax-cli.mjs runtime/minimax-output.mjs runtime/hunyuan-3d-cli.mjs runtime/project-files-cli.mjs runtime/project-file-publisher.mjs runtime/file-publication-broker.mjs runtime/file-publications.mjs runtime/local-computer-cli.mjs runtime/local-computer-files-cli.mjs runtime/local-browser-cli.mjs runtime/local-browser-errors.mjs runtime/video-library-cli.mjs runtime/video-library-import.mjs runtime/image-library-cli.mjs runtime/image-library-import.mjs runtime/git-credential-tugantry.mjs runtime/litellm-responses-normalizer.mjs runtime/model-proxy-relay.mjs runtime/model-request-body.mjs runtime/sdk-runtime.mjs runtime/pi-post-turn.mjs runtime/task-admin-tool.mjs runtime/collaborator-policy.mjs runtime/owner-policy.mjs runtime/codex-runtime.mjs runtime/codex-external-auth.mjs runtime/openai-egress.mjs runtime/codex-models.json runtime/codex-event-map.mjs runtime/session-history.mjs runtime/artifact-event.mjs runtime/member-chat.mjs runtime/task-attachments.mjs runtime/task-directory.mjs runtime/project-workspace.mjs runtime/archive-cache.mjs runtime/navigation-store.mjs runtime/local-tenant.mjs runtime/scheduler.mjs runtime/jsonl.mjs runtime/model-config.mjs runtime/openai-models.mjs runtime/skill-catalog.mjs runtime/plugin-loader.mjs runtime/plugin-cli-proxy.mjs runtime/event-map.mjs runtime/context-usage.mjs runtime/direct-mcp.mjs runtime/tencent-ocr-proxy.mjs runtime/media-proxy.mjs runtime/markitdown-proxy.mjs runtime/flint-chart-proxy.mjs runtime/office-python.mjs runtime/office-render.mjs runtime/xhs-proxy.mjs runtime/runtime-environment.mjs runtime/tool-proxy-client.mjs runtime/workspace-usage.mjs runtime/workspace-storage.mjs runtime/development-cache.mjs runtime/latest-turn.mjs runtime/dws-auth.mjs runtime/dingtalk-identity.mjs runtime/dreamina-proxy.mjs runtime/playwright-proxy.mjs runtime/browser-artifacts.mjs runtime/init-dws-auth.sh runtime/restore-check.mjs runtime/restore-inspect.mjs runtime/empty-workspace-initialization.mjs /opt/tugantry/runtime/
COPY runtime/tencent-web-search-cli.mjs runtime/company-model-catalog.mjs /opt/tugantry/runtime/
COPY backend/internal/modelcatalog/catalog.json /opt/tugantry/runtime/company-model-catalog.json
COPY runtime/render-company-models.mjs /opt/tugantry/runtime/
RUN node /opt/tugantry/runtime/render-company-models.mjs /opt/tugantry/runtime/codex-models.json
COPY runtime/qichacha-policy.mjs runtime/qichacha-proxy.mjs runtime/zhihu-policy.mjs runtime/zhihu-proxy.mjs runtime/gcx-policy.mjs runtime/gcx-proxy.mjs /opt/tugantry/runtime/
COPY runtime/prototypes/ /opt/tugantry/runtime/prototypes/
COPY runtime/scheduled-task-cli.mjs /opt/tugantry/runtime/scheduled-task-cli.mjs
COPY runtime/background-tasks.mjs runtime/background-task-cli.mjs /opt/tugantry/runtime/
COPY runtime/readonly-subagent.mjs runtime/readonly-subagent-cli.mjs /opt/tugantry/runtime/
COPY .dockerignore /opt/tugantry/.dockerignore
COPY backend/internal/modelcatalog/catalog.json /opt/tugantry/backend/internal/modelcatalog/catalog.json
COPY runtime/test /opt/tugantry/runtime/test
RUN if [ "$RUNTIME_ENGINE" = pi ]; then ln -s /usr/local/lib/node_modules/@earendil-works/pi-coding-agent/node_modules/typebox /opt/tugantry/runtime/node_modules/typebox; fi \
 && ln -s /opt/tugantry/runtime/qichacha-proxy.mjs /usr/local/bin/qichacha \
 && ln -s /opt/tugantry/runtime/zhihu-proxy.mjs /usr/local/bin/zhihu \
 && ln -s /opt/tugantry/runtime/gcx-proxy.mjs /usr/local/bin/gcx \
 && ln -s /opt/tugantry/runtime/wecom-proxy.mjs /usr/local/bin/wecom-cli \
 && ln -s /opt/tugantry/runtime/dingtalk-task-cli.mjs /usr/local/bin/dingtalk-task \
 && chmod 0555 /opt/tugantry/runtime/dws-cli.mjs \
 && ln -s /opt/tugantry/runtime/dws-cli.mjs /usr/local/bin/dws \
 && node --input-type=module -e 'if (typeof process.execve !== "function") process.exitCode = 1' \
 && if [ "$RUNTIME_ENGINE" = pi ]; then test "$(node -p 'require("/opt/tugantry/runtime/node_modules/typebox/package.json").version')" = "1.3.7"; fi \
 && ln -s /opt/tugantry/runtime/playwright-proxy.mjs /usr/local/bin/playwright-cli \
 && ln -s /opt/tugantry/runtime/xhs-proxy.mjs /usr/local/bin/xhs \
 && ln -s /opt/tugantry/runtime/dreamina-proxy.mjs /usr/local/bin/dreamina \
 && ln -s /opt/tugantry/runtime/markitdown-proxy.mjs /usr/local/bin/markitdown \
 && ln -s /opt/tugantry/runtime/flint-chart-proxy.mjs /usr/local/bin/flint-chart \
 && ln -s /opt/tugantry/runtime/office-python.mjs /usr/local/bin/office-python \
 && ln -s /opt/tugantry/runtime/tencent-ocr-proxy.mjs /usr/local/bin/tencent-ocr \
 && ln -s /opt/tugantry/runtime/scm-cli.mjs /usr/local/bin/scm \
 && ln -s /opt/tugantry/runtime/gitea-cli.mjs /usr/local/bin/gitea \
 && ln -s /opt/tugantry/runtime/tugantry-confirm-cli.mjs /usr/local/bin/tugantry-confirm \
 && ln -s /opt/tugantry/runtime/scheduled-task-cli.mjs /usr/local/bin/scheduled-task \
 && ln -s /opt/tugantry/runtime/background-task-cli.mjs /usr/local/bin/background-task \
 && ln -s /opt/tugantry/runtime/readonly-subagent-cli.mjs /usr/local/bin/readonly-subagent \
 && ln -s /opt/tugantry/runtime/niuflux-cli.mjs /usr/local/bin/niuflux \
 && ln -s /opt/tugantry/runtime/minimax-cli.mjs /usr/local/bin/minimax \
 && ln -s /opt/tugantry/runtime/hunyuan-3d-cli.mjs /usr/local/bin/hunyuan-3d \
 && ln -s /opt/tugantry/runtime/tencent-web-search-cli.mjs /usr/local/bin/tencent-web-search \
 && ln -s /opt/tugantry/runtime/project-files-cli.mjs /usr/local/bin/project-files \
 && ln -s /opt/tugantry/runtime/local-computer-cli.mjs /usr/local/bin/local-computer \
 && ln -s /opt/tugantry/runtime/local-browser-cli.mjs /usr/local/bin/local-browser \
 && ln -s /opt/tugantry/runtime/video-library-cli.mjs /usr/local/bin/video-library \
 && ln -s /opt/tugantry/runtime/image-library-cli.mjs /usr/local/bin/image-library \
 && ln -s /opt/tugantry/runtime/git-credential-tugantry.mjs /usr/local/bin/git-credential-tugantry \
 && ln -s /opt/tugantry/runtime/media-proxy.mjs /usr/local/bin/ffmpeg \
 && ln -s /opt/tugantry/runtime/media-proxy.mjs /usr/local/bin/ffprobe \
 && mkdir -p /etc/codex \
 && ln -s /opt/tugantry/pi/skills /etc/codex/skills \
 && chmod 0555 /opt/tugantry/runtime/dreamina-proxy.mjs \
 && chmod 0555 /opt/tugantry/runtime/qichacha-proxy.mjs /opt/tugantry/runtime/qichacha-policy.mjs \
 && chmod 0555 /opt/tugantry/runtime/zhihu-proxy.mjs /opt/tugantry/runtime/zhihu-policy.mjs \
 && chmod 0555 /opt/tugantry/runtime/gcx-proxy.mjs /opt/tugantry/runtime/gcx-policy.mjs \
 && chmod 0555 /opt/tugantry/runtime/wecom-proxy.mjs \
 && chmod 0555 /opt/tugantry/runtime/dingtalk-task-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/markitdown-proxy.mjs \
 && chmod 0555 /opt/tugantry/runtime/flint-chart-proxy.mjs \
 && chmod 0555 /opt/tugantry/runtime/office-python.mjs \
 && chmod 0555 /opt/tugantry/runtime/xhs-proxy.mjs \
 && chmod 0555 /opt/tugantry/runtime/playwright-proxy.mjs \
 && chmod 0555 /opt/tugantry/runtime/plugin-loader.mjs /opt/tugantry/runtime/plugin-cli-proxy.mjs \
 && chmod 0555 /opt/tugantry/runtime/tencent-ocr-proxy.mjs \
 && chmod 0555 /opt/tugantry/runtime/media-proxy.mjs \
 && chmod 0555 /opt/tugantry/runtime/scm-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/gitea-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/tugantry-confirm-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/scheduled-task-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/background-task-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/readonly-subagent-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/niuflux-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/minimax-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/hunyuan-3d-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/tencent-web-search-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/project-files-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/local-computer-cli.mjs /opt/tugantry/runtime/local-computer-files-cli.mjs /opt/tugantry/runtime/local-browser-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/video-library-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/image-library-cli.mjs \
 && chmod 0555 /opt/tugantry/runtime/git-credential-tugantry.mjs \
 && chmod 0555 /usr/local/libexec/tugantry-landlock-exec /usr/local/libexec/tugantry-office-convert \
 && /usr/local/libexec/tugantry-office-convert --version \
 && /usr/local/libexec/tugantry-landlock-exec --version \
 && node --version \
 && npm --version \
 && npx --version \
 && corepack --version \
 && if [ "$RUNTIME_ENGINE" = codex ]; then \
      go version \
      && go env GOTOOLCHAIN GOPATH GOCACHE \
      && make --version \
      && gcc --version \
      && g++ --version \
      && pkg-config --version; \
    else \
      ! command -v go \
      && ! command -v make \
      && ! command -v gcc \
      && ! command -v g++ \
      && ! command -v pkg-config; \
    fi \
 && node --input-type=module -e "import { attachmentPolicy } from '/opt/tugantry/runtime/attachment-policy.mjs'; attachmentPolicy()" \
 && node --input-type=module -e "import { parseSkillDocument } from '/opt/tugantry/runtime/personal-skills.mjs'; import { skillPolicy } from '/opt/tugantry/runtime/personal-skill-policy.mjs'; if (skillPolicy().contentBytes !== 5242880 || parseSkillDocument(Buffer.from('---\\nname: smoke\\ndescription: Smoke\\n---\\n')).name !== 'smoke') process.exit(1)" \
 && if [ "$RUNTIME_ENGINE" = pi ]; then node --test /opt/tugantry/runtime/test/*.test.mjs && python3 -m unittest discover -s /opt/tugantry/runtime/test -p '*_test.py' && node /opt/tugantry/runtime/prototypes/sdk-three-session.mjs && pi --version; else node --check /opt/tugantry/runtime/bridge.mjs && test -x /usr/local/bin/codex; fi \
 && ffmpeg --help \
 && ffprobe --help \
 && wecom-cli --version \
 && dingtalk-task --version \
 && dws --version \
 && test "$(playwright-cli --version)" = "0.1.17" \
 && test ! -e /usr/local/lib/node_modules/@playwright \
 && test ! -e /usr/local/lib/node_modules/playwright \
 && test ! -e /usr/local/lib/node_modules/playwright-core \
 && test ! -e /ms-playwright \
 && xhs --version \
 && tencent-ocr --help \
 && dreamina --version \
 && markitdown --version \
 && flint-chart --version \
 && office-python --version \
 && scm --version \
 && gitea --version \
 && hunyuan-3d --version \
 && test -f /opt/tugantry/pi/skills/dreamina-cli/SKILL.md \
 && test -f /opt/tugantry/pi/skills/niuflux/SKILL.md \
 && test -f /opt/tugantry/pi/skills/minimax-h3/SKILL.md \
 && test -f /opt/tugantry/pi/skills/hunyuan-3d/SKILL.md \
 && test -f /opt/tugantry/pi/skills/dws/SKILL.md \
 && test -f /opt/tugantry/pi/skills/qichacha/SKILL.md \
 && test -f /opt/tugantry/pi/skills/zhihu/SKILL.md \
 && test -f /opt/tugantry/pi/skills/grafana-gcx/SKILL.md \
 && test -f /opt/tugantry/pi/skills/wecom-cli/SKILL.md \
 && test -f /opt/tugantry/pi/skills/video-library/SKILL.md \
 && test -f /opt/tugantry/pi/skills/image-library/SKILL.md \
 && test -f /opt/tugantry/pi/skills/playwright-cli/SKILL.md \
 && test -f /opt/tugantry/pi/skills/local-computer/SKILL.md \
 && test -f /opt/tugantry/pi/skills/xiaohongshu-cli/SKILL.md \
 && test -f /opt/tugantry/pi/skills/markitdown/SKILL.md \
 && test -f /opt/tugantry/pi/skills/office-documents/SKILL.md \
 && test -f /opt/tugantry/pi/skills/patent-disclosure/SKILL.md \
 && test -f /opt/tugantry/pi/skills/flint-chart/SKILL.md \
 && test -f /opt/tugantry/pi/skills/mermaid-diagrams/SKILL.md \
 && test -f /opt/tugantry/pi/skills/tencent-ocr/SKILL.md \
 && test -f /opt/tugantry/pi/skills/bind-dingtalk-group/SKILL.md \
 && test -f /opt/tugantry/pi/skills/scm-git/SKILL.md \
 && test -f /opt/tugantry/pi/skills/scheduled-task/SKILL.md \
 && test -f /opt/tugantry/pi/skills/background-task/SKILL.md \
 && test -f /opt/tugantry/pi/skills/readonly-subagent/SKILL.md \
 && test "$(qichacha --version)" = "qichacha proxy version 1.0.10" \
 && test "$(zhihu --version)" = "zhihu proxy version 1.0.0" \
 && gcx --version | grep -q "gcx version 0.4.4" \
 && background-task --version | grep -q "background-task version 1.0.0" \
 && readonly-subagent --version | grep -q "readonly-subagent version 1.0.0" \
 && test "$(dws --version | sed -n 's/^dws version v\([^ ]*\).*/\1/p')" = "$DWS_CLI_VERSION" \
 && test "$(xhs --version | sed -n 's/^xhs, version //p')" = "$XHS_CLI_VERSION" \
 && test "$(markitdown --version)" = "markitdown $MARKITDOWN_VERSION" \
 && chmod 0555 /opt/tugantry/runtime/init-dws-auth.sh \
 && chmod -R a+rX /opt/tugantry/mcp-cli /opt/tugantry/dingtalk /opt/tugantry/pi/skills
USER 10001:10001
ENV HOME=/home/tugantry TZ=Asia/Shanghai PI_WORKSPACE=/workspace PI_SESSION_DIR=/workspace/.tugantry/pi/sessions PORT=8787 PYTHONDONTWRITEBYTECODE=1 TUGANTRY_RUNTIME_ENGINE=$RUNTIME_ENGINE
WORKDIR /workspace
EXPOSE 8787
ENTRYPOINT ["node", "/opt/tugantry/runtime/bridge.mjs"]
