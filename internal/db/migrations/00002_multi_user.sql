-- +goose Up
CREATE TABLE user_tokens (
    token_hash BLOB PRIMARY KEY, -- 邀请和重置链接里的令牌，只存 SHA-256
    kind TEXT NOT NULL CHECK (kind IN ('invite', 'reset')),
    user_id INTEGER REFERENCES users(id) ON DELETE CASCADE, -- 重置密码时是谁
    email TEXT NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT '' ,
    created_by INTEGER,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    used_at INTEGER
);
CREATE TABLE api_tokens (
    token_hash BLOB PRIMARY KEY,
    user_id INTEGER NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    last_used_at INTEGER
);
CREATE TABLE mailboxes (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    assigned INTEGER NOT NULL DEFAULT 0, -- 1 = 管理员分配的，本人能用但不能改
    from_email TEXT NOT NULL DEFAULT '',
    sender_name TEXT NOT NULL DEFAULT '',
    signature TEXT NOT NULL DEFAULT '',
    smtp_host TEXT NOT NULL DEFAULT '',
    smtp_port INTEGER NOT NULL DEFAULT 587,
    smtp_user TEXT NOT NULL DEFAULT '',
    smtp_pass TEXT NOT NULL DEFAULT '', -- 加密
    smtp_security TEXT NOT NULL DEFAULT 'starttls',
    smtp_auth TEXT NOT NULL DEFAULT 'auto',
    imap_host TEXT NOT NULL DEFAULT '',
    imap_port INTEGER NOT NULL DEFAULT 993,
    imap_user TEXT NOT NULL DEFAULT '',
    imap_pass TEXT NOT NULL DEFAULT '', -- 加密；空 = 和发信密码一样
    save_to_sent INTEGER NOT NULL DEFAULT 0,
    poll_validity INTEGER NOT NULL DEFAULT 0, -- 收信进度
    poll_uid INTEGER NOT NULL DEFAULT 0,
    poll_error TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE oauth_providers (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    key TEXT NOT NULL UNIQUE, -- 出现在回调地址里
    name TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('oidc', 'oauth2')),
    issuer TEXT NOT NULL DEFAULT '',
    client_id TEXT NOT NULL,
    client_secret TEXT NOT NULL DEFAULT '', -- 加密
    scopes TEXT NOT NULL DEFAULT '',
    auth_url TEXT NOT NULL DEFAULT '',
    token_url TEXT NOT NULL DEFAULT '',
    userinfo_url TEXT NOT NULL DEFAULT '',
    subject_field TEXT NOT NULL DEFAULT 'sub',
    email_field TEXT NOT NULL DEFAULT 'email',
    name_field TEXT NOT NULL DEFAULT 'name',
    enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE oauth_identities (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    provider_id INTEGER NOT NULL REFERENCES oauth_providers(id) ON DELETE CASCADE,
    subject TEXT NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email TEXT NOT NULL DEFAULT '', -- 只用来显示，不用来认人
    created_at INTEGER NOT NULL,
    last_used_at INTEGER,
    UNIQUE (provider_id, subject)
);
CREATE TABLE webauthn_credentials (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    credential_id BLOB NOT NULL UNIQUE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    data TEXT NOT NULL, -- 公钥、计数、备份标志，JSON
    rp_id TEXT NOT NULL,
    disabled INTEGER NOT NULL DEFAULT 0, -- 1 = 计数倒退，怀疑被复制
    created_at INTEGER NOT NULL,
    last_used_at INTEGER
);
CREATE TABLE auth_flows (
    id_hash BLOB PRIMARY KEY, -- 浏览器 Cookie 或 state 的 SHA-256
    kind TEXT NOT NULL,
    browser_hash BLOB NOT NULL,
    user_id INTEGER,
    data TEXT NOT NULL,
    expires_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS call_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id INTEGER NOT NULL DEFAULT 0,
    contact_id INTEGER NOT NULL DEFAULT 0,
    label TEXT NOT NULL DEFAULT '',
    number TEXT NOT NULL DEFAULT '',
    hideck_call_id TEXT NOT NULL DEFAULT '',
    device_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'calling',
    end_reason TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL DEFAULT '',
    answered_at TEXT NOT NULL DEFAULT '',
    ended_at TEXT NOT NULL DEFAULT '',
    duration_seconds INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS email_templates (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    subject TEXT NOT NULL DEFAULT '',
    html TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT ''
);
ALTER TABLE call_logs ADD COLUMN owner_user_id INTEGER;
ALTER TABLE email_templates ADD COLUMN owner_user_id INTEGER;
ALTER TABLE inbound_replies ADD COLUMN mailbox_user_id INTEGER; -- 哪个人的邮箱收到的，正文只有他能看

-- 已经有管理员的库，把没有归属的数据补给第一个管理员。
UPDATE accounts SET owner_user_id = (SELECT MIN(id) FROM users) WHERE owner_user_id IS NULL;
UPDATE campaigns SET owner_user_id = (SELECT MIN(id) FROM users) WHERE owner_user_id IS NULL;
UPDATE discovery_jobs SET owner_user_id = (SELECT MIN(id) FROM users) WHERE owner_user_id IS NULL;
UPDATE call_logs SET owner_user_id = (SELECT MIN(id) FROM users) WHERE owner_user_id IS NULL;
UPDATE email_templates SET owner_user_id = (SELECT MIN(id) FROM users) WHERE owner_user_id IS NULL;
UPDATE inbound_replies SET mailbox_user_id = (SELECT MIN(id) FROM users) WHERE mailbox_user_id IS NULL;
-- 旧的 MCP 令牌不属于任何人，作废，重新生成。
DELETE FROM app_settings WHERE key = 'mcp_token_sha256';
