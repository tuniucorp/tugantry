ARG MEDIA_IMAGE_PLATFORM=linux/amd64
ARG NODE_BASE_IMAGE=node:24-bookworm-slim
ARG FFMPEG_IMAGE=docker.io/mwader/static-ffmpeg@sha256:33f770f812cbfc3de96c547157fc9faf8bd95a36481753439ffa761045167585
FROM --platform=$MEDIA_IMAGE_PLATFORM ${FFMPEG_IMAGE} AS ffmpeg
FROM ${NODE_BASE_IMAGE}
ARG FFMPEG_VERSION=8.1.2
ARG FFMPEG_SHA256=7b3fb9508c20166ab3ba236a9585c3e22e903880723c1a6448e69ae6e4cd88d2
ARG FFPROBE_SHA256=fe39eb91eb04dd18dff3870a87b59e41be997476c2d373c46ff7e12bb284743c

COPY --from=ffmpeg /ffmpeg /usr/local/bin/ffmpeg
COPY --from=ffmpeg /ffprobe /usr/local/bin/ffprobe
COPY workers/worker-lib/http-server.mjs /opt/tugantry/worker-lib/http-server.mjs
COPY workers/media-worker/server.mjs /opt/tugantry/media-worker/server.mjs
COPY workers/media-worker/worker.test.mjs /opt/tugantry/media-worker/worker.test.mjs

RUN echo "$FFMPEG_SHA256  /usr/local/bin/ffmpeg" | sha256sum -c - \
 && echo "$FFPROBE_SHA256  /usr/local/bin/ffprobe" | sha256sum -c - \
 && ffmpeg -version | head -1 | grep -q "ffmpeg version $FFMPEG_VERSION" \
 && ffprobe -version | head -1 | grep -q "ffprobe version $FFMPEG_VERSION" \
 && MEDIA_WORKER_SERVER=/opt/tugantry/media-worker/server.mjs node --test /opt/tugantry/media-worker/worker.test.mjs \
 && rm /opt/tugantry/media-worker/worker.test.mjs \
 && chmod 0555 /usr/local/bin/ffmpeg /usr/local/bin/ffprobe /opt/tugantry/media-worker/server.mjs /opt/tugantry/worker-lib/http-server.mjs

USER 10001:10001
ENV HOME=/tmp PORT=8793
WORKDIR /tmp
EXPOSE 8793
HEALTHCHECK --interval=10s --timeout=2s --start-period=5s --retries=3 CMD ["node", "-e", "fetch('http://127.0.0.1:8793/healthz').then(r=>{if(!r.ok)process.exit(1)}).catch(()=>process.exit(1))"]
ENTRYPOINT ["node", "/opt/tugantry/media-worker/server.mjs"]
