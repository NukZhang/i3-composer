-- 每个 PBC 使用独立 schema。仅首次初始化执行，存量库单独审核迁移。
CREATE TABLE pbc_principal (
  tenant_id VARCHAR(64) NOT NULL DEFAULT 'default',
  login_name VARCHAR(64) PRIMARY KEY,
  password_hash VARCHAR(160) NOT NULL,
  role_code VARCHAR(64) NOT NULL,
  scope_key VARCHAR(64) NOT NULL
);
CREATE TABLE @@table@@ (
  tenant_id VARCHAR(64) NOT NULL DEFAULT 'default',
  id VARCHAR(36) PRIMARY KEY,
  scope_key VARCHAR(64) NOT NULL,
  @@columns@@
);
CREATE INDEX idx_@@table@@_tenant_scope ON @@table@@ (tenant_id, scope_key);
@@write@@
CREATE TABLE pbc_outbox (
  tenant_id VARCHAR(64) NOT NULL DEFAULT 'default',
  event_id VARCHAR(36) PRIMARY KEY,
  entity_id VARCHAR(36) NOT NULL
);
@@end@@
