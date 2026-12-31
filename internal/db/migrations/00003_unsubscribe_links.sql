-- +goose Up
-- 每个退订链接对应的收件地址，寄出后不再变。
-- recipients.to_addr 不能用来认人：换了 TO 以后，已经寄出的行也会改成新的 TO。
-- code 是链接 /u/<token>?k=<code> 里的 k；空的是升级前寄出的旧链接 /u/<token>。
CREATE TABLE IF NOT EXISTS unsubscribe_links (
    recipient_id INTEGER NOT NULL REFERENCES recipients(id) ON DELETE CASCADE,
    code TEXT NOT NULL DEFAULT '',
    email TEXT NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (recipient_id, code)
);

-- 旧链接没有记录时，认定信当时发给了谁。规则只写在这里，升级、启动和点链接时都用它。
-- t 是记的 TO，cc 是当时的抄送，e 是名单里的邮箱：
--   没改投过，就是 e；
--   t 不在抄送里，e 当时是抄送（或关了抄送、被拒收），信是改投的，算 t；
--   t 自己就在抄送里，说明是后来才换成他的。e 不在抄送里就是 e；
--   否则看店里还有谁不在抄送里，只有一个就是他，认不出来就算 e。
DROP VIEW IF EXISTS old_unsubscribe_targets;
CREATE VIEW old_unsubscribe_targets AS
SELECT id AS recipient_id, CASE
    WHEN t = '' OR t = e THEN e
    WHEN instr(cc, ',' || t || ',') = 0 THEN CASE WHEN was_cc
        OR EXISTS (SELECT 1 FROM contacts c WHERE LOWER(TRIM(c.email)) = e AND c.cc_off = 1)
        OR EXISTS (SELECT 1 FROM do_not_contact d WHERE d.email = e AND d.reason LIKE '抄送时%')
        THEN t ELSE e END
    WHEN NOT was_cc THEN e
    ELSE COALESCE((
        SELECT MIN(LOWER(TRIM(o.email))) FROM contacts c JOIN contacts o ON o.account_id = c.account_id
        WHERE LOWER(TRIM(c.email)) = e AND COALESCE(o.role, '') <> '' AND COALESCE(o.cc_off, 0) = 0
          AND instr(cc, ',' || LOWER(TRIM(o.email)) || ',') = 0
        HAVING COUNT(*) = 1), e)
END AS email
FROM (
    SELECT id, e, t, cc, instr(cc, ',' || e || ',') > 0 OR EXISTS (
        SELECT 1 FROM contact_old_emails o JOIN contacts c ON c.id = o.contact_id
        WHERE o.email = e AND instr(cc, ',' || LOWER(TRIM(c.email)) || ',') > 0) AS was_cc
    FROM (
        SELECT id, LOWER(TRIM(email)) AS e, LOWER(TRIM(COALESCE(to_addr, ''))) AS t,
               ',' || REPLACE(LOWER(COALESCE(cc, '')), ' ', '') || ',' AS cc
        FROM recipients));

-- 升级前寄出的信先认定好，免得以后换了 TO 认错人。已有记录的不动。
INSERT INTO unsubscribe_links (recipient_id, code, email)
SELECT v.recipient_id, '', v.email FROM recipients r JOIN old_unsubscribe_targets v ON v.recipient_id = r.id
WHERE r.sent_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM unsubscribe_links u WHERE u.recipient_id = r.id);
