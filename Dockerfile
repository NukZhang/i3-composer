ARG I3_DSH_DEBIAN_IMAGE=node:24.11.1-bookworm
ARG I3_COMPOSER_BASE_PREFIX=

FROM ${I3_COMPOSER_BASE_PREFIX}alpine:3.22 AS node-build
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

FROM ${I3_COMPOSER_BASE_PREFIX}alpine:3.22 AS go-build
ARG TARGETARCH
ARG GO_DOWNLOAD_BASE=https://mirrors.aliyun.com/golang
ARG APK_MIRROR=https://mirrors.aliyun.com/alpine
ENV PATH=/usr/local/go/bin:$PATH \
    GOPROXY="https://goproxy.cn|https://proxy.golang.org" \
    CGO_ENABLED=0 \
    GOTOOLCHAIN=local
# 预装 git、git-daemon（提供 git-http-backend，供 internal/scm 本地 Git HTTP fixture 使用）与 python3
# （供 internal/bff 发布单测中的 stub HTTP 进程使用），使 CI 复用 go-build 镜像可全量通过 go test ./...（#IL2CVJ）；
# 最终 app 镜像仅拷贝 /usr/local/go 与产物二进制，结构与体积不变。
RUN sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${APK_MIRROR}|" /etc/apk/repositories \
    && apk add --no-cache git git-daemon python3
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
COPY docs/embed.go docs/WORKBUDDY_QUICKSTART.md ./docs/
COPY workbuddy-skills ./workbuddy-skills
COPY .agents/skills/ ./.agents/skills/
RUN go build -trimpath -o /out/i3-composer ./cmd/i3-composer

FROM go-build AS go-test
# 发布验收需要覆盖 deploy 下的 Go 包，应用编译不依赖这些部署辅助程序。
COPY deploy ./deploy
# Go 单测按仓库相对路径核对文档互引、AD Schema、评审核对表、医美 BRD 样例与历史会话账本（#IL5HV7）；
# 仅拷入 go-test 阶段，不进入 go-build 及最终 app 运行镜像。
COPY docs/glossary.md docs/EXECUTION.md docs/whitepaper.md docs/ad-design-model-v2.schema.json docs/ad-evaluation.md ./docs/
COPY docs/templates ./docs/templates
COPY docs/proposals/2026-12-multi-agent/ad-workbench/brd.md ./docs/proposals/2026-12-multi-agent/ad-workbench/
COPY docs/selftest-conv-e2e-rerun/ledger/session-WNUY56DMZOVWLTX6AYMDN4PLSS.json ./docs/selftest-conv-e2e-rerun/ledger/

FROM node-build AS e2e
RUN apk add --no-cache chromium font-noto-cjk \
    && npm install --prefix /tmp/regression --no-audit --no-fund --no-save playwright@1.58.2
COPY internal/pipeline/scripts/browser_verify.cjs /opt/i3-acceptance/
RUN mkdir /out && chown 65532:65532 /out
ENV CHROMIUM_PATH=/usr/bin/chromium NODE_PATH=/tmp/regression/node_modules

FROM ${I3_COMPOSER_BASE_PREFIX}node:24.22.3-alpine@sha256:116b800c3754b440ee0aa3ed2f20f5bf3d99a554bfd9adeea09ea8017f6e85f5 AS app
ARG APK_MIRROR=https://mirrors.aliyun.com/alpine
WORKDIR /app
# 预装 JDK 21 与 Maven，使容器原生支持 AD 声明的 Java Spring Boot 3 + Vue 3 项目构建与真跑测试（#IL1PPO）。
RUN sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${APK_MIRROR}|" /etc/apk/repositories \
    && apk add --no-cache openjdk21 maven git python3
ENV JAVA_HOME=/usr/lib/jvm/java-21-openjdk \
    MAVEN_OPTS="-Xmx384m"
COPY --from=go-build /usr/local/go /usr/local/go
# 构建上下文可能以 0600 导出清单。运行用户要读取锁文件，npm 安装的依赖也要可读、可执行。
COPY --chmod=0644 toolchains/node24/package.json toolchains/node24/package-lock.json ./toolchains/node24/
RUN umask 022 && node --version | grep -qx v24.22.3 \
    && npm --prefix toolchains/node24 ci --ignore-scripts --no-audit --no-fund
# 离线预装 Node 24 数据库驱动（mysql2 / pg / ioredis；SQLite 走内置 node:sqlite，Dapr 走内置 fetch），
# 独立于 toolchains/node24，保持既有 NodeExecutionPlan().LockSHA 不可变契约（#IL2143）。
COPY --chmod=0644 toolchains/node-db/package.json toolchains/node-db/package-lock.json ./toolchains/node-db/
RUN umask 022 && npm --prefix toolchains/node-db ci --ignore-scripts --no-audit --no-fund
# 离线预装 Vue 3 + Vite 工具链，支持无外网沙箱执行 vite build。
COPY --chmod=0644 toolchains/vue3/package.json ./toolchains/vue3/
RUN umask 022 && npm --prefix toolchains/vue3 install --no-audit --no-fund
# 离线预热 Go 数据库驱动模块缓存（mysql / pgx / go-redis / modernc sqlite，均兼容 CGO_ENABLED=0），
# 预热后离线编译校验依赖完整性，确保只读挂载与 --network none 沙箱可复用（#IL2143）。
COPY toolchains/go /tmp/go-warmup
RUN umask 022 && mkdir -p /app/toolchains/gomod \
    && cd /tmp/go-warmup \
    && PATH=/usr/local/go/bin:$PATH \
       GOMODCACHE=/app/toolchains/gomod \
       GOCACHE=/tmp/go-warmup-cache \
       GOPROXY="https://goproxy.cn|https://proxy.golang.org" \
       GOTOOLCHAIN=local \
       CGO_ENABLED=0 \
       go mod download \
    && PATH=/usr/local/go/bin:$PATH \
       GOMODCACHE=/app/toolchains/gomod \
       GOCACHE=/tmp/go-warmup-cache \
       GOPROXY=off \
       GOSUMDB=off \
       GOTOOLCHAIN=local \
       CGO_ENABLED=0 \
       go build ./... \
    && rm -rf /tmp/go-warmup /tmp/go-warmup-cache
# 离线预热 Spring Boot 3.3.5 + JUnit 5 + H2 / MySQL / PostgreSQL / SQLite / Redis Maven 本地仓库，
# 去除 _remote.repositories 确保 -o 离线模式稳定命中（#IL2143）。
COPY toolchains/java21 /tmp/java21-warmup
RUN umask 022 && mkdir -p /app/toolchains/m2 \
    && mvn -B -f /tmp/java21-warmup/pom.xml -s /tmp/java21-warmup/settings.xml -Dmaven.repo.local=/app/toolchains/m2 package \
    && find /app/toolchains/m2 -name '_remote.repositories' -delete \
    && rm -rf /tmp/java21-warmup
COPY --from=go-build /src/.agents/skills/ /app/.agents/skills/
ENV I3_PBC_SKILL_DIR=/app/.agents/skills/i3-pbc
COPY --from=go-build /out/i3-composer /usr/local/bin/i3-composer
COPY --from=web-build /src/web/dist ./web/dist
ENV I3_NODE_TOOLCHAIN=/app/toolchains/node24 \
    I3_NODE_DB_TOOLCHAIN=/app/toolchains/node-db \
    I3_VUE_TOOLCHAIN=/app/toolchains/vue3 \
    I3_JAVA_M2=/app/toolchains/m2 \
    I3_GO_MODCACHE=/app/toolchains/gomod
# COPY 创建的父目录也可能继承 0644，运行用户需要目录的遍历权限。
RUN chmod -R a+rX /app/toolchains /app/.agents \
    && mkdir -p /app/.i3-artifacts \
    && chown 65532:65532 /app/.i3-artifacts
ENV PATH=/usr/lib/jvm/java-21-openjdk/bin:/usr/local/go/bin:$PATH \
    GOCACHE=/tmp/i3-go-cache \
    GOTOOLCHAIN=local \
    ARTIFACT_DIR=/app/.i3-artifacts
USER 65532:65532
# 用实际运行用户检查 Go / Node / Vue 3 / JDK 21 / Maven 及离线 DB 驱动工具链，避免只在 root 构建阶段通过。
RUN test -r "$I3_NODE_TOOLCHAIN/package.json" \
    && test -r "$I3_NODE_TOOLCHAIN/package-lock.json" \
    && test -r "$I3_NODE_TOOLCHAIN/node_modules/@types/node/package.json" \
    && test -x "$I3_NODE_TOOLCHAIN/node_modules/typescript/bin/tsc" \
    && node "$I3_NODE_TOOLCHAIN/node_modules/typescript/bin/tsc" --version \
    && test -r "$I3_NODE_DB_TOOLCHAIN/package.json" \
    && test -r "$I3_NODE_DB_TOOLCHAIN/package-lock.json" \
    && test -r "$I3_NODE_DB_TOOLCHAIN/node_modules/mysql2/package.json" \
    && test -r "$I3_NODE_DB_TOOLCHAIN/node_modules/pg/package.json" \
    && test -r "$I3_NODE_DB_TOOLCHAIN/node_modules/ioredis/package.json" \
    && test -r "$I3_VUE_TOOLCHAIN/node_modules/vue/package.json" \
    && test -r "$I3_VUE_TOOLCHAIN/node_modules/vite/package.json" \
    && test -d "$I3_GO_MODCACHE/cache/download/github.com/go-sql-driver/mysql/@v" \
    && test -r "$I3_GO_MODCACHE/cache/download/github.com/go-sql-driver/mysql/@v" \
    && test -d "$I3_GO_MODCACHE/cache/download/github.com/jackc/pgx/v5/@v" \
    && test -r "$I3_GO_MODCACHE/cache/download/github.com/jackc/pgx/v5/@v" \
    && test -d "$I3_GO_MODCACHE/cache/download/github.com/redis/go-redis/v9/@v" \
    && test -r "$I3_GO_MODCACHE/cache/download/github.com/redis/go-redis/v9/@v" \
    && test -d "$I3_GO_MODCACHE/cache/download/modernc.org/sqlite/@v" \
    && test -r "$I3_GO_MODCACHE/cache/download/modernc.org/sqlite/@v" \
    && java -version \
    && mvn --version \
    && test -d "$I3_JAVA_M2/org/springframework/boot" \
    && test -d "$I3_JAVA_M2/com/h2database/h2" \
    && test -d "$I3_JAVA_M2/com/mysql/mysql-connector-j" \
    && test -d "$I3_JAVA_M2/org/flywaydb/flyway-database-postgresql" \
    && test -d "$I3_JAVA_M2/org/springframework/boot/spring-boot-starter-actuator" \
    && test -d "$I3_JAVA_M2/org/postgresql/postgresql" \
    && test -d "$I3_JAVA_M2/org/xerial/sqlite-jdbc" \
    && test -d "$I3_JAVA_M2/org/springframework/boot/spring-boot-starter-data-redis"
CMD ["sh", "-ec", "until wget -q -T 2 -O /dev/null http://127.0.0.1:3500/v1.0/healthz/outbound; do sleep 1; done; exec i3-composer"]

FROM go-build AS dsh-bin
RUN go build -trimpath -o /out/i3-dsh-runner ./cmd/i3-dsh-runner

FROM docker:29-cli AS docker-cli

FROM alpine:3.22 AS dsh-relay
COPY --from=dsh-bin /out/i3-dsh-runner /usr/local/bin/i3-dsh-runner
ENTRYPOINT ["/usr/local/bin/i3-dsh-runner"]

FROM dsh-relay AS dsh-control
COPY --from=docker-cli /usr/local/bin/docker /usr/local/bin/docker

FROM ${I3_DSH_DEBIAN_IMAGE} AS dsh-worker
COPY --from=dsh-bin /usr/local/go /usr/local/go
COPY --from=dsh-bin /out/i3-dsh-runner /usr/local/bin/i3-dsh-runner
# 已验证的本地 Debian 依赖镜像可以复用。默认镜像直接安装锁定版本的发行包。
RUN if [ ! -r /opt/dsh/node_modules/@deepseek-ai/dsh/lib/bin.js ]; then \
      npm install --prefix /opt/dsh --ignore-scripts --no-audit --no-fund @deepseek-ai/dsh@0.2.2-rc.5; \
    fi \
    && node /opt/dsh/node_modules/@deepseek-ai/dsh/lib/bin.js --version | grep -Fx 0.2.2-rc.5
ENV PATH=/usr/local/go/bin:$PATH \
    GOCACHE=/tmp/go-cache \
    GOTOOLCHAIN=local \
    GOPROXY=off \
    GOSUMDB=off \
    HOME=/tmp \
    SHELL=/bin/bash
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/i3-dsh-runner"]

# 保留无 --target 时原有的应用镜像。
FROM app AS default
