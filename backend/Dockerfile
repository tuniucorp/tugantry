ARG GO_IMAGE=golang:1.26-alpine
ARG DISTROLESS_IMAGE=gcr.io/distroless/static:nonroot
FROM ${GO_IMAGE} AS build
ARG TARGETARCH=amd64
ARG ALPINE_MIRROR=https://dl-cdn.alpinelinux.org/alpine
ARG FRP_ARCHIVE_URL=""
WORKDIR /src
RUN if [ "$ALPINE_MIRROR" != "https://dl-cdn.alpinelinux.org/alpine" ]; then \
      sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${ALPINE_MIRROR}|g" /etc/apk/repositories; \
    fi \
 && apk add --no-cache git git-daemon curl
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=$GOPROXY
RUN frp_url="${FRP_ARCHIVE_URL:-https://github.com/fatedier/frp/releases/download/v0.71.0/frp_0.71.0_linux_${TARGETARCH}.tar.gz}" \
 && curl --retry 3 --retry-all-errors -fsSL "$frp_url" -o /tmp/frp.tar.gz \
 && case "$TARGETARCH" in \
      amd64) expected="84f27e39f11169f7adcef8e8b70c9329de17747b1f14dad9fb95eef5682ea716" ;; \
      arm64) expected="f33c293c275d8fc68c654b6fba8f10b2551d6463d09a9fc9cffb7227eae82266" ;; \
      *) echo "unsupported TARGETARCH: $TARGETARCH" >&2; exit 1 ;; \
    esac \
 && echo "${expected}  /tmp/frp.tar.gz" | sha256sum -c - \
 && tar -xzf /tmp/frp.tar.gz -C /tmp \
 && cp /tmp/frp_0.71.0_linux_${TARGETARCH}/frps /out-frps \
 && cp /tmp/frp_0.71.0_linux_${TARGETARCH}/LICENSE /out-frps-license \
 && /out-frps --version | grep -Fx '0.71.0' \
 && rm -rf /tmp/frp.tar.gz /tmp/frp_0.71.0_linux_${TARGETARCH}
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN go test -timeout 20m ./... \
 && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/tugantry ./cmd/tugantry \
 && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/dingtalk-worker ./cmd/dingtalk-worker \
 && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/connector-frp-plugin ./cmd/connector-frp-plugin \
 && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/storage-controller ./cmd/storage-controller \
 && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/migrate-control-db ./cmd/migrate-control-db

FROM ${DISTROLESS_IMAGE}
COPY --from=build /out/tugantry /tugantry
COPY --from=build /out/dingtalk-worker /dingtalk-worker
COPY --from=build /out/connector-frp-plugin /connector-frp-plugin
COPY --from=build /out-frps /frps
COPY --from=build /out-frps-license /licenses/frp-LICENSE
COPY --from=build /out/storage-controller /storage-controller
COPY --from=build /out/migrate-control-db /migrate-control-db
EXPOSE 8080
ENTRYPOINT ["/tugantry"]
