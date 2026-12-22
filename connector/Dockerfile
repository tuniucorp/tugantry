ARG GO_IMAGE=golang:1.26-alpine
ARG DISTROLESS_IMAGE=gcr.io/distroless/static:nonroot
FROM ${GO_IMAGE} AS build
ARG TARGETARCH=amd64
ARG ALPINE_MIRROR=https://dl-cdn.alpinelinux.org/alpine
ARG CONNECTOR_INSTALLERS_BASE_URL=""
ARG CONNECTOR_SHA256SUMS_URL=""
WORKDIR /src
RUN if [ "$ALPINE_MIRROR" != "https://dl-cdn.alpinelinux.org/alpine" ]; then \
      sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${ALPINE_MIRROR}|g" /etc/apk/repositories; \
    fi \
 && apk add --no-cache curl jq
COPY downloads-server/go.mod ./
COPY downloads-server/main.go downloads-server/main_test.go ./
RUN go test -v ./... \
 && CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags='-s -w' -o /out/downloads-server .

RUN mkdir -p /out/downloads
COPY dist-installers/ /out/downloads/
RUN set -eu; \
    if [ -n "${CONNECTOR_INSTALLERS_BASE_URL}" ]; then \
      base="${CONNECTOR_INSTALLERS_BASE_URL%/}"; \
      manifest_tmp="/tmp/manifest.json"; \
      curl --retry 3 --retry-all-errors -fsSL "${base}/manifest.json" -o "${manifest_tmp}"; \
      cp "${manifest_tmp}" /out/downloads/manifest.json; \
      sums_url="${CONNECTOR_SHA256SUMS_URL:-${base}/SHA256SUMS.txt}"; \
      if curl --retry 3 --retry-all-errors -fsSL "${sums_url}" -o /tmp/SHA256SUMS.txt; then \
        cp /tmp/SHA256SUMS.txt /out/downloads/SHA256SUMS.txt; \
      fi; \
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
      rm -f "${manifest_tmp}" /tmp/SHA256SUMS.txt; \
    fi

FROM ${DISTROLESS_IMAGE}
COPY --from=build /out/downloads-server /downloads-server
COPY --from=build /out/downloads /downloads/connector
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/downloads-server"]
