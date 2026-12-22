ARG MEDIA_IMAGE_PLATFORM=linux/amd64
ARG NODE_BASE_IMAGE=node:24-bookworm-slim
ARG FFMPEG_IMAGE=docker.io/mwader/static-ffmpeg@sha256:33f770f812cbfc3de96c547157fc9faf8bd95a36481753439ffa761045167585
FROM --platform=$MEDIA_IMAGE_PLATFORM ${FFMPEG_IMAGE} AS ffmpeg
FROM ${NODE_BASE_IMAGE}
ARG FFMPEG_VERSION=8.1.2

COPY --from=ffmpeg /ffmpeg /usr/local/bin/ffmpeg
COPY --from=ffmpeg /ffprobe /usr/local/bin/ffprobe
COPY workers/worker-lib/http-server.mjs /opt/tugantry/worker-lib/http-server.mjs
COPY workers/video-index-worker/server.mjs /opt/tugantry/video-index-worker/server.mjs
COPY workers/video-index-worker/pipeline.mjs /opt/tugantry/video-index-worker/pipeline.mjs
COPY workers/video-index-worker/volc-ark.mjs /opt/tugantry/video-index-worker/volc-ark.mjs
COPY workers/video-index-worker/worker.test.mjs /opt/tugantry/video-index-worker/worker.test.mjs

RUN ffmpeg -version | head -1 | grep -q "ffmpeg version $FFMPEG_VERSION" \
 && ffprobe -version | head -1 | grep -q "ffprobe version $FFMPEG_VERSION" \
 && VIDEO_INDEX_WORKER_SERVER=/opt/tugantry/video-index-worker/server.mjs node --test /opt/tugantry/video-index-worker/worker.test.mjs \
 && rm /opt/tugantry/video-index-worker/worker.test.mjs \
 && chmod 0555 /usr/local/bin/ffmpeg /usr/local/bin/ffprobe /opt/tugantry/video-index-worker/server.mjs /opt/tugantry/video-index-worker/pipeline.mjs /opt/tugantry/video-index-worker/volc-ark.mjs /opt/tugantry/worker-lib/http-server.mjs

USER 10001:10001
ENV HOME=/tmp PORT=8799
WORKDIR /tmp
EXPOSE 8799
HEALTHCHECK --interval=10s --timeout=2s --start-period=5s --retries=3 CMD ["node", "-e", "fetch('http://127.0.0.1:8799/healthz').then(r=>{if(!r.ok)process.exit(1)}).catch(()=>process.exit(1))"]
ENTRYPOINT ["node", "/opt/tugantry/video-index-worker/server.mjs"]
