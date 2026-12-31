package store

import (
	"database/sql"
	"fmt"
	"time"

	"clanreach/internal/models"
)

// 自动跟进规则：
//   - 每个活动最多 2 封跟进信（step 1、2），各自设置「首封发出后第几天」和条件（未打开 / 未回复）。
//   - 第 2 封只发给已经收到第 1 封的人。
//   - 已回复、退信、发送失败、还没发出的收件人都不跟进。
//   - 发跟进信时地址被对方服务器拒收，收件人标为退信，之后不再跟进；其他错误最多尝试 3 次。
//   - 每封发送前先在 followup_logs 占位（sending），占位时重新检查上面的条件。
//
// followup_logs.status：
//
//	sending  已占位、正在发
//	sent     已发出（老数据可能是空的，也算）
//	error    确定没发出去，可以再试
//	unknown  无法确认是否已送达。不自动重发；也不算「收到第 1 封」，所以不会接着发第 2 封。
const (
	MaxFollowupSteps       = 2
	maxFollowupSendAttempt = 3
)

const followupSelectCols = `id, campaign_id, COALESCE(step, 1), delay_days, condition, subject, html_body, status, created_at`

func scanFollowup(row interface {
	Scan(dest ...interface{}) error
}) (models.CampaignFollowup, error) {
	var f models.CampaignFollowup
	var created sql.NullString
	if err := row.Scan(&f.ID, &f.CampaignID, &f.Step, &f.DelayDays, &f.Condition, &f.Subject, &f.HTMLBody, &f.Status, &created); err != nil {
		return f, err
	}
	if t := nullStringToTime(created); t != nil {
		f.CreatedAt = *t
	}
	return f, nil
}

func (s *Store) GetActiveFollowups() ([]models.CampaignFollowup, error) {
	rows, err := s.db.Query(`
		SELECT ` + followupSelectCols + `
		FROM campaign_followups f
		WHERE f.status = 'active'
		  AND EXISTS (SELECT 1 FROM campaigns c WHERE c.id = f.campaign_id AND c.auto_followup = 1)
		ORDER BY f.campaign_id, f.step`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var res []models.CampaignFollowup
	for rows.Next() {
		f, err := scanFollowup(rows)
		if err != nil {
			return nil, err
		}
		res = append(res, f)
	}
	return res, rows.Err()
}

// ListCampaignFollowups 返回活动的跟进设置（含已停用的），按步骤排序，并带上每步已发出的数量。
func (s *Store) ListCampaignFollowups(campaignID int64) ([]models.CampaignFollowup, error) {
	rows, err := s.db.Query(`
		SELECT `+followupSelectCols+`
		FROM campaign_followups WHERE campaign_id = ? ORDER BY step, id`, campaignID)
	if err != nil {
		return nil, err
	}
	var res []models.CampaignFollowup
	for rows.Next() {
		f, err := scanFollowup(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		res = append(res, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range res {
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM followup_logs WHERE followup_id = ? AND COALESCE(status, 'sent') = 'sent'`, res[i].ID).Scan(&res[i].SentCount); err != nil {
			return nil, err
		}
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM followup_logs WHERE followup_id = ? AND status = 'unknown'`, res[i].ID).Scan(&res[i].UnknownCount); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// SaveCampaignFollowups 保存活动的跟进设置。steps 按步骤给出，Status 为 active 表示启用。
// 已有的步骤原地更新（保留发送记录，已经收到的人不会再收一次），没给出的步骤停用。
func (s *Store) SaveCampaignFollowups(campaignID int64, enabled bool, steps []models.CampaignFollowup) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`UPDATE campaigns SET auto_followup = ? WHERE id = ?`, enabled, campaignID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}

	given := map[int]models.CampaignFollowup{}
	for _, f := range steps {
		if f.Step < 1 || f.Step > MaxFollowupSteps {
			return fmt.Errorf("跟进步骤必须是 1 到 %d", MaxFollowupSteps)
		}
		given[f.Step] = f
	}

	for step := 1; step <= MaxFollowupSteps; step++ {
		var existingID int64
		err := tx.QueryRow(`SELECT id FROM campaign_followups WHERE campaign_id = ? AND COALESCE(step, 1) = ? ORDER BY id DESC LIMIT 1`, campaignID, step).Scan(&existingID)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		f, ok := given[step]
		if !ok {
			if existingID != 0 {
				if _, err := tx.Exec(`UPDATE campaign_followups SET status = 'disabled' WHERE id = ?`, existingID); err != nil {
					return err
				}
			}
			continue
		}
		status := f.Status
		if status != "active" {
			status = "disabled"
		}
		if existingID != 0 {
			_, err = tx.Exec(`UPDATE campaign_followups SET delay_days = ?, condition = ?, subject = ?, html_body = ?, status = ? WHERE id = ?`,
				f.DelayDays, f.Condition, f.Subject, f.HTMLBody, status, existingID)
		} else {
			_, err = tx.Exec(`INSERT INTO campaign_followups (campaign_id, step, delay_days, condition, subject, html_body, status) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				campaignID, step, f.DelayDays, f.Condition, f.Subject, f.HTMLBody, status)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// followupEligibleSQL 是「现在应该收到这封跟进信的收件人」，取名单和发送前占位用同一套条件。
// 条件和天数直接读表里现在的设置。参数：maxFollowupSendAttempt, followupID。
const followupEligibleSQL = `
	FROM recipients r
	JOIN campaign_followups f ON f.campaign_id = r.campaign_id
	JOIN campaigns c ON c.id = f.campaign_id
	WHERE f.status = 'active' AND c.auto_followup = 1
	  -- unread：已发出、对方一次都没打开；其他：已发出（打开或没打开都算），对方没有回复
	  AND ((f.condition = '` + models.FollowupConditionUnread + `' AND r.status = 'sent' AND r.read_count = 0)
	    OR (f.condition <> '` + models.FollowupConditionUnread + `' AND r.status IN ('sent', 'read')))
	  AND r.sent_at IS NOT NULL
	  AND r.sent_at <= datetime('now', '-' || f.delay_days || ' days')
	  AND (r.followup_not_before IS NULL OR r.followup_not_before <= datetime('now'))
	  AND LOWER(TRIM(COALESCE(NULLIF(r.to_addr, ''), r.email))) NOT IN (SELECT email FROM do_not_contact)
	  -- 发过的、正在发的、结果不明的都不再发，只有确定没发出去的可以再试
	  AND NOT EXISTS (SELECT 1 FROM followup_logs l WHERE l.followup_id = f.id AND l.recipient_id = r.id AND COALESCE(l.status, 'sent') <> 'error')
	  AND (SELECT COUNT(*) FROM followup_logs l WHERE l.followup_id = f.id AND l.recipient_id = r.id AND l.status = 'error') < ?
	  -- 第 2 封只发给已经收到第 1 封的人
	  AND (COALESCE(f.step, 1) <= 1 OR EXISTS (
		SELECT 1 FROM followup_logs l
		JOIN campaign_followups pf ON pf.id = l.followup_id
		WHERE l.recipient_id = r.id AND pf.campaign_id = r.campaign_id
		  AND COALESCE(pf.step, 1) = f.step - 1 AND COALESCE(l.status, 'sent') = 'sent'
		  -- 第 1 封因为每天的上限晚发过的，第 2 封也跟着往后推，免得两封挨着到
		  AND (pf.id NOT IN (SELECT followup_id FROM followup_limit_holds) OR l.sent_at <= datetime('now', '-' || MAX(f.delay_days - pf.delay_days, 1) || ' days'))))
	  AND f.id = ?`

// GetEligibleRecipientsForFollowup 返回现在应该收到这封跟进信的收件人。
func (s *Store) GetEligibleRecipientsForFollowup(f models.CampaignFollowup) ([]models.Recipient, error) {
	rows, err := s.db.Query(`
		SELECT `+recipientSelectCols+`
		FROM recipients WHERE id IN (SELECT r.id `+followupEligibleSQL+`)
		ORDER BY id`, maxFollowupSendAttempt, f.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var res []models.Recipient
	for rows.Next() {
		r, err := scanRecipientFields(rows)
		if err != nil {
			return nil, err
		}
		res = append(res, r)
	}
	return res, rows.Err()
}

// ClaimFollowup 在发送前占位，并在同一条语句里重新检查还该不该发；to 是实际要发给的邮箱。
// 返回 false 表示已经发过、正在发，或对方刚刚回信、退订、退信，或跟进已关闭、被推迟。
func (s *Store) ClaimFollowup(recipientID, followupID int64, to string) (bool, error) {
	res, err := s.db.Exec(`
		INSERT INTO followup_logs (recipient_id, followup_id, status)
		SELECT r.id, f.id, 'sending' `+followupEligibleSQL+`
		  AND r.id = ? AND ? NOT IN (SELECT email FROM do_not_contact)`,
		maxFollowupSendAttempt, followupID, recipientID, normEmail(to))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// finishFollowup 把占的位改成发送结果；没占过位的直接加一条。
func (s *Store) finishFollowup(recipientID, followupID int64, status, reason string) error {
	res, err := s.db.Exec(`
		UPDATE followup_logs SET status = ?, error = ?, sent_at = CURRENT_TIMESTAMP
		WHERE recipient_id = ? AND followup_id = ? AND status = 'sending'`, status, nullIfEmpty(reason), recipientID, followupID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO followup_logs (recipient_id, followup_id, status, error) VALUES (?, ?, ?, ?)`, recipientID, followupID, status, nullIfEmpty(reason))
	return err
}

func (s *Store) RecordFollowup(recipientID, followupID int64) error {
	return s.finishFollowup(recipientID, followupID, "sent", "")
}

// RecordFollowupFailure 记录一次跟进信发送失败（确定没发出去）。最多尝试 maxFollowupSendAttempt 次。
func (s *Store) RecordFollowupFailure(recipientID, followupID int64, reason string) error {
	return s.finishFollowup(recipientID, followupID, "error", reason)
}

// RecordFollowupUnknown 记录一封无法确认是否已送达的跟进信，以后不再自动发。
func (s *Store) RecordFollowupUnknown(recipientID, followupID int64, reason string) error {
	return s.finishFollowup(recipientID, followupID, "unknown", reason)
}

// RecoverInterruptedFollowups 在服务启动时调用：上次占了位、没等到结果的跟进信标成「无法确认」，
// 不自动重发，每封写一条系统日志。返回处理的数量。
func (s *Store) RecoverInterruptedFollowups() (int, error) {
	rows, err := s.db.Query(`
		SELECT l.id, f.campaign_id, COALESCE(f.step, 1), COALESCE(NULLIF(r.to_addr, ''), r.email)
		FROM followup_logs l
		JOIN campaign_followups f ON f.id = l.followup_id
		JOIN recipients r ON r.id = l.recipient_id
		WHERE l.status = 'sending' ORDER BY l.id`)
	if err != nil {
		return 0, err
	}
	type item struct {
		id, campaignID int64
		step           int
		email          string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.campaignID, &it.step, &it.email); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for i, it := range items {
		if _, err := s.db.Exec(`UPDATE followup_logs SET status = 'unknown', error = ? WHERE id = ?`, InterruptedSendError, it.id); err != nil {
			return i, err
		}
		_ = s.AddSystemLog("warning", "followup", fmt.Sprintf("活动 #%d 第 %d 封跟进信发给 %s：%s。系统不会自动重发", it.campaignID, it.step, it.email, InterruptedSendError))
	}
	return len(items), nil
}

// MarkRecipientBounced 收件地址被对方邮件服务器拒收（地址不存在等），之后不再发送或跟进。
func (s *Store) MarkRecipientBounced(id int64, reason string) error {
	_, err := s.db.Exec(`UPDATE recipients SET status = 'bounced', last_error = ? WHERE id = ?`, reason, id)
	if err != nil {
		return err
	}
	// 退信的是 TO 的话，这家店由第一个抄送人补上。
	var email string
	if s.db.QueryRow(`SELECT COALESCE(NULLIF(to_addr, ''), email) FROM recipients WHERE id = ?`, id).Scan(&email) == nil {
		if aid, _ := s.accountIDForEmail(email); aid > 0 {
			_ = s.NormalizeAccountRoles(aid)
		}
	}
	return nil
}

// MarkRecipientReplied 把发给 email、并且在 receivedAt 之前已经发出的收件人标成已回复，返回标记的数量。
// 以前不看状态，客户随便来一封信，还没发出的（待发送、失败）收件人也会被标成已回复，之后永远不会发。
func (s *Store) MarkRecipientReplied(email string, receivedAt time.Time) (int64, error) {
	res, err := s.db.Exec(`
		UPDATE recipients SET status = 'replied'
		WHERE (LOWER(TRIM(email)) IN `+sameStoreEmailsSQL+`
		       OR (',' || LOWER(COALESCE(cc, '')) || ',') LIKE '%,' || ? || ',%')
		  AND status IN ('sent', 'read', 'bounced')
		  AND sent_at IS NOT NULL AND sent_at <= ?`,
		normEmail(email), normEmail(email), normEmail(email), formatDateTimeUTC(receivedAt))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err == nil && n > 0 {
		_, err = s.db.Exec(`UPDATE contacts SET score = `+clampedScoreExpr+`, updated_at = CURRENT_TIMESTAMP WHERE LOWER(TRIM(email)) = LOWER(TRIM(?))`, ReplyScore, email)
	}
	return n, err
}
