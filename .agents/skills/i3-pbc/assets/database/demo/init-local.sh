#!/bin/bash
# 仅由本地隔离的 @@dbVendor@@ 首次启动执行。
set -eu
[[ "$PBC_DATA_MODE" == demo || "$PBC_DATA_MODE" == fixtures ]] || exit 1
[[ "$PBC_SEED_PASSWORD" =~ ^[0-9a-f]{40}$ ]] || exit 1
@@postgresql@@
psql -v ON_ERROR_STOP=1 -U pbc -d pbc <<SQL
CREATE ROLE pbc_seed LOGIN PASSWORD '$PBC_SEED_PASSWORD';
CREATE SCHEMA local_guard;
CREATE TABLE local_guard.environment (kind VARCHAR(16) PRIMARY KEY);
INSERT INTO local_guard.environment VALUES ('$PBC_DATA_MODE');
GRANT USAGE ON SCHEMA local_guard TO pbc_seed;
GRANT SELECT ON local_guard.environment TO pbc_seed;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT INSERT ON TABLES TO pbc_seed;
SQL
@@enddb@@
@@mysql@@
MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql --protocol=socket -uroot <<SQL
CREATE USER 'pbc_seed'@'localhost' IDENTIFIED BY '$PBC_SEED_PASSWORD';
GRANT INSERT ON pbc.* TO 'pbc_seed'@'localhost';
CREATE DATABASE local_guard;
CREATE TABLE local_guard.environment (kind VARCHAR(16) PRIMARY KEY);
INSERT INTO local_guard.environment VALUES ('$PBC_DATA_MODE');
GRANT SELECT ON local_guard.environment TO 'pbc_seed'@'localhost';
SQL
@@enddb@@
