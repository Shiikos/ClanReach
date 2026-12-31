-- +goose Up
-- 给一家店设的提醒。日期和时间存的是系统时区里的「哪天几点」，不存时刻：
-- 换了时区，「3 月 5 日」还是 3 月 5 日。created_at、done_at 是 Unix 秒。
CREATE TABLE IF NOT EXISTS reminders (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    user_id INTEGER REFERENCES users(id) ON DELETE SET NULL, -- 归谁做
    created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
    due_date TEXT NOT NULL,            -- 2006-01-02
    due_time TEXT NOT NULL DEFAULT '', -- 15:04，空的是没写几点
    note TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    done_at INTEGER,
    done_by INTEGER REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS idx_reminders_account ON reminders(account_id);
CREATE INDEX IF NOT EXISTS idx_reminders_open ON reminders(user_id, due_date) WHERE done_at IS NULL;

-- 每次把回信转给销售的记录。发之前先占位（sending），发完改成 sent / failed / unknown；
-- 重启时还停在 sending 的算 unknown：可能已经发出，不自动重发。时间是 Unix 秒。
CREATE TABLE IF NOT EXISTS inbound_forwards (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    inbound_reply_id INTEGER NOT NULL REFERENCES inbound_replies(id) ON DELETE CASCADE,
    user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    to_email TEXT NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    token TEXT NOT NULL UNIQUE, -- 页面上点一次一个，同一次点击重复提交只发一封
    status TEXT NOT NULL CHECK (status IN ('sending', 'sent', 'failed', 'unknown')),
    message_id TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_inbound_forwards_reply ON inbound_forwards(inbound_reply_id);
