# Optional thin Runtime overlay for heavy scripts, large (>1 MiB) references,
# internal libraries, or prebuilt company CLI binaries.
# Standard Skills and HTTP workers do NOT need this image (TUGANTRY_PLUGINS handles them zero-rebuild).
ARG BASE_IMAGE=ghcr.io/tugantry/tugantry-runtime-pi:latest
FROM ${BASE_IMAGE}

USER root

COPY runtime-overlay/scripts /opt/acme/scripts
RUN chmod -R a+rX /opt/acme \
 && printf '#!/bin/sh\nexec python3 /opt/acme/scripts/release_report.py "$@"\n' > /usr/local/bin/acme-release-report \
 && chmod +x /usr/local/bin/acme-release-report

USER 10001:10001
