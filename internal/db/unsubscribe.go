package db

import "database/sql"

// 退订链接的表和认定规则在 migrations/00003_unsubscribe_links.sql，这里只做补填。

// fillMissedUnsubscribeLinks 每次启动时给寄出了却没有任何记录的行补上。升级时已经填过一次，
// 这里只管升级后退回旧版又发的信：等到有人点时再认，中间换过 TO 就可能认错。
func fillMissedUnsubscribeLinks(conn *sql.DB) error {
	_, err := conn.Exec(`INSERT OR IGNORE INTO unsubscribe_links (recipient_id, code, email)
		SELECT v.recipient_id, '', v.email FROM recipients r JOIN old_unsubscribe_targets v ON v.recipient_id = r.id
		WHERE r.sent_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM unsubscribe_links u WHERE u.recipient_id = r.id)`)
	return err
}

// FillOldUnsubscribeLink 有人点旧链接时，给这一行认定收件人；已经认定过的不变。
func FillOldUnsubscribeLink(conn *sql.DB, recipientID int64) error {
	_, err := conn.Exec(`INSERT OR IGNORE INTO unsubscribe_links (recipient_id, code, email)
		SELECT recipient_id, '', email FROM old_unsubscribe_targets WHERE recipient_id = ?`, recipientID)
	return err
}
