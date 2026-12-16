-- 一期每个项目只支持一轮审批。单号在调用外部系统前持久化，重试沿用。
CREATE TABLE project_approval (
  project_id VARCHAR(36) PRIMARY KEY,
  request_id VARCHAR(36) NOT NULL UNIQUE,
  decision VARCHAR(16) NOT NULL,
  FOREIGN KEY (project_id) REFERENCES biz_projects(id)
);
