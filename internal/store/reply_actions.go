package store

import (
	"strings"
	"time"
)

// 永久不发名单：对方退订后，系统不再给这个邮箱发任何邮件（新活动和自动跟进都跳过）。

func normEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

// AddDoNotContact 把 email 加入永久不发名单；它是联系人改掉的旧邮箱时，他现在的邮箱也一起加。
func (s *Store) AddDoNotContact(email, reason string) error {
	targets, err := s.DoNotContactTargets(email)
	if err != nil {
		return err
	}
	for _, e := range targets {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO do_not_contact (email, reason) VALUES (?, ?)`, e, reason); err != nil {
			return err
		}
		// 退订的是 TO 的话，这家店由第一个抄送人补上；只去掉这一个人。
		if aid, _ := s.accountIDForEmail(e); aid > 0 {
			_ = s.NormalizeAccountRoles(aid)
		}
	}
	return nil
}

func (s *Store) IsDoNotContact(email string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM do_not_contact WHERE email = ?`, normEmail(email)).Scan(&n)
	return n > 0, err
}

func (s *Store) CountDoNotContact() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM do_not_contact`).Scan(&n)
	return n, err
}

// PostponeFollowups 对方外出时，把这个邮箱所有还没回复的收件人的自动跟进推迟到 until 之后。
func (s *Store) PostponeFollowups(email string, until time.Time) (int64, error) {
	res, err := s.db.Exec(`
		UPDATE recipients SET followup_not_before = ?
		WHERE LOWER(TRIM(email)) IN `+sameContactEmailsSQL+` AND status IN ('sent', 'read')`,
		formatDateTimeUTC(until), normEmail(email), normEmail(email))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// StopFollowupsForEmail 把这个邮箱已发出、还没回复的收件人标成已回复，自动跟进就不会再发。
// 用于退订和明确拒绝，不加意向分。
func (s *Store) StopFollowupsForEmail(email string, receivedAt time.Time) (int64, error) {
	res, err := s.db.Exec(`
		UPDATE recipients SET status = 'replied'
		WHERE (LOWER(TRIM(email)) IN `+sameStoreEmailsSQL+`
		       OR (',' || LOWER(COALESCE(cc, '')) || ',') LIKE '%,' || ? || ',%')
		  AND status IN ('sent', 'read')
		  AND sent_at IS NOT NULL AND sent_at <= ?`,
		normEmail(email), normEmail(email), normEmail(email), formatDateTimeUTC(receivedAt))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) SetInboundReplyCategory(id int64, category string) error {
	_, err := s.db.Exec(`UPDATE inbound_replies SET category = ? WHERE id = ? AND mailbox_user_id IS ?`, category, id, s.ownerArg())
	return err
}

func (s *Store) MarkInboundReplyReadBySource(sourceID int64) error {
	_, err := s.db.Exec(`UPDATE inbound_replies SET is_read = 1 WHERE source_id = ?`, sourceID)
	return err
}
