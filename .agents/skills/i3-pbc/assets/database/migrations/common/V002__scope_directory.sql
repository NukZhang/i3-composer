-- 缺少展示名称时按原始范围键显示，不改变可见性。
CREATE TABLE pbc_scope (
  scope_key VARBINARY(64) PRIMARY KEY,
  display_name VARCHAR(100) NOT NULL
);
CREATE INDEX idx_scope_id ON @@table@@ (scope_key, id);
