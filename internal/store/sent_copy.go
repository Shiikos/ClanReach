package store

import "clanreach/internal/models"

// SetRecipientSentCopy 记下实际发出去的主题和正文（已经换好名字、开头、签名，不含追踪链接）。
func (s *Store) SetRecipientSentCopy(recipientID int64, subject, html string) error {
	_, err := s.db.Exec(`UPDATE recipients SET sent_subject = ?, sent_html = ? WHERE id = ?`, subject, html, recipientID)
	return err
}

// RecipientSentCopy 返回实际发出去的主题和正文；以前发的没存，返回空。
func (s *Store) RecipientSentCopy(recipientID int64) (subject, html string) {
	_ = s.db.QueryRow(`SELECT COALESCE(sent_subject, ''), COALESCE(sent_html, '') FROM recipients WHERE id = ?`, recipientID).Scan(&subject, &html)
	return subject, html
}

// GetRecipientByID 按 id 取一位收件人。
func (s *Store) GetRecipientByID(id int64) (*models.Recipient, error) {
	row := s.db.QueryRow(`SELECT `+recipientSelectCols+` FROM recipients WHERE id = ?`, id)
	r, err := scanRecipientFields(row)
	if err != nil {
		return nil, err
	}
	return &r, nil
}
