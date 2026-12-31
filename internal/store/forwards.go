package store

import (
	"database/sql"
	"errors"
	"time"
)

// 转给销售的几种状态。
const (
	ForwardSending = "sending"
	ForwardSent    = "sent"
	ForwardFailed  = "failed"
	ForwardUnknown = "unknown" // 可能已经发出，不能自动重发
)

// forwardStuck：占位超过这么久还没有结果，就当结果不明（比如发完以后没写进数据库）。
const forwardStuck = 15 * time.Minute

// Forward 是一次转给销售。
type Forward struct {
	ID     int64
	To     string
	Note   string
	Status string
	Error  string
	At     time.Time
}

var (
	ErrForwardBusy    = errors.New("正在转发，请等一下")
	ErrForwardConfirm = errors.New("这封已经转过了")
	ErrForwardRepeat  = errors.New("这次转发已经处理过了")
)

// ListForwards 是一封回信的转发记录，新的在前。只能看自己收到的回信。
func (s *Store) ListForwards(inboundID int64) ([]Forward, error) {
	rows, err := s.db.Query(`SELECT f.id, f.to_email, f.note, CASE WHEN f.status = 'sending' AND f.created_at < ? THEN 'unknown' ELSE f.status END, f.error, f.created_at
		FROM inbound_forwards f JOIN inbound_replies ir ON ir.id = f.inbound_reply_id
		WHERE f.inbound_reply_id = ? AND ir.mailbox_user_id IS ? ORDER BY f.id DESC`, time.Now().Add(-forwardStuck).Unix(), inboundID, s.ownerArg())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Forward
	for rows.Next() {
		var f Forward
		var at int64
		if err := rows.Scan(&f.ID, &f.To, &f.Note, &f.Status, &f.Error, &at); err != nil {
			return nil, err
		}
		f.At = time.Unix(at, 0)
		out = append(out, f)
	}
	return out, rows.Err()
}

// ClaimForward 在发信之前占位，占到了才能发。判断和写入是同一条语句，同时点几次也只有一个能占到。
// 已经转过、或者上次结果不明的，要 again 为真（用户确认过）才行；正在发的怎样都不行。
func (s *Store) ClaimForward(inboundID int64, to, note, token string, again bool) (int64, error) {
	now := time.Now()
	stuck := now.Add(-forwardStuck).Unix()
	res, err := s.db.Exec(`INSERT INTO inbound_forwards (inbound_reply_id, user_id, to_email, note, token, status, created_at)
		SELECT ir.id, ?, ?, ?, ?, 'sending', ? FROM inbound_replies ir
		WHERE ir.id = ? AND ir.mailbox_user_id IS ?
		  AND NOT EXISTS (SELECT 1 FROM inbound_forwards f WHERE f.token = ?)
		  AND NOT EXISTS (SELECT 1 FROM inbound_forwards f WHERE f.inbound_reply_id = ir.id AND f.status = 'sending' AND f.created_at >= ?)
		  AND (? OR (ir.forwarded_at IS NULL AND NOT EXISTS (SELECT 1 FROM inbound_forwards f WHERE f.inbound_reply_id = ir.id AND f.status <> 'failed')))`,
		s.ownerArg(), to, note, token, now.Unix(), inboundID, s.ownerArg(), token, stuck, again)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if n > 0 {
		return res.LastInsertId()
	}
	// 没占到，看是为什么。
	var repeat, busy bool
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM inbound_forwards WHERE token = ?),
		EXISTS (SELECT 1 FROM inbound_forwards WHERE inbound_reply_id = ? AND status = 'sending' AND created_at >= ?)`, token, inboundID, stuck).Scan(&repeat, &busy)
	switch {
	case err != nil:
		return 0, err
	case busy:
		return 0, ErrForwardBusy
	case repeat:
		return 0, ErrForwardRepeat
	}
	if _, err := s.GetInboundReply(inboundID); err != nil {
		return 0, err
	}
	return 0, ErrForwardConfirm
}

// FinishForward 记下发信结果。确认发出了，才把这封回信记成已转。
func (s *Store) FinishForward(id int64, status, messageID, errText string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE inbound_forwards SET status = ?, message_id = ?, error = ? WHERE id = ?`, status, messageID, errText, id); err != nil {
		return err
	}
	if status == ForwardSent {
		if _, err := tx.Exec(`UPDATE inbound_replies SET is_read = 1, forwarded_at = ?, forwarded_to = (SELECT to_email FROM inbound_forwards WHERE id = ?)
			WHERE id = (SELECT inbound_reply_id FROM inbound_forwards WHERE id = ?)`, formatDateTimeUTC(time.Now()), id, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecoverInterruptedForwards 在服务启动时调用：上次停在发送中的转发改成「结果不明」，不重发。
func (s *Store) RecoverInterruptedForwards() (int64, error) {
	res, err := s.db.Exec(`UPDATE inbound_forwards SET status = 'unknown', error = '发送时服务重启了' WHERE status = 'sending'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ForwardedStoreCount 数这几轮里转给了销售的店，按店去重，算法和 RepliedStores 一样。
func (s *Store) ForwardedStoreCount(campaignIDs []int64) (int, error) {
	if len(campaignIDs) == 0 {
		return 0, nil
	}
	args := make([]any, 0, len(campaignIDs))
	for _, id := range campaignIDs {
		args = append(args, id)
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(DISTINCT COALESCE(CAST(ct.account_id AS TEXT), `+replyStoreEmailSQL+`)) FROM inbound_replies ir
		LEFT JOIN `+contactEmailsSQL+` ct ON ct.email = `+replyStoreEmailSQL+`
		WHERE ir.forwarded_at IS NOT NULL AND COALESCE(ir.category, '') NOT IN ('out_of_office') AND ir.campaign_id IN (`+placeholders(len(campaignIDs))+`)`, args...).Scan(&n)
	return n, err
}

// ForwardedRecipients 是一轮里回信转给了销售的收件人。
func (s *Store) ForwardedRecipients(campaignID int64) (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT DISTINCT recipient_id FROM inbound_replies WHERE campaign_id = ? AND forwarded_at IS NOT NULL`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// forwardEvents 是一家店「转给了销售」的往来记录，每次确认发出的一条。
func (s *Store) forwardEvents(accountID int64) ([]AccountEvent, error) {
	rows, err := s.db.Query(`SELECT f.created_at, COALESCE(u.name, '') FROM inbound_forwards f
		JOIN inbound_replies ir ON ir.id = f.inbound_reply_id LEFT JOIN users u ON u.id = f.user_id
		JOIN `+contactEmailsSQL+` ct ON ct.email = `+replyStoreEmailSQL+`
		WHERE ct.account_id = ? AND f.status = 'sent'
		UNION ALL
		SELECT CAST(strftime('%s', ir.forwarded_at) AS INTEGER), '' FROM inbound_replies ir
		JOIN `+contactEmailsSQL+` ct ON ct.email = `+replyStoreEmailSQL+`
		WHERE ct.account_id = ? AND ir.forwarded_at IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM inbound_forwards f WHERE f.inbound_reply_id = ir.id AND f.status = 'sent')`, accountID, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccountEvent
	for rows.Next() {
		var at sql.NullInt64
		var who string
		if err := rows.Scan(&at, &who); err != nil {
			return nil, err
		}
		out = append(out, AccountEvent{What: who + "把回信转给了销售", At: time.Unix(at.Int64, 0)})
	}
	return out, rows.Err()
}
