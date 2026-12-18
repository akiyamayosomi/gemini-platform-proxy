FROM golang:1.27-alpine AS builder

ARG GOPROXY=https://proxy.golang.org,direct
ARG VERSION=dev
ARG BUILD_COMMIT=unknown
ARG BUILD_TIME=unknown

WORKDIR /build

COPY go.mod go.sum* ./
ENV GOPROXY=${GOPROXY}
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN CGO_ENABLED=0 go build \
    -buildvcs=false \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.buildCommit=${BUILD_COMMIT} -X main.buildTime=${BUILD_TIME}" \
    -o gemini-platform-proxy ./cmd/gemini-platform-proxy \
    && go clean -cache -modcache -testcache

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 -S gpp \
    && adduser -u 10001 -S -G gpp -h /app -s /sbin/nologin gpp

WORKDIR /app

COPY --from=builder /build/gemini-platform-proxy /app/gemini-platform-proxy
COPY config/config.example.json /app/config.example.json
COPY config/api_keys.example.txt /app/api_keys.example.txt
COPY config/models.json /app/models.json
COPY LICENSE NOTICE /app/
COPY entrypoint.sh /app/entrypoint.sh

RUN chmod +x /app/entrypoint.sh \
    && mkdir -p /app/config /app/logs /app/assets \
    && chown -R 10001:0 /app \
    && chmod -R g=u /app/config /app/logs /app/assets

ENV GPP_CONFIG=/app/config/config.json
ENV GPP_API_KEYS=/app/config/api_keys.txt
ENV GPP_MODELS=/app/config/models.json

EXPOSE 2156

USER 10001:10001

ENTRYPOINT ["/app/entrypoint.sh"]
