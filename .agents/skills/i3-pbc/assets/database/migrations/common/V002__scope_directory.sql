-- 缺少展示名称时按原始范围键显示，不改变可见性。
CREATE TABLE pbc_scope (
  tenant_id VARCHAR(64) NOT NULL DEFAULT 'default',
  scope_key VARCHAR(64) PRIMARY KEY,
  display_name VARCHAR(100) NOT NULL
);
CREATE INDEX idx_scope_id ON @@table@@ (scope_key, id);
