CREATE TABLE IF NOT EXISTS story_principal (
  login_name VARCHAR(64) PRIMARY KEY,
  password_hash VARCHAR(160) NOT NULL,
  role_code VARCHAR(64) NOT NULL,
  scope_key VARCHAR(255) NOT NULL
);
