-- +goose Up
-- 我们发出的每一封信：第一封（first）、跟进信（followup）、在系统里回的信（reply）。
-- 退信通知和客户回信都靠 Message-ID 找回是哪一封。message_id 是小写、带尖括号的。
CREATE TABLE IF NOT EXISTS sent_messages (
    message_id TEXT PRIMARY KEY,
    recipient_id INTEGER NOT NULL REFERENCES recipients(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    to_addr TEXT NOT NULL,           -- 实际发给的人，寄出后不再变
    cc TEXT NOT NULL DEFAULT '',     -- 逗号分隔
    user_id INTEGER,                 -- 从谁的邮箱发的
    sent_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sent_messages_recipient ON sent_messages(recipient_id);
CREATE INDEX IF NOT EXISTS idx_sent_messages_to ON sent_messages(to_addr);

-- 事后寄回来的退信说的是哪个地址。recipients 那一行的邮箱可能是抄送人，信其实发给了别人，
-- 所以地址要单独记。
CREATE TABLE IF NOT EXISTS bounced_addresses (
    email TEXT PRIMARY KEY,
    recipient_id INTEGER,            -- 退回来的是哪一行的信
    reason TEXT NOT NULL DEFAULT '',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- 升级前发的信：以前存过 Message-ID 的补进来。收件人按退订链接里记的算，它寄出后不变。
INSERT OR IGNORE INTO sent_messages (message_id, recipient_id, kind, to_addr, cc, user_id, sent_at)
SELECT LOWER(TRIM(r.message_id)), r.id, 'first',
       COALESCE((SELECT u.email FROM unsubscribe_links u WHERE u.recipient_id = r.id ORDER BY u.created_at DESC, u.rowid DESC LIMIT 1),
                LOWER(TRIM(COALESCE(NULLIF(r.to_addr, ''), r.email)))),
       REPLACE(LOWER(COALESCE(r.cc, '')), ' ', ''), c.owner_user_id, r.sent_at
FROM recipients r JOIN campaigns c ON c.id = r.campaign_id
WHERE TRIM(COALESCE(r.message_id, '')) <> '' AND r.sent_at IS NOT NULL;

INSERT OR IGNORE INTO sent_messages (message_id, recipient_id, kind, to_addr, user_id, sent_at)
SELECT LOWER(TRIM(a.message_id)), ir.recipient_id, 'reply', LOWER(TRIM(ir.contact_email)), ir.mailbox_user_id, a.sent_at
FROM inbound_answers a JOIN inbound_replies ir ON ir.id = a.inbound_reply_id JOIN recipients r ON r.id = ir.recipient_id
WHERE TRIM(COALESCE(a.message_id, '')) <> '' AND a.sent_at IS NOT NULL;

-- inbound_replies 的附加信息，用 source_id 对上；升级前的回信没有。
CREATE TABLE IF NOT EXISTS inbound_reply_info (
    source_id INTEGER PRIMARY KEY,
    as_email TEXT NOT NULL DEFAULT '', -- 客户用另一个邮箱或同事回信时，我们原来发给的那个人，这封信算他那家店的
    in_junk INTEGER NOT NULL DEFAULT 0,
    mail_id TEXT NOT NULL DEFAULT ''   -- 来信自己的 Message-ID
);

-- 只有公司域名一样、对话对不上的来信，等用户确认。确认或否认以后正文清空。
CREATE TABLE IF NOT EXISTS possible_replies (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    source_id INTEGER NOT NULL UNIQUE,
    user_id INTEGER,                 -- 谁的邮箱收到的，只有他能看
    recipient_id INTEGER NOT NULL,
    campaign_id INTEGER NOT NULL,
    as_email TEXT NOT NULL,          -- 我们发过信的那个人
    from_email TEXT NOT NULL,
    from_name TEXT NOT NULL DEFAULT '',
    subject TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    mail_id TEXT NOT NULL DEFAULT '',
    received_at DATETIME NOT NULL,
    status TEXT NOT NULL DEFAULT 'new', -- new、confirmed、dismissed
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_possible_replies_user ON possible_replies(user_id, status);

-- 收件箱以外的文件夹（现在只有垃圾箱）的收信进度。收件箱的还在 mailboxes.poll_* 里。
CREATE TABLE IF NOT EXISTS mail_folders (
    user_id INTEGER NOT NULL,
    account_key TEXT NOT NULL,       -- 收信服务器|账号，换了账号就从头算
    folder TEXT NOT NULL,
    validity INTEGER NOT NULL DEFAULT 0,
    last_uid INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (user_id, account_key, folder)
);

-- 附件。文件在数据库旁边的 attachments 文件夹里，stored 是自己生成的存盘名，name 只用来显示。
CREATE TABLE IF NOT EXISTS attachments (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    stored TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    size INTEGER NOT NULL DEFAULT 0,
    sha256 TEXT NOT NULL DEFAULT '',
    user_id INTEGER,                      -- 谁传的，或谁的邮箱收到的
    state TEXT NOT NULL DEFAULT 'writing', -- writing 正在存、ready 能用、deleting 正在删
    used INTEGER NOT NULL DEFAULT 0,      -- 用过一次；用过又没人用了就可以删
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- 谁在用这个附件：一轮信，或者我们在系统里回的一封信。轮次删掉时跟着没了。
CREATE TABLE IF NOT EXISTS attachment_links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    attachment_id INTEGER NOT NULL REFERENCES attachments(id),
    campaign_id INTEGER REFERENCES campaigns(id) ON DELETE CASCADE,
    answer_id INTEGER REFERENCES inbound_answers(id) ON DELETE CASCADE,
    UNIQUE (attachment_id, campaign_id),
    UNIQUE (attachment_id, answer_id)
);
CREATE INDEX IF NOT EXISTS idx_attachment_links_campaign ON attachment_links(campaign_id);
CREATE INDEX IF NOT EXISTS idx_attachment_links_answer ON attachment_links(answer_id);

-- 收到的信里的附件。没存下来的 attachment_id 是空的，note 写明原因。
CREATE TABLE IF NOT EXISTS inbound_attachments (
    source_id INTEGER NOT NULL,           -- 对上 inbound_replies 或 possible_replies
    idx INTEGER NOT NULL,
    name TEXT NOT NULL,
    size INTEGER NOT NULL DEFAULT 0,      -- 0 = 不知道
    note TEXT NOT NULL DEFAULT '',
    attachment_id INTEGER REFERENCES attachments(id),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (source_id, idx)
);
CREATE INDEX IF NOT EXISTS idx_inbound_attachments_file ON inbound_attachments(attachment_id);
