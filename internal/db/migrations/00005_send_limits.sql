-- +goose Up
-- 都用单独的新表，不改旧表：旧版本不认识它们，退回去也不受影响。

-- 每个人给自己发信邮箱设的每天上限。没有这一行 = 没设过，0 = 选了不限制，两种都不限制。
CREATE TABLE IF NOT EXISTS mailbox_limits (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    daily_limit INTEGER NOT NULL DEFAULT 0,
    warmup_since INTEGER NOT NULL DEFAULT 0 -- 什么时候打开的预热，Unix 秒；0 = 没开
);
-- 因为到了每天上限停下的轮次，什么时候接着发。和 campaigns.scheduled_at 一样才表示现在是停着的。
CREATE TABLE IF NOT EXISTS campaign_limit_holds (
    campaign_id INTEGER PRIMARY KEY REFERENCES campaigns(id) ON DELETE CASCADE,
    resume_at DATETIME NOT NULL
);
-- 自动跟进最近一次因为到上限停下的时间，Unix 秒。
CREATE TABLE IF NOT EXISTS followup_limit_holds (
    followup_id INTEGER PRIMARY KEY REFERENCES campaign_followups(id) ON DELETE CASCADE,
    held_at INTEGER NOT NULL
);
-- A/B 测试怎么定下来的：won = 比出来了，no_diff = 没比出明显差别，manual = 用户自己选的。没有这一行 = 还没定，或旧规则定的。
CREATE TABLE IF NOT EXISTS ab_outcomes (
    campaign_id INTEGER PRIMARY KEY REFERENCES campaigns(id) ON DELETE CASCADE,
    outcome TEXT NOT NULL
);

-- 每个邮箱发出的每封信记一行，用来数今天发了几封。发信前先记上，确定没发出去再删掉。
-- 按邮箱地址记：几个人用同一个邮箱时合在一起数；轮次删了，这里也不变。
CREATE TABLE IF NOT EXISTS mailbox_sends (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    address TEXT NOT NULL, -- 小写
    kind TEXT NOT NULL, -- outreach = 开发信和跟进，reply = 回复客户，test = 测试信
    at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mailbox_sends_address_at ON mailbox_sends(address, at);

-- 升级当天已经发过的也要算进今天。多取一天，免得时区不同漏掉。
INSERT INTO mailbox_sends (address, kind, at)
SELECT LOWER(TRIM(m.from_email)), 'outreach', CAST(strftime('%s', x.sent_at) AS INTEGER)
FROM (
    SELECT campaign_id, sent_at FROM recipients WHERE sent_at IS NOT NULL
    UNION ALL
    SELECT f.campaign_id, l.sent_at FROM followup_logs l JOIN campaign_followups f ON f.id = l.followup_id
    WHERE COALESCE(l.status, 'sent') IN ('sent', 'unknown')
) x
JOIN campaigns c ON c.id = x.campaign_id
JOIN mailboxes m ON m.user_id = c.owner_user_id
WHERE m.from_email <> '' AND strftime('%s', x.sent_at) IS NOT NULL
  AND CAST(strftime('%s', x.sent_at) AS INTEGER) >= CAST(strftime('%s', 'now') AS INTEGER) - 2 * 86400
  AND NOT EXISTS (SELECT 1 FROM mailbox_sends);

-- 全新安装时，第一次填好的邮箱默认每天最多 100 封，在「我的邮箱」里能改。升级来的库没有这一项，保持不限制。
INSERT INTO app_settings (key, value)
SELECT 'new_mailbox_daily_limit', '100'
WHERE NOT EXISTS (SELECT 1 FROM app_settings) AND NOT EXISTS (SELECT 1 FROM users)
  AND NOT EXISTS (SELECT 1 FROM campaigns) AND NOT EXISTS (SELECT 1 FROM accounts);
