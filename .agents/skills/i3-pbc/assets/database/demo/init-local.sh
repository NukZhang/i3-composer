#!/bin/bash
# 仅由隔离的 MySQL 首次启动执行。独立凭据只允许本容器 socket 登录。
set -eu
[[ "$PBC_DATA_MODE" == demo || "$PBC_DATA_MODE" == fixtures ]] || exit 1
[[ "$PBC_SEED_PASSWORD" =~ ^[0-9a-f]{40}$ ]] || exit 1
MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql --protocol=socket -uroot <<SQL
CREATE USER 'pbc_seed'@'localhost' IDENTIFIED BY '$PBC_SEED_PASSWORD';
GRANT INSERT ON pbc.* TO 'pbc_seed'@'localhost';
CREATE DATABASE local_guard;
CREATE TABLE local_guard.environment (kind VARCHAR(16) PRIMARY KEY);
INSERT INTO local_guard.environment VALUES ('$PBC_DATA_MODE');
GRANT SELECT ON local_guard.environment TO 'pbc_seed'@'localhost';
SQL
