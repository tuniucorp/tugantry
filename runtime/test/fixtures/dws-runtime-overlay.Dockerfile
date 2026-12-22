# 仅用于离线兼容验收；不作为发布包或完整源码镜像。
ARG RUNTIME_IMAGE
FROM ${RUNTIME_IMAGE}
USER 0:0
COPY runtime/dws-cli.mjs /opt/tugantry/runtime/dws-cli.mjs
COPY runtime/skills/dws/scripts/download-chat-image.mjs /opt/tugantry/pi/skills/dws/scripts/download-chat-image.mjs
RUN chmod 0555 /opt/tugantry/runtime/dws-cli.mjs \
 && ln -sfn /opt/tugantry/runtime/dws-cli.mjs /usr/local/bin/dws
USER 10001:10001
