# 本地运行

需要 Python 3.9+、JDK 21、Maven 3.9、Node 22+、本机 Docker Compose 和 OpenSSL。首次构建需下载依赖。使用干净的终端，在仓库根目录依次执行。

## 1. 构建和启动

```sh
python3 tests/integration/check_guards.py
sh scripts/build.sh
export PBC_DATA_MODE=fixtures
export COMPOSE_PROJECT_NAME="pbc-$PBC_DATA_MODE-$(openssl rand -hex 5)"
export PBC_DB_PASSWORD=$(openssl rand -hex 24)
export PBC_SEED_PASSWORD=$(openssl rand -hex 20)
export PBC_PORT=18080 BASE=http://127.0.0.1:18080
docker compose up -d
curl --retry 25 --retry-all-errors --retry-delay 1 -fsS "$BASE/healthz"
```

演示时将 PBC_DATA_MODE 改成 demo 后从头启动，勿复用验收库。Compose 中的 @@persistenceProvider@@ 使用 Flyway 自动建表，业务库初始为空。测试使用 H2 和模拟 Dapr，真实组件由下一步验证。

## 2. 显式导入样例

```sh
PASS=$(python3 scripts/seed.py "$PBC_DATA_MODE") && export PASS
printf '%s\n' "$PASS"
```

在本地私密终端查看临时口令，勿写入日志。打开 http://127.0.0.1:18080 ，使用 case1 和上述口令登录。账号见 [验收表](docs/acceptance/traceability.md)。脚本只接受本机 Unix socket 上、项目名称和数据库标记都匹配的独立 Compose 项目。相同实例只装载一次。

## 3. 浏览器验收

使用 fixtures 实例。需要 Playwright 和 Chromium，可在本地设置 NODE_PATH 和 CHROMIUM_PATH，或使用以下临时安装方式。视觉检查在新增数据之前执行，输出写入 visual-results。无原型时标记「判不了」，不影响独立业务验收。

```sh
export PW_DIR=$(mktemp -d)
npm install --prefix "$PW_DIR" playwright
export NODE_PATH="$PW_DIR/node_modules"
"$PW_DIR/node_modules/.bin/playwright" install chromium
if [ -f docs/prototype/manifest.json ]; then node tests/visual/compare.cjs; fi
node tests/e2e/verify.cjs
docker compose exec -T redis redis-cli --scan
@@write@@
# 等待派发后核对新增 ID 与事件 data.id，并确认待发数归零。
@@postgresql@@
docker compose exec -T postgresql psql -U pbc -d pbc -c "SELECT id,created_at FROM @@table@@; SELECT COUNT(*) FROM pbc_outbox"
@@enddb@@
@@mysql@@
docker compose exec -T mysql sh -c 'MYSQL_PWD="$MYSQL_PASSWORD" mysql --default-character-set=utf8mb4 -upbc pbc -e "SELECT id,created_at FROM @@table@@; SELECT COUNT(*) FROM pbc_outbox"'
@@enddb@@
docker compose exec -T redis redis-cli XRANGE @@slug@@.created - +
@@end@@
```

## 4. 回收

同一终端运行 `docker compose down` 及 `unset PASS PBC_DB_PASSWORD PBC_SEED_PASSWORD COMPOSE_PROJECT_NAME PBC_DATA_MODE BASE PBC_PORT`。临时库随容器停止清空。

客户部署请先读 [迁移规范](database/README.md) 和 [环境配置](deploy/ENVIRONMENTS.md)。生产部署不运行上述装载流程。
