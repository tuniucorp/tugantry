# Optional Dockerfile hosting built TuGantry Android APK installers under /downloads/android.
# Build from repository root: docker build -f android/Dockerfile .
ARG GO_IMAGE=golang:1.26-alpine
ARG DISTROLESS_IMAGE=gcr.io/distroless/static:nonroot
FROM ${GO_IMAGE} AS build
ARG TARGETARCH=amd64
ARG ALPINE_MIRROR=https://dl-cdn.alpinelinux.org/alpine
ARG ANDROID_DOWNLOADS_BASE_URL=""
WORKDIR /src
RUN if [ "$ALPINE_MIRROR" != "https://dl-cdn.alpinelinux.org/alpine" ]; then \
      sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${ALPINE_MIRROR}|g" /etc/apk/repositories; \
    fi \
 && apk add --no-cache curl jq
COPY connector/downloads-server/go.mod ./
COPY connector/downloads-server/main.go connector/downloads-server/main_test.go ./
RUN go test -v ./... \
 && CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags='-s -w' -o /out/downloads-server .

RUN mkdir -p /out/downloads
COPY android/dist/ /out/downloads/
RUN set -eu; \
    if [ -n "${ANDROID_DOWNLOADS_BASE_URL}" ]; then \
      base="${ANDROID_DOWNLOADS_BASE_URL%/}"; \
      manifest_tmp="/tmp/manifest.json"; \
      curl --retry 3 --retry-all-errors -fsSL "${base}/manifest.json" -o "${manifest_tmp}"; \
      cp "${manifest_tmp}" /out/downloads/manifest.json; \
      for extra in index.html icon.png SHA256SUMS.txt tugantry-android.apk; do \
        curl --retry 3 --retry-all-errors -fsSL "${base}/${extra}" -o "/out/downloads/${extra}" || true; \
      done; \
      for name in $(jq -r '.files[]?.name // empty' "${manifest_tmp}"); do \
        case "${name}" in \
          */*|*\\*|.*|"") echo "invalid installer filename: ${name}" >&2; exit 1 ;; \
        esac; \
        curl --retry 3 --retry-all-errors -fsSL "${base}/${name}" -o "/out/downloads/${name}"; \
        expected="$(jq -r --arg n "${name}" '.files[] | select(.name == $n) | .sha256 // empty' "${manifest_tmp}")"; \
        if [ -n "${expected}" ]; then \
          echo "${expected}  /out/downloads/${name}" | sha256sum -c -; \
        fi; \
      done; \
      rm -f "${manifest_tmp}"; \
    fi

FROM ${DISTROLESS_IMAGE}
ENV DOWNLOADS_DIR=/downloads/android DOWNLOADS_BASE_PATH=/downloads/android
COPY --from=build /out/downloads-server /downloads-server
COPY --from=build /out/downloads /downloads/android
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/downloads-server"]
