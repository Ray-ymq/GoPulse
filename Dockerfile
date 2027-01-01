# syntax=docker/dockerfile:1

# 构建阶段：编译后端 server 与迁移工具 migrate 两个静态二进制。
FROM golang:1.26-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG TARGETOS=linux
ARG TARGETARCH

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/gopulse-server ./cmd/server \
 && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/gopulse-migrate ./cmd/migrate

# 运行阶段：只包含二进制与最小运行时依赖，以非 root 用户运行。
FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S gopulse \
 && adduser -S -G gopulse gopulse \
 && mkdir -p /var/lib/gopulse/media \
 && chown -R gopulse:gopulse /var/lib/gopulse

WORKDIR /app

COPY --from=build /out/gopulse-server /usr/local/bin/gopulse-server
COPY --from=build /out/gopulse-migrate /usr/local/bin/gopulse-migrate

ENV TZ=UTC
ENV GOPULSE_MEDIA_ROOT=/var/lib/gopulse/media
USER gopulse

EXPOSE 8080

# 默认启动 HTTP 服务；compose 中的 migrate 任务覆盖 command 执行迁移。
CMD ["/usr/local/bin/gopulse-server"]
