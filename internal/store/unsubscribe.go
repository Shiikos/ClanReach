package store

import (
	"database/sql"

	"clanreach/internal/db"
)

// UnsubscribeCode 返回这一行收件人发给 email 的信用的退订码；同一个地址一直用同一个，没有就存下 newCode。
func (s *Store) UnsubscribeCode(recipientID int64, email, newCode string) (string, error) {
	var code string
	err := s.db.QueryRow(`SELECT code FROM unsubscribe_links WHERE recipient_id = ? AND email = ? AND code <> '' LIMIT 1`, recipientID, normEmail(email)).Scan(&code)
	if err != sql.ErrNoRows {
		return code, err
	}
	_, err = s.db.Exec(`INSERT INTO unsubscribe_links (recipient_id, code, email) VALUES (?, ?, ?)`, recipientID, newCode, normEmail(email))
	return newCode, err
}

// UnsubscribeEmail 返回退订链接对应的收件地址。code 为空（升级前寄出的旧信）或找不到时，按旧链接认定。
func (s *Store) UnsubscribeEmail(recipientID int64, code string) (string, error) {
	const q = `SELECT email FROM unsubscribe_links WHERE recipient_id = ? AND code = ?`
	var email string
	if err := s.db.QueryRow(q, recipientID, code).Scan(&email); err != sql.ErrNoRows {
		return email, err
	}
	if err := db.FillOldUnsubscribeLink(s.db, recipientID); err != nil {
		return "", err
	}
	err := s.db.QueryRow(q, recipientID, "").Scan(&email)
	return email, err
}

// DoNotContactTargets 是 email 退订时要停发的邮箱：它自己，加上这位联系人现在的邮箱（改过邮箱时）。
func (s *Store) DoNotContactTargets(email string) ([]string, error) {
	out := []string{normEmail(email)}
	current, changed, err := s.currentEmail(email)
	if changed && normEmail(current) != out[0] {
		out = append(out, normEmail(current))
	}
	return out, err
}
