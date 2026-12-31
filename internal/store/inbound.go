package store

import (
	"database/sql"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"strings"
	"time"
)

// InboundReply 见 models.InboundReply。
type InboundReply = models.InboundReply

// SetRecipientMessageID 记下发给这个收件人的信的 Message-ID。
func (s *Store) SetRecipientMessageID(recipientID int64, messageID string) error {
	_, err := s.db.Exec(`UPDATE recipients SET message_id = ? WHERE id = ?`, messageID, recipientID)
	return err
}

// ownFirst：几个人都给这家发过信时，先算到收信人自己发的那封。
const ownFirst = `(SELECT owner_user_id FROM campaigns c WHERE c.id = campaign_id) IS ? DESC`

// FindRecipientForReply 找这封回信对应的收件人：同一个地址、在回信之前发出的最近一封活动邮件。
func (s *Store) FindRecipientForReply(email string, receivedAt time.Time) (recipientID, campaignID int64, ok bool, err error) {
	err = s.db.QueryRow(`
		SELECT id, campaign_id FROM recipients
		WHERE LOWER(TRIM(email)) = LOWER(TRIM(?))
		  AND status IN ('sent', 'read', 'replied', 'bounced')
		  AND sent_at IS NOT NULL AND sent_at <= ?
		ORDER BY `+ownFirst+`, sent_at DESC, id DESC LIMIT 1`, email, formatDateTimeUTC(receivedAt), s.ownerArg()).Scan(&recipientID, &campaignID)
	if err == sql.ErrNoRows {
		// 不是名单里的人：可能是同一家店的抄送人，或者信改投给的 TO（他现在不一定还在店里），算这家店回复。
		e := normEmail(email)
		err = s.db.QueryRow(`
			SELECT id, campaign_id FROM recipients
			WHERE (LOWER(TRIM(email)) IN `+sameStoreEmailsSQL+`
			       OR (',' || LOWER(COALESCE(cc, '')) || ',') LIKE '%,' || ? || ',%'
			       OR LOWER(TRIM(to_addr)) = ?
			       OR id IN (SELECT recipient_id FROM unsubscribe_links ul WHERE ul.email = ?))
			  AND status IN ('sent', 'read', 'replied', 'bounced')
			  AND sent_at IS NOT NULL AND sent_at <= ?
			ORDER BY `+ownFirst+`, sent_at DESC, id DESC LIMIT 1`, e, e, e, e, e, formatDateTimeUTC(receivedAt), s.ownerArg()).Scan(&recipientID, &campaignID)
	}
	if err == sql.ErrNoRows {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, err
	}
	return recipientID, campaignID, true, nil
}

// SaveInboundReply 保存一封回信；同一封（source_id 相同）只存一次。返回是否新存入。
func (s *Store) SaveInboundReply(r InboundReply) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`
		INSERT OR IGNORE INTO inbound_replies
			(source_id, recipient_id, campaign_id, contact_email, from_name, subject, body, received_at, category, mailbox_user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.SourceID, r.RecipientID, r.CampaignID, strings.ToLower(strings.TrimSpace(r.ContactEmail)),
		r.FromName, r.Subject, r.Body, formatDateTimeUTC(r.ReceivedAt), r.Category, s.ownerArg())
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO inbound_reply_info (source_id, as_email, in_junk, mail_id) VALUES (?, ?, ?, ?)`,
		r.SourceID, normEmail(r.AsEmail), r.InJunk, normMessageID(r.MailID)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

const inboundSelect = `
	SELECT ir.id, ir.source_id, ir.recipient_id, ir.campaign_id, COALESCE(c.name, ''), ir.contact_email,
	       COALESCE(ir.from_name, ''), COALESCE(ir.subject, ''), COALESCE(ir.body, ''), ir.received_at,
	       ir.is_read, ir.answered_at, COALESCE(r.message_id, ''), COALESCE(NULLIF(r.subject, ''), c.subject, ''),
	       COALESCE(ir.category, ''), ir.forwarded_at, COALESCE(ir.forwarded_to, ''),
	       COALESCE(a.id, 0), COALESCE(a.display_name, ''), COALESCE(a.country, ''), COALESCE(a.website, ''),
	       COALESCE(x.as_email, ''), COALESCE(x.in_junk, 0), COALESCE(x.mail_id, '')
	FROM inbound_replies ir
	LEFT JOIN inbound_reply_info x ON x.source_id = ir.source_id
	LEFT JOIN recipients r ON r.id = ir.recipient_id
	LEFT JOIN campaigns c ON c.id = ir.campaign_id
	LEFT JOIN ` + contactEmailsSQL + ` ct ON ct.email = ` + replyStoreEmailSQL + `
	LEFT JOIN accounts a ON a.id = ct.account_id`

func scanInbound(row interface{ Scan(...interface{}) error }) (InboundReply, error) {
	var r InboundReply
	var received, answered, forwarded sql.NullString
	var isRead int
	if err := row.Scan(&r.ID, &r.SourceID, &r.RecipientID, &r.CampaignID, &r.CampaignName, &r.ContactEmail,
		&r.FromName, &r.Subject, &r.Body, &received, &isRead, &answered, &r.OriginalMessageID, &r.OriginalSubject, &r.Category,
		&forwarded, &r.ForwardedTo, &r.AccountID, &r.StoreName, &r.Country, &r.Website,
		&r.AsEmail, &r.InJunk, &r.MailID); err != nil {
		return r, err
	}
	r.ForwardedAt = nullStringToTime(forwarded)
	if t := nullStringToTime(received); t != nil {
		r.ReceivedAt = *t
	}
	r.IsRead = isRead != 0
	r.AnsweredAt = nullStringToTime(answered)
	return r, nil
}

// ListInboundReplies 列出自己邮箱收到的回信。别人收到的看不到，见 As。
func (s *Store) ListInboundReplies(limit int) ([]InboundReply, error) {
	rows, err := s.db.Query(inboundSelect+` WHERE ir.mailbox_user_id IS ? ORDER BY ir.received_at DESC, ir.id DESC LIMIT ?`, s.ownerArg(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboundReply
	for rows.Next() {
		r, err := scanInbound(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetInboundReply(id int64) (*InboundReply, error) {
	r, err := scanInbound(s.db.QueryRow(inboundSelect+` WHERE ir.id = ? AND ir.mailbox_user_id IS ?`, id, s.ownerArg()))
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) CountUnreadInboundReplies() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM inbound_replies WHERE is_read = 0 AND mailbox_user_id IS ?`, s.ownerArg()).Scan(&n)
	return n, err
}

func (s *Store) MarkInboundReplyRead(id int64) error {
	_, err := s.db.Exec(`UPDATE inbound_replies SET is_read = 1 WHERE id = ? AND mailbox_user_id IS ?`, id, s.ownerArg())
	return err
}

// RecordInboundAnswer 记下我们在系统里回复了这封信。
func (s *Store) RecordInboundAnswer(id int64, body, messageID, to string, cc []string, attachments []int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := formatDateTimeUTC(time.Now())
	if _, err := tx.Exec(`UPDATE inbound_replies SET answered_at = ?, is_read = 1 WHERE id = ? AND mailbox_user_id IS ?`, now, id, s.ownerArg()); err != nil {
		return err
	}
	res, err := tx.Exec(`INSERT INTO inbound_answers (inbound_reply_id, body, message_id, sent_at) VALUES (?, ?, ?, ?)`, id, body, messageID, now)
	if err != nil {
		return err
	}
	answerID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	for _, a := range attachments {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO attachment_links (attachment_id, answer_id) SELECT id, ? FROM attachments WHERE id = ? AND state = 'ready'`, answerID, a); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE attachments SET used = 1 WHERE id = ? AND state = 'ready'`, a); err != nil {
			return err
		}
	}
	// 客户接着回、或者这封退回来时，靠它对上。
	var recipientID int64
	if err := tx.QueryRow(`SELECT recipient_id FROM inbound_replies WHERE id = ?`, id).Scan(&recipientID); err != nil {
		return err
	}
	if err := recordSentMail(tx, s.ownerArg(), recipientID, services.SentReply, messageID, to, cc); err != nil {
		return err
	}
	return tx.Commit()
}

type InboundAnswer struct {
	ID          int64
	Body        string
	SentAt      time.Time
	Attachments []models.Attachment
}

func (s *Store) ListInboundAnswers(inboundID int64) ([]InboundAnswer, error) {
	rows, err := s.db.Query(`SELECT id, body, sent_at FROM inbound_answers WHERE inbound_reply_id = ? AND EXISTS (SELECT 1 FROM inbound_replies ir WHERE ir.id = inbound_reply_id AND ir.mailbox_user_id IS ?) ORDER BY id`, inboundID, s.ownerArg())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboundAnswer
	for rows.Next() {
		var a InboundAnswer
		var sent sql.NullString
		if err := rows.Scan(&a.ID, &a.Body, &sent); err != nil {
			return nil, err
		}
		if t := nullStringToTime(sent); t != nil {
			a.SentAt = *t
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	files, err := s.AnswerAttachments(inboundID)
	for i := range out {
		out[i].Attachments = files[out[i].ID]
	}
	return out, err
}
