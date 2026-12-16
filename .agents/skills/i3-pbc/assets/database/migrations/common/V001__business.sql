-- 每个 PBC 使用独立 schema。仅首次初始化执行，存量库单独审核迁移。
CREATE TABLE pbc_principal (
  login_name VARBINARY(64) PRIMARY KEY,
  password_hash VARCHAR(160) NOT NULL,
  role_code VARCHAR(64) NOT NULL,
  scope_key VARBINARY(64) NOT NULL
);
CREATE TABLE @@table@@ (
  id VARCHAR(36) PRIMARY KEY,
  scope_key VARBINARY(64) NOT NULL,
  @@columns@@
);
CREATE INDEX idx_scope ON @@table@@(scope_key);
@@write@@
CREATE TABLE pbc_outbox (
  event_id VARCHAR(36) PRIMARY KEY,
  entity_id VARCHAR(36) NOT NULL
);
@@end@@
