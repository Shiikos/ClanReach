package store

import (
	"database/sql"
	"errors"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

// 每个发信邮箱每天发了几封，和到上限以后怎么接着发。规则在 services/send_limit.go。

// SendLimit 是一个人给自己邮箱设的上限。
type SendLimit struct {
	Limit  int // 0 = 不限制
	Warmup bool
}

// GetSendLimit 取一个人设的上限；没有邮箱时都是零值。
func (s *Store) GetSendLimit(userID int64) (SendLimit, error) {
	var l SendLimit
	err := s.db.QueryRow(`SELECT daily_limit, warmup_since > 0 FROM mailbox_limits WHERE user_id = ?`, userID).Scan(&l.Limit, &l.Warmup)
	if errors.Is(err, sql.ErrNoRows) {
		return l, nil
	}
	return l, err
}

// SetSendLimit 存一个人的上限。预热本来就开着的，从原来那天接着算。
func (s *Store) SetSendLimit(userID int64, l SendLimit) error {
	since := int64(0)
	if l.Warmup {
		since = time.Now().Unix()
	}
	res, err := s.db.Exec(`INSERT INTO mailbox_limits (user_id, daily_limit, warmup_since)
		SELECT user_id, ?, ? FROM mailboxes WHERE user_id = ? AND from_email <> ''
		ON CONFLICT(user_id) DO UPDATE SET daily_limit = excluded.daily_limit,
			warmup_since = CASE WHEN excluded.warmup_since > 0 AND warmup_since > 0 THEN warmup_since ELSE excluded.warmup_since END`,
		l.Limit, since, userID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return ErrNoMailbox
}

// applyDefaultLimit 给第一次填好的邮箱设上默认上限。升级来的库没有这一项设置，什么都不变。
func (s *Store) applyDefaultLimit(userID int64) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO mailbox_limits (user_id, daily_limit)
		SELECT m.user_id, CAST(a.value AS INTEGER) FROM mailboxes m JOIN app_settings a ON a.key = 'new_mailbox_daily_limit'
		WHERE m.user_id = ? AND m.from_email <> ''`, userID)
	return err
}

// MySendQuota 是当前这个人的邮箱今天的上限和用量。还没有邮箱时当作不限制。
func (s *Store) MySendQuota() (services.SendQuota, error) {
	var from string
	err := s.db.QueryRow(`SELECT from_email FROM mailboxes WHERE user_id = ?`, s.owner).Scan(&from)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && from == "") {
		return services.SendQuota{}, nil
	}
	if err != nil {
		return services.SendQuota{}, err
	}
	return s.SendQuota(from)
}

// SendQuota 是一个邮箱今天的上限和用量。
func (s *Store) SendQuota(from string) (services.SendQuota, error) {
	return s.sendQuotaAt(from, time.Now())
}

func (s *Store) sendQuotaAt(from string, now time.Time) (services.SendQuota, error) {
	var q services.SendQuota
	addr := normEmail(from)
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM mailbox_sends WHERE address = ? AND at >= ? AND at < ?`,
		addr, services.DayStart(now).Unix(), services.NextDayStart(now).Unix()).Scan(&q.Used); err != nil {
		return q, err
	}
	// 几个人用同一个邮箱时，按最小的上限。自己的那一行总是算上：发到一半换了邮箱，也不会变成不限制。
	rows, err := s.db.Query(`SELECT l.daily_limit, l.warmup_since FROM mailbox_limits l JOIN mailboxes m ON m.user_id = l.user_id
		WHERE l.daily_limit > 0 AND (m.user_id = ?
			OR (LOWER(TRIM(m.from_email)) = ? AND EXISTS (SELECT 1 FROM users u WHERE u.id = m.user_id AND u.status = 'active')))`, s.owner, addr)
	if err != nil {
		return q, err
	}
	type setting struct {
		limit int
		since int64
	}
	var all []setting
	for rows.Next() {
		var x setting
		if err := rows.Scan(&x.limit, &x.since); err != nil {
			rows.Close()
			return q, err
		}
		all = append(all, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return q, err
	}
	for _, x := range all {
		today, day := x.limit, 0
		if x.since > 0 {
			n, err := s.sendDays(addr, time.Unix(x.since, 0), now, x.limit)
			if err != nil {
				return q, err
			}
			day = n + 1
			today = services.WarmupCap(x.limit, day)
		}
		if q.Today == 0 || today < q.Today {
			q.Limit, q.Today, q.WarmupDay = x.limit, today, day
		}
	}
	return q, nil
}

// sendDays 数出从 since 那天到昨天，有几天发过开发信。数到够上限就停。
func (s *Store) sendDays(addr string, since, now time.Time, limit int) (int, error) {
	from, today, days := services.DayStart(since), services.DayStart(now), 0
	for services.WarmupCap(limit, days+1) < limit {
		var at sql.NullInt64
		if err := s.db.QueryRow(`SELECT MIN(at) FROM mailbox_sends WHERE address = ? AND at >= ? AND at < ? AND kind = ?`,
			addr, from.Unix(), today.Unix(), services.SendOutreach).Scan(&at); err != nil {
			return 0, err
		}
		if !at.Valid {
			break
		}
		days++
		from = services.NextDayStart(time.Unix(at.Int64, 0))
	}
	return days, nil
}

// ReserveSend 在发信前记一封。查数量和记录在同一条语句里，几批同时发也不会超。
func (s *Store) ReserveSend(from, kind string) (int64, error) {
	return s.reserveSendAt(from, kind, time.Now())
}

func (s *Store) reserveSendAt(from, kind string, now time.Time) (int64, error) {
	addr, limit := normEmail(from), 0
	if kind == services.SendOutreach {
		q, err := s.sendQuotaAt(from, now)
		if err != nil {
			return 0, err
		}
		limit = q.Today
	}
	res, err := s.db.Exec(`INSERT INTO mailbox_sends (address, kind, at) SELECT ?, ?, ?
		WHERE ? = 0 OR (SELECT COUNT(*) FROM mailbox_sends WHERE address = ? AND at >= ? AND at < ?) < ?`,
		addr, kind, now.Unix(), limit, addr, services.DayStart(now).Unix(), services.NextDayStart(now).Unix(), limit)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if n == 0 {
		return 0, services.ErrDailyLimit
	}
	return res.LastInsertId()
}

// ReleaseSend 退回一个名额，只在确定没发出去时用。
func (s *Store) ReleaseSend(id int64) error {
	_, err := s.db.Exec(`DELETE FROM mailbox_sends WHERE id = ?`, id)
	return err
}

// ReleaseRecipientClaim 把占了位、确定没发的收件人放回待发送。
func (s *Store) ReleaseRecipientClaim(id int64) error {
	_, err := s.db.Exec(`UPDATE recipients SET status = 'pending' WHERE id = ? AND status = 'sending'`, id)
	return err
}

// ReleaseFollowupClaim 去掉跟进信占的位，不算一次失败。
func (s *Store) ReleaseFollowupClaim(recipientID, followupID int64) error {
	_, err := s.db.Exec(`DELETE FROM followup_logs WHERE recipient_id = ? AND followup_id = ? AND status = 'sending'`, recipientID, followupID)
	return err
}

// MarkFollowupHeld 记下这封跟进到上限停下了，今天第一次停下时返回 true。
// 到期的人不用改：没发的下次检查还会取到。
func (s *Store) MarkFollowupHeld(followupID int64, now time.Time) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO followup_limit_holds (followup_id, held_at) VALUES (?, ?)
		ON CONFLICT(followup_id) DO UPDATE SET held_at = excluded.held_at WHERE held_at < ?`,
		followupID, now.Unix(), services.DayStart(now).Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// FollowupsHeldToday 看一轮的自动跟进今天是不是到上限停下了，返回还有几位到期没发。
func (s *Store) FollowupsHeldToday(campaignID int64) (int, error) {
	fs, err := s.ListCampaignFollowups(campaignID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, f := range fs {
		var held int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM followup_limit_holds WHERE followup_id = ? AND held_at >= ?`, f.ID, services.DayStart(time.Now()).Unix()).Scan(&held); err != nil {
			return 0, err
		}
		if held == 0 {
			continue
		}
		rs, err := s.GetEligibleRecipientsForFollowup(f)
		if err != nil {
			return 0, err
		}
		n += len(rs)
	}
	return n, nil
}

// HoldForDailyLimit 在到上限后把一轮剩下的人排到以后，不用用户再点，重启也不丢：
//   - 普通的轮次：整轮排到第二天的同一时间，到点由定时任务接着发；
//   - 按对方习惯时间发的：到点没发的人，从第二天起重新按各自的时间排。
//
// left 是还剩几位，0 表示没有要排的。
func (s *Store) HoldForDailyLimit(campaignID int64, now time.Time) (resume time.Time, left int, err error) {
	var mode string
	if err = s.db.QueryRow(`SELECT COALESCE(schedule_mode, ''), (SELECT COUNT(*) FROM recipients WHERE campaign_id = c.id AND status = 'pending') FROM campaigns c WHERE id = ?`,
		campaignID).Scan(&mode, &left); err != nil || left == 0 {
		return
	}
	if mode == models.ScheduleModeSTO {
		resume, err = s.postponeSTO(campaignID, now)
		return
	}
	resume = services.SameTimeNextDay(now)
	at := formatDateTimeUTC(resume)
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE campaigns SET status = 'scheduled', scheduled_at = ? WHERE id = ? AND status = 'sending'`, at, campaignID); err != nil {
		return
	}
	if _, err = tx.Exec(saveHoldSQL, campaignID, at); err != nil {
		return
	}
	err = tx.Commit()
	return
}

const saveHoldSQL = `INSERT INTO campaign_limit_holds (campaign_id, resume_at) VALUES (?, ?) ON CONFLICT(campaign_id) DO UPDATE SET resume_at = excluded.resume_at`

func (s *Store) postponeSTO(campaignID int64, now time.Time) (time.Time, error) {
	var resume time.Time
	rows, err := s.db.Query(`SELECT id, email FROM recipients WHERE campaign_id = ? AND status = 'pending' AND scheduled_at IS NOT NULL AND scheduled_at <= ? ORDER BY scheduled_at, id`,
		campaignID, formatDateTimeUTC(now))
	if err != nil {
		return resume, err
	}
	var ids []int64
	var emails []string
	for rows.Next() {
		var id int64
		var email string
		if err := rows.Scan(&id, &email); err != nil {
			rows.Close()
			return resume, err
		}
		ids, emails = append(ids, id), append(emails, email)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return resume, err
	}
	plan, err := s.planSTO(emails, services.NextDayStart(now))
	if err != nil {
		return resume, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return resume, err
	}
	defer tx.Rollback()
	for i, id := range ids {
		at := plan[i].ScheduledAt
		if resume.IsZero() || at.Before(resume) {
			resume = at
		}
		if _, err := tx.Exec(`UPDATE recipients SET scheduled_at = ? WHERE id = ? AND status = 'pending'`, formatDateTimeUTC(at), id); err != nil {
			return resume, err
		}
	}
	if _, err := tx.Exec(saveHoldSQL, campaignID, formatDateTimeUTC(resume)); err != nil {
		return resume, err
	}
	return resume, tx.Commit()
}

// LimitHold 是一轮因为到上限停着的情况。
type LimitHold struct {
	Resume time.Time
	Left   int
}

// LimitHolds 返回现在因为到上限停着的轮次。用户改过排期、取消排期或已经接着发的不算。
func (s *Store) LimitHolds() (map[int64]LimitHold, error) {
	rows, err := s.db.Query(`SELECT c.id, h.resume_at, (SELECT COUNT(*) FROM recipients WHERE campaign_id = c.id AND status = 'pending')
		FROM campaign_limit_holds h JOIN campaigns c ON c.id = h.campaign_id
		WHERE CASE WHEN COALESCE(c.schedule_mode, '') = ?
			THEN c.status IN ('scheduled', 'sending') AND h.resume_at > datetime('now')
			ELSE c.status = 'scheduled' AND c.scheduled_at = h.resume_at END`, models.ScheduleModeSTO)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]LimitHold{}
	for rows.Next() {
		var id int64
		var at sql.NullString
		var h LimitHold
		if err := rows.Scan(&id, &at, &h.Left); err != nil {
			return nil, err
		}
		if t := nullStringToTime(at); t != nil && h.Left > 0 {
			h.Resume = *t
			out[id] = h
		}
	}
	return out, rows.Err()
}

// resumeLimitedSends 在启动时调用：分几天发的轮次，正在接着发的时候重启了，马上接着发剩下的，不退回草稿。
// 只动还没发过的人；重启时正在发的那一封已经标成失败，不会再发。
func (s *Store) resumeLimitedSends(now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := formatDateTimeUTC(now)
	if _, err := tx.Exec(`UPDATE campaigns SET status = 'scheduled', scheduled_at = ?
		WHERE status = 'sending' AND id IN (SELECT campaign_id FROM campaign_limit_holds) AND COALESCE(schedule_mode, '') <> ?
		  AND EXISTS (SELECT 1 FROM recipients WHERE campaign_id = campaigns.id AND status = 'pending')`, at, models.ScheduleModeSTO); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE campaign_limit_holds SET resume_at = ? WHERE campaign_id IN (SELECT id FROM campaigns WHERE status = 'scheduled' AND scheduled_at = ?)`, at, at); err != nil {
		return err
	}
	return tx.Commit()
}
