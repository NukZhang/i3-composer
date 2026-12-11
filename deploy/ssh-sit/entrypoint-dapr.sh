#!/usr/bin/env bash
set -euo pipefail

# i3 Composer SIT 统一容器入口脚本：
#   1. 根据 I3_DATA_STORE=mysql|postgres|redis|sqlite|none 启停容器内置存储（或接入 I3_DATA_EXTERNAL_DSN）；
#   2. 渲染 /run/dapr/components/statestore.yaml 并启动单机模式 daprd（不依赖外部 placement/scheduler）；
#   3. 等待 Dapr outbound 健康就绪后启动业务进程，捕获 SIGTERM/SIGINT 按「业务 -> daprd -> 存储」顺序优雅落盘退出。

I3_DATA_STORE=$(printf '%s' "${I3_DATA_STORE:-mysql}" | tr '[:upper:]' '[:lower:]')
I3_DAPR_ENABLED=$(printf '%s' "${I3_DAPR_ENABLED:-true}" | tr '[:upper:]' '[:lower:]')
I3_UNIT_ID=${I3_UNIT_ID:-app}
CONTAINER_PORT=${CONTAINER_PORT:-8080}
DAPR_HTTP_PORT=${DAPR_HTTP_PORT:-3500}
DAPR_GRPC_PORT=${DAPR_GRPC_PORT:-50001}
DAPR_STATE_STORE=${DAPR_STATE_STORE:-statestore}
DAPR_LOG_LEVEL=${DAPR_LOG_LEVEL:-warn}
I3_SPEC_DATA_DIR=${I3_SPEC_DATA_DIR:-/data}
I3_DATA_EXTERNAL_DSN=${I3_DATA_EXTERNAL_DSN:-}
I3_DB_NAME=${I3_DB_NAME:-i3_app}
I3_DB_USER=${I3_DB_USER:-i3}
I3_DB_PASS=${I3_DB_PASS:-i3pass}

export PATH="/usr/libexec/postgresql16:${PATH}"

log() {
    printf '[i3-runtime] %s\n' "$*" >&2
}

fail() {
    printf '[i3-runtime] ERROR: %s\n' "$*" >&2
    exit 1
}

case "$I3_DATA_STORE" in
    mysql|postgres|redis|sqlite|none) ;;
    *) fail "unsupported I3_DATA_STORE: $I3_DATA_STORE (expected mysql|postgres|redis|sqlite|none)" ;;
esac

case "$I3_DAPR_ENABLED" in
    true|false) ;;
    *) fail "unsupported I3_DAPR_ENABLED: $I3_DAPR_ENABLED (expected true|false)" ;;
esac

mkdir -p "$I3_SPEC_DATA_DIR" /run/dapr/components

DB_PID=""
DAPR_PID=""
APP_PID=""
SHUTTING_DOWN=0

wait_pid_exit() {
    local pid=$1 timeout=$2 i
    [[ -n $pid ]] || return 0
    for ((i = 0; i < timeout * 10; i++)); do
        if ! kill -0 "$pid" 2>/dev/null; then
            wait "$pid" 2>/dev/null || true
            return 0
        fi
        sleep 0.1
    done
    kill -KILL "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
}

stop_embedded_db() {
    [[ -n $DB_PID ]] || return 0
    if ! kill -0 "$DB_PID" 2>/dev/null; then
        wait "$DB_PID" 2>/dev/null || true
        DB_PID=""
        return 0
    fi
    log "stopping embedded $I3_DATA_STORE (pid=$DB_PID)..."
    case "$I3_DATA_STORE" in
        mysql)
            mariadb-admin --socket=/run/mysqld/mysqld.sock -u root shutdown >/dev/null 2>&1 || kill -TERM "$DB_PID" 2>/dev/null || true
            wait_pid_exit "$DB_PID" 15
            ;;
        postgres)
            su-exec postgres pg_ctl -D "$I3_SPEC_DATA_DIR/postgres" -m fast -w stop >/dev/null 2>&1 || kill -TERM "$DB_PID" 2>/dev/null || true
            wait_pid_exit "$DB_PID" 15
            ;;
        redis)
            redis-cli -h 127.0.0.1 -p 6379 shutdown save >/dev/null 2>&1 || kill -TERM "$DB_PID" 2>/dev/null || true
            wait_pid_exit "$DB_PID" 10
            ;;
        *)
            kill -TERM "$DB_PID" 2>/dev/null || true
            wait_pid_exit "$DB_PID" 10
            ;;
    esac
    DB_PID=""
}

cleanup() {
    if (( SHUTTING_DOWN == 1 )); then
        return 0
    fi
    SHUTTING_DOWN=1
    if [[ -n $APP_PID ]] && kill -0 "$APP_PID" 2>/dev/null; then
        log "stopping business process (pid=$APP_PID)..."
        kill -TERM "$APP_PID" 2>/dev/null || true
        wait_pid_exit "$APP_PID" 10
    fi
    if [[ -n $DAPR_PID ]] && kill -0 "$DAPR_PID" 2>/dev/null; then
        log "stopping daprd (pid=$DAPR_PID)..."
        kill -TERM "$DAPR_PID" 2>/dev/null || true
        wait_pid_exit "$DAPR_PID" 5
    fi
    stop_embedded_db
}

on_signal() {
    local sig=$1
    log "received $sig, shutting down gracefully..."
    cleanup
    if [[ $sig == SIGTERM ]]; then
        exit 143
    fi
    exit 130
}

trap 'on_signal SIGTERM' TERM
trap 'on_signal SIGINT' INT
trap 'cleanup' EXIT

yaml_quote() {
    local s=$1
    s=${s//\\/\\\\}
    s=${s//\"/\\\"}
    printf '"%s"' "$s"
}

start_mysql() {
    local data_dir="$I3_SPEC_DATA_DIR/mysql"
    mkdir -p "$data_dir" /run/mysqld
    chown -R mysql:mysql "$data_dir" /run/mysqld

    if [[ ! -d "$data_dir/mysql" ]]; then
        log "initializing MariaDB data directory at $data_dir..."
        mariadb-install-db --user=mysql --datadir="$data_dir" --auth-root-authentication-method=normal >/tmp/i3-mariadb-init.log 2>&1 \
            || { cat /tmp/i3-mariadb-init.log >&2; fail "mariadb-install-db failed"; }
    fi

    # 压低单容器内存占用（InnoDB 缓冲池 32M、最大连接 32），适配多交付单元在 SIT 同机并存。
    su-exec mysql mariadbd \
        --datadir="$data_dir" \
        --socket=/run/mysqld/mysqld.sock \
        --pid-file=/run/mysqld/mysqld.pid \
        --bind-address=127.0.0.1 \
        --port=3306 \
        --skip-networking=0 \
        --innodb-buffer-pool-size=32M \
        --max-connections=32 \
        --character-set-server=utf8mb4 \
        --collation-server=utf8mb4_unicode_ci \
        >/tmp/i3-mariadb.log 2>&1 &
    DB_PID=$!

    local i
    for ((i = 0; i < 60; i++)); do
        if ! kill -0 "$DB_PID" 2>/dev/null; then
            cat /tmp/i3-mariadb.log >&2 || true
            fail "mariadbd exited unexpectedly during startup"
        fi
        if mariadb-admin --socket=/run/mysqld/mysqld.sock ping --silent >/dev/null 2>&1; then
            break
        fi
        sleep 0.5
    done
    mariadb-admin --socket=/run/mysqld/mysqld.sock ping --silent >/dev/null 2>&1 \
        || { cat /tmp/i3-mariadb.log >&2 || true; fail "timed out waiting for MariaDB"; }

    mariadb --socket=/run/mysqld/mysqld.sock -u root <<SQL
CREATE DATABASE IF NOT EXISTS \`${I3_DB_NAME}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS '${I3_DB_USER}'@'127.0.0.1' IDENTIFIED BY '${I3_DB_PASS}';
CREATE USER IF NOT EXISTS '${I3_DB_USER}'@'localhost' IDENTIFIED BY '${I3_DB_PASS}';
ALTER USER '${I3_DB_USER}'@'127.0.0.1' IDENTIFIED BY '${I3_DB_PASS}';
ALTER USER '${I3_DB_USER}'@'localhost' IDENTIFIED BY '${I3_DB_PASS}';
GRANT ALL PRIVILEGES ON \`${I3_DB_NAME}\`.* TO '${I3_DB_USER}'@'127.0.0.1';
GRANT ALL PRIVILEGES ON \`${I3_DB_NAME}\`.* TO '${I3_DB_USER}'@'localhost';
FLUSH PRIVILEGES;
SQL
    log "MariaDB ready on 127.0.0.1:3306 (db=${I3_DB_NAME}, user=${I3_DB_USER})"
}

start_postgres() {
    local data_dir="$I3_SPEC_DATA_DIR/postgres"
    mkdir -p "$data_dir" /run/postgresql
    chown -R postgres:postgres "$data_dir" /run/postgresql
    chmod 0700 "$data_dir"

    if [[ ! -f "$data_dir/PG_VERSION" ]]; then
        log "initializing PostgreSQL data directory at $data_dir..."
        su-exec postgres initdb -D "$data_dir" --username=postgres --encoding=UTF8 --auth=trust >/tmp/i3-pg-init.log 2>&1 \
            || { cat /tmp/i3-pg-init.log >&2; fail "postgres initdb failed"; }
    fi

    su-exec postgres postgres \
        -D "$data_dir" \
        -h 127.0.0.1 \
        -p 5432 \
        -k /run/postgresql \
        -c shared_buffers=16MB \
        -c max_connections=32 \
        >/tmp/i3-postgres.log 2>&1 &
    DB_PID=$!

    local i
    for ((i = 0; i < 60; i++)); do
        if ! kill -0 "$DB_PID" 2>/dev/null; then
            cat /tmp/i3-postgres.log >&2 || true
            fail "postgres exited unexpectedly during startup"
        fi
        if su-exec postgres pg_isready -h 127.0.0.1 -p 5432 -U postgres >/dev/null 2>&1; then
            break
        fi
        sleep 0.5
    done
    su-exec postgres pg_isready -h 127.0.0.1 -p 5432 -U postgres >/dev/null 2>&1 \
        || { cat /tmp/i3-postgres.log >&2 || true; fail "timed out waiting for PostgreSQL"; }

    su-exec postgres psql -h /run/postgresql -U postgres -v ON_ERROR_STOP=1 -c "ALTER USER postgres WITH PASSWORD '${I3_DB_PASS}';" >/dev/null
    if [[ $(su-exec postgres psql -h /run/postgresql -U postgres -tAc "SELECT 1 FROM pg_database WHERE datname='${I3_DB_NAME}'") != "1" ]]; then
        su-exec postgres psql -h /run/postgresql -U postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE \"${I3_DB_NAME}\";" >/dev/null
    fi
    log "PostgreSQL ready on 127.0.0.1:5432 (db=${I3_DB_NAME}, user=postgres)"
}

start_redis() {
    local data_dir="$I3_SPEC_DATA_DIR/redis"
    mkdir -p "$data_dir"
    chown -R redis:redis "$data_dir"

    su-exec redis redis-server \
        --dir "$data_dir" \
        --appendonly yes \
        --bind 127.0.0.1 \
        --port 6379 \
        --save 60 1 \
        --protected-mode yes \
        >/tmp/i3-redis.log 2>&1 &
    DB_PID=$!

    local i
    for ((i = 0; i < 40; i++)); do
        if ! kill -0 "$DB_PID" 2>/dev/null; then
            cat /tmp/i3-redis.log >&2 || true
            fail "redis-server exited unexpectedly during startup"
        fi
        if [[ $(redis-cli -h 127.0.0.1 -p 6379 ping 2>/dev/null || true) == "PONG" ]]; then
            break
        fi
        sleep 0.25
    done
    [[ $(redis-cli -h 127.0.0.1 -p 6379 ping 2>/dev/null || true) == "PONG" ]] \
        || { cat /tmp/i3-redis.log >&2 || true; fail "timed out waiting for Redis"; }
    log "Redis ready on 127.0.0.1:6379"
}

render_statestore_component() {
    local comp_file="/run/dapr/components/statestore.yaml"
    rm -f "$comp_file"

    case "$I3_DATA_STORE" in
        mysql)
            # Dapr state.mysql v1 使用无库名的基础连接串 + schemaName 元数据，自动在目标库内创建 state 表。
            local dsn=${I3_DATA_EXTERNAL_DSN:-"${I3_DB_USER}:${I3_DB_PASS}@tcp(127.0.0.1:3306)/?allowNativePasswords=true&parseTime=true"}
            cat > "$comp_file" <<EOF
apiVersion: dapr.io/v1alpha1
kind: Component
metadata:
  name: ${DAPR_STATE_STORE}
spec:
  type: state.mysql
  version: v1
  metadata:
    - name: connectionString
      value: $(yaml_quote "$dsn")
    - name: schemaName
      value: $(yaml_quote "$I3_DB_NAME")
    - name: tableName
      value: "state"
EOF
            ;;
        postgres)
            local dsn=${I3_DATA_EXTERNAL_DSN:-"host=127.0.0.1 port=5432 user=postgres password=${I3_DB_PASS} dbname=${I3_DB_NAME} sslmode=disable"}
            cat > "$comp_file" <<EOF
apiVersion: dapr.io/v1alpha1
kind: Component
metadata:
  name: ${DAPR_STATE_STORE}
spec:
  type: state.postgresql
  version: v2
  metadata:
    - name: connectionString
      value: $(yaml_quote "$dsn")
EOF
            ;;
        redis)
            local host=${I3_DATA_EXTERNAL_DSN:-"127.0.0.1:6379"}
            cat > "$comp_file" <<EOF
apiVersion: dapr.io/v1alpha1
kind: Component
metadata:
  name: ${DAPR_STATE_STORE}
spec:
  type: state.redis
  version: v1
  metadata:
    - name: redisHost
      value: $(yaml_quote "$host")
    - name: redisPassword
      value: ""
EOF
            ;;
        sqlite)
            local db_path=${I3_DATA_EXTERNAL_DSN:-"${I3_SPEC_DATA_DIR}/sqlite/state.db"}
            mkdir -p "$(dirname "$db_path")"
            cat > "$comp_file" <<EOF
apiVersion: dapr.io/v1alpha1
kind: Component
metadata:
  name: ${DAPR_STATE_STORE}
spec:
  type: state.sqlite
  version: v1
  metadata:
    - name: connectionString
      value: $(yaml_quote "$db_path")
EOF
            ;;
        none)
            return 0
            ;;
    esac
}

start_daprd() {
    # 业务单元仅需 Dapr State Store HTTP API，不依赖外部 placement/scheduler，保持单容器自闭环。
    /usr/local/bin/daprd \
        --app-id "$I3_UNIT_ID" \
        --app-port "$CONTAINER_PORT" \
        --dapr-http-port "$DAPR_HTTP_PORT" \
        --dapr-grpc-port "$DAPR_GRPC_PORT" \
        --resources-path /run/dapr/components \
        --placement-host-address "" \
        --scheduler-host-address "" \
        --log-level "$DAPR_LOG_LEVEL" \
        >/tmp/i3-daprd.log 2>&1 &
    DAPR_PID=$!

    local i code
    for ((i = 0; i < 60; i++)); do
        if ! kill -0 "$DAPR_PID" 2>/dev/null; then
            cat /tmp/i3-daprd.log >&2 || true
            fail "daprd exited unexpectedly during startup"
        fi
        code=$(curl -sS --noproxy '*' --max-time 2 -o /dev/null -w '%{http_code}' "http://127.0.0.1:${DAPR_HTTP_PORT}/v1.0/healthz/outbound" 2>/dev/null || true)
        if [[ $code == "200" || $code == "204" ]]; then
            log "daprd ready on http://127.0.0.1:${DAPR_HTTP_PORT} (store=${DAPR_STATE_STORE}, backend=${I3_DATA_STORE})"
            return 0
        fi
        sleep 0.5
    done
    cat /tmp/i3-daprd.log >&2 || true
    fail "timed out waiting for daprd outbound healthz"
}

if [[ $I3_DATA_STORE != "none" ]]; then
    if [[ -z $I3_DATA_EXTERNAL_DSN ]]; then
        case "$I3_DATA_STORE" in
            mysql)    start_mysql ;;
            postgres) start_postgres ;;
            redis)    start_redis ;;
            sqlite)   mkdir -p "$I3_SPEC_DATA_DIR/sqlite" ;;
        esac
    else
        log "using external DSN for $I3_DATA_STORE (skipping embedded DB)"
    fi

    if [[ $I3_DAPR_ENABLED == "true" ]]; then
        render_statestore_component
        start_daprd
    fi
fi

export I3_DATA_STORE
export I3_DAPR_ENABLED
export DAPR_HTTP_PORT
export DAPR_HTTP_ENDPOINT="http://127.0.0.1:${DAPR_HTTP_PORT}"
export DAPR_STATE_STORE

if [[ $# -eq 0 ]]; then
    fail "missing business command to execute"
fi

# 后台运行业务进程并以 wait 守候，确保 PID 1 bash 收到 SIGTERM 时立即进入优雅停机流程。
"$@" &
APP_PID=$!

set +e
wait "$APP_PID"
app_status=$?
set -e
APP_PID=""
exit "$app_status"
