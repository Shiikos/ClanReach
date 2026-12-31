package store

import (
	"strings"
	"time"
)

// EmailTemplate 是存下来的信：展会邀请、新品、节日备货这类，下次直接选。
type EmailTemplate struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Subject   string `json:"subject"`
	HTML      string `json:"html"`
	CreatedAt string `json:"created_at"`
}

func (s *Store) ensureTemplates() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS email_templates (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		subject TEXT NOT NULL DEFAULT '',
		html TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT ''
	)`)
	return err
}

// ListTemplates 返回所有模板，新的在前。
func (s *Store) ListTemplates() ([]EmailTemplate, error) {
	if err := s.ensureTemplates(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id, name, subject, html, created_at FROM email_templates ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EmailTemplate{}
	for rows.Next() {
		var t EmailTemplate
		if err := rows.Scan(&t.ID, &t.Name, &t.Subject, &t.HTML, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveTemplate 存一个模板；同名的覆盖。
func (s *Store) SaveTemplate(name, subject, html string) (int64, error) {
	if err := s.ensureTemplates(); err != nil {
		return 0, err
	}
	name = strings.TrimSpace(name)
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM email_templates WHERE name = ?`, name).Scan(&id); err == nil {
		_, err := s.db.Exec(`UPDATE email_templates SET subject = ?, html = ? WHERE id = ?`, subject, html, id)
		return id, err
	}
	res, err := s.db.Exec(`INSERT INTO email_templates (name, subject, html, created_at, owner_user_id) VALUES (?, ?, ?, ?, ?)`,
		name, subject, html, time.Now().UTC().Format("2006-01-02 15:04:05"), s.ownerArg())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteTemplate 删掉一个模板。
func (s *Store) DeleteTemplate(id int64) error {
	if err := s.ensureTemplates(); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM email_templates WHERE id = ?`, id)
	return err
}

// SetRecipientVersion 给这一轮里某个收件人换成另一个版本的主题和正文（老客户版）。
func (s *Store) SetRecipientVersion(campaignID int64, email, subject, html string) error {
	_, err := s.db.Exec(`UPDATE recipients SET subject = ?, html_body = ? WHERE campaign_id = ? AND LOWER(TRIM(email)) = LOWER(TRIM(?))`,
		nullIfEmpty(subject), html, campaignID, email)
	return err
}
