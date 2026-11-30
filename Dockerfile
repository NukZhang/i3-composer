FROM alpine:3.22 AS node-build
ARG APK_MIRROR=https://mirrors.aliyun.com/alpine
RUN sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${APK_MIRROR}|" /etc/apk/repositories \
    && apk add --no-cache nodejs npm

FROM node-build AS web-build
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/index.html web/vite.config.js ./
COPY web/src ./src
COPY web/public ./public
ARG VITE_DOCMOST_URL=http://127.0.0.1:3080/
RUN npm run build

FROM alpine:3.22 AS go-build
ARG TARGETARCH
ARG GO_DOWNLOAD_BASE=https://mirrors.aliyun.com/golang
ENV PATH=/usr/local/go/bin:$PATH \
    GOPROXY="https://goproxy.cn|https://proxy.golang.org" \
    CGO_ENABLED=0 \
    GOTOOLCHAIN=local
RUN set -eu; \
    case "$TARGETARCH" in \
      arm64) checksum=a290581cfe4fe28ddd737dde3095f3dbeb7f2e4065cab4eae44dfc53b760c2f7 ;; \
      amd64) checksum=031f088e5d955bab8657ede27ad4e3bc5b7c1ba281f05f245bcc304f327c987a ;; \
      *) exit 1 ;; \
    esac; \
    wget -q -T 30 -O /tmp/go.tar.gz "$GO_DOWNLOAD_BASE/go1.26.1.linux-$TARGETARCH.tar.gz"; \
    printf '%s  %s\n' "$checksum" /tmp/go.tar.gz | sha256sum -c -; \
    tar -xzf /tmp/go.tar.gz -C /usr/local; \
    rm /tmp/go.tar.gz
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN go build -trimpath -o /out/i3-composer ./cmd/i3-composer

FROM node-build AS e2e
RUN apk add --no-cache chromium \
    && npm install --prefix /tmp/regression --no-audit --no-fund --no-save playwright@1.58.2
ENV CHROMIUM_PATH=/usr/bin/chromium

FROM node:24.22.3-alpine@sha256:116b800c3754b440ee0aa3ed2f20f5bf3d99a554bfd9adeea09ea8017f6e85f5 AS app
WORKDIR /app
COPY --from=go-build /usr/local/go /usr/local/go
COPY --from=go-build /out/i3-composer /usr/local/bin/i3-composer
COPY --from=web-build /src/web/dist ./web/dist
# 构建上下文可能以 0600 导出清单。运行用户要读取锁文件，npm 安装的依赖也要可读、可执行。
COPY --chmod=0644 toolchains/node24/package.json toolchains/node24/package-lock.json ./toolchains/node24/
RUN umask 022 && node --version | grep -qx v24.22.3 \
    && npm --prefix toolchains/node24 ci --ignore-scripts --no-audit --no-fund
ENV I3_NODE_TOOLCHAIN=/app/toolchains/node24
# COPY 创建的父目录也可能继承 0644，运行用户需要目录的遍历权限。
RUN chmod 0755 /app/toolchains /app/toolchains/node24 \
    && mkdir -p /app/.i3-artifacts \
    && chown 65532:65532 /app/.i3-artifacts
ENV PATH=/usr/local/go/bin:$PATH \
    GOCACHE=/tmp/i3-go-cache \
    GOTOOLCHAIN=local \
    ARTIFACT_DIR=/app/.i3-artifacts
USER 65532:65532
# 用实际运行用户检查锁文件及编译器，避免只在 root 构建阶段通过。
RUN test -r "$I3_NODE_TOOLCHAIN/package.json" \
    && test -r "$I3_NODE_TOOLCHAIN/package-lock.json" \
    && test -r "$I3_NODE_TOOLCHAIN/node_modules/@types/node/package.json" \
    && test -x "$I3_NODE_TOOLCHAIN/node_modules/typescript/bin/tsc" \
    && node "$I3_NODE_TOOLCHAIN/node_modules/typescript/bin/tsc" --version
CMD ["sh", "-ec", "until wget -q -T 2 -O /dev/null http://127.0.0.1:3500/v1.0/healthz/outbound; do sleep 1; done; exec i3-composer"]
