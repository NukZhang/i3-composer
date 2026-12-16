-- 旧行的原始创建时间未知，保留 NULL。新行由写入仓储记录时间。
ALTER TABLE @@table@@ ADD COLUMN created_at TIMESTAMP NULL;
