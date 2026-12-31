package store

import (
	"database/sql"
	"errors"
	"strings"
)

// 「改这一轮」页面要用的数据：名单、老客户版、B 版，以及草稿里加人、去人。

// ErrRoundNotDraft 表示这一轮已经不是草稿，名单不能再改。
var ErrRoundNotDraft = errors.New("只有还没发出的草稿才能改名单")

// EditPerson 是改这一轮时名单里的一行，带上客户库里现在的店名、国家和是不是老客户。
type EditPerson struct {
	ID      int64  `json:"id"`
	Email   string `json:"email"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Variant string `json:"variant"`
	Store   string `json:"store"`
	Country string `json:"country"`
	Dealer  bool   `json:"dealer"`
	// SentTo / SentCC 是发出时实际的 TO 和抄送（逗号分隔），还没发的为空。
	SentTo string `json:"-"`
	SentCC string `json:"-"`
}

// EditPeople 列出这一轮的收件人（跳过的行不列），按加进来的顺序。
func (s *Store) EditPeople(campaignID int64) ([]EditPerson, error) {
	rows, err := s.db.Query(`
		SELECT r.id, r.email, COALESCE(r.name, ''), r.status, COALESCE(r.variant, ''),
			COALESCE((SELECT a.display_name FROM ` + contactEmailsSQL + ` ct JOIN accounts a ON a.id = ct.account_id
				WHERE ct.email = LOWER(TRIM(r.email)) LIMIT 1), ''),
			COALESCE((SELECT a.country FROM ` + contactEmailsSQL + ` ct JOIN accounts a ON a.id = ct.account_id
				WHERE ct.email = LOWER(TRIM(r.email)) LIMIT 1), ''),
			COALESCE((SELECT a.is_dealer FROM ` + contactEmailsSQL + ` ct JOIN accounts a ON a.id = ct.account_id
				WHERE ct.email = LOWER(TRIM(r.email)) LIMIT 1), 0),
			COALESCE(r.to_addr, ''), COALESCE(r.cc, '')
		FROM recipients r WHERE r.campaign_id = ? AND r.status != 'skipped' ORDER BY r.id`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EditPerson
	for rows.Next() {
		var p EditPerson
		var dealer int
		if err := rows.Scan(&p.ID, &p.Email, &p.Name, &p.Status, &p.Variant, &p.Store, &p.Country, &dealer, &p.SentTo, &p.SentCC); err != nil {
			return nil, err
		}
		p.Dealer = dealer == 1
		out = append(out, p)
	}
	return out, rows.Err()
}

// unsentRecipient 是还没发出去的收件人行。
const unsentRecipient = `status IN ('pending', 'scheduled', 'ab_hold') AND sent_at IS NULL`

// DealerVersion 返回这一轮老客户版的主题和正文（建这一轮时写过才有）。
func (s *Store) DealerVersion(campaignID int64) (subject, html string, ok bool) {
	var subj sql.NullString
	err := s.db.QueryRow(`SELECT subject, html_body FROM recipients
		WHERE campaign_id = ? AND COALESCE(variant, '') = '' AND TRIM(COALESCE(html_body, '')) != ''
		ORDER BY (CASE WHEN sent_at IS NULL THEN 0 ELSE 1 END), id LIMIT 1`, campaignID).Scan(&subj, &html)
	if err != nil {
		return "", "", false
	}
	return subj.String, html, true
}

// SetUnsentDealerVersion 把还没发的老客户行换成新的老客户版，返回改了几行。
func (s *Store) SetUnsentDealerVersion(campaignID int64, dealers map[string]bool, subject, html string) (int, error) {
	rows, err := s.db.Query(`SELECT id, email FROM recipients WHERE campaign_id = ? AND COALESCE(variant, '') = '' AND `+unsentRecipient, campaignID)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var email string
		if rows.Scan(&id, &email) == nil && dealers[strings.ToLower(strings.TrimSpace(email))] {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if _, err := s.db.Exec(`UPDATE recipients SET subject = ?, html_body = ? WHERE id = ?`, nullIfEmpty(subject), html, id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// ClearUnsentDealerVersion 去掉老客户版：还没发的行都改回用这一轮的主信。
func (s *Store) ClearUnsentDealerVersion(campaignID int64) error {
	_, err := s.db.Exec(`UPDATE recipients SET subject = NULL, html_body = NULL
		WHERE campaign_id = ? AND COALESCE(variant, '') = '' AND `+unsentRecipient, campaignID)
	return err
}

// ABVersion 返回这一轮的 B 版设置。
type ABVersion struct {
	Enabled   bool
	SubjectB  string
	BodyB     string
	WaitHours int
	Winner    string
}

func (s *Store) GetABVersion(campaignID int64) (ABVersion, error) {
	var v ABVersion
	var enabled int
	err := s.db.QueryRow(`SELECT COALESCE(ab_enabled, 0), COALESCE(ab_subject_b, ''), COALESCE(ab_body_b, ''),
		COALESCE(ab_wait_hours, 48), COALESCE(ab_winner, '') FROM campaigns WHERE id = ?`, campaignID).
		Scan(&enabled, &v.SubjectB, &v.BodyB, &v.WaitHours, &v.Winner)
	v.Enabled = enabled == 1
	return v, err
}

// UpdateABVersion 改 B 版：活动上存的 B 版，和还没发的 B 组（以及 B 胜出后还没补发的人）。
func (s *Store) UpdateABVersion(campaignID int64, subjectB, bodyB string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE campaigns SET ab_subject_b = ?, ab_body_b = ? WHERE id = ?`, subjectB, bodyB, campaignID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE recipients SET subject = ?, html_body = ?
		WHERE campaign_id = ? AND (variant = 'B' OR (variant = 'W' AND (SELECT ab_winner FROM campaigns WHERE id = ?) = 'B')) AND `+unsentRecipient,
		subjectB, bodyB, campaignID, campaignID); err != nil {
		return err
	}
	return tx.Commit()
}

// CampaignEmailSet 返回这一轮里已经有的邮箱（小写）。
func (s *Store) CampaignEmailSet(campaignID int64) (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT LOWER(TRIM(email)) FROM recipients WHERE campaign_id = ?`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var e string
		if rows.Scan(&e) == nil {
			out[e] = true
		}
	}
	return out, rows.Err()
}

// RemoveDraftRecipient 从草稿里去掉一个还没发的收件人。
func (s *Store) RemoveDraftRecipient(campaignID, recipientID int64) error {
	var status string
	if err := s.db.QueryRow(`SELECT status FROM campaigns WHERE id = ?`, campaignID).Scan(&status); err != nil {
		return err
	}
	if status != "draft" {
		return ErrRoundNotDraft
	}
	res, err := s.db.Exec(`DELETE FROM recipients WHERE id = ? AND campaign_id = ? AND sent_at IS NULL AND status = 'pending'`, recipientID, campaignID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
