-- +goose Up
-- 时间一律存 Unix 秒。
CREATE TABLE roles (
    name TEXT PRIMARY KEY,
    label TEXT NOT NULL,
    is_system INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE role_permissions (
    role TEXT NOT NULL REFERENCES roles(name) ON DELETE CASCADE,
    permission TEXT NOT NULL,
    PRIMARY KEY (role, permission)
);
INSERT INTO roles (name, label, is_system) VALUES ('admin', '管理员', 1), ('member', '成员', 1);
INSERT INTO role_permissions (role, permission) VALUES
    ('admin', 'crm.use'), ('admin', 'outreach.use'), ('admin', 'self.manage'),
    ('admin', 'data.admin'), ('admin', 'settings.manage'), ('admin', 'users.manage'),
    ('member', 'crm.use'), ('member', 'outreach.use'), ('member', 'self.manage');

CREATE TABLE users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    email TEXT NOT NULL UNIQUE, -- 已规范化：小写、去空格
    name TEXT NOT NULL,
    role TEXT NOT NULL REFERENCES roles(name),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    webauthn_handle BLOB NOT NULL UNIQUE,
    created_at INTEGER NOT NULL,
    last_login_at INTEGER
);
CREATE TABLE password_credentials (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    hash TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE TABLE sessions (
    token_hash BLOB PRIMARY KEY, -- 令牌的 SHA-256，令牌本身不落库
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    method TEXT NOT NULL,
    ip TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    verified_at INTEGER NOT NULL, -- 上次验证身份的时间，敏感操作要看它
    revoked_at INTEGER,
    revoke_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_sessions_user ON sessions(user_id);
CREATE TABLE login_throttles (
    account_hash TEXT PRIMARY KEY,
    failures INTEGER NOT NULL,
    last_failed_at INTEGER NOT NULL,
    next_allowed_at INTEGER NOT NULL
);
CREATE TABLE auth_audit_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    at INTEGER NOT NULL,
    event TEXT NOT NULL,
    actor_user_id INTEGER,
    target_user_id INTEGER,
    ip TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_auth_audit_at ON auth_audit_logs(at);

ALTER TABLE accounts ADD COLUMN owner_user_id INTEGER;
ALTER TABLE campaigns ADD COLUMN owner_user_id INTEGER;
ALTER TABLE discovery_jobs ADD COLUMN owner_user_id INTEGER;
