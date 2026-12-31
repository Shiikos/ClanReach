package store

import (
	"database/sql"
	"strings"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

// CampaignScheduleOpts describes how a campaign should be scheduled.
type CampaignScheduleOpts struct {
	Status       string
	ScheduleMode string
	ScheduledAt  *time.Time
	StoStartAt   *time.Time
	// SendNow 表示建好后马上排到现在发送（新建向导的「马上发」）。
	SendNow bool
}

// STOPreviewRow is one recipient's computed STO slot for preview API.
type STOPreviewRow struct {
	Email       string    `json:"email"`
	STOHour     int       `json:"sto_hour"`
	SampleCount int       `json:"sample_count"`
	ScheduledAt time.Time `json:"scheduled_at"`
	IsDefault   bool      `json:"is_default"`
	// Basis 是定时间的依据：habit / local / default；Timezone 是按当地时间时用的时区。
	Basis    string `json:"basis"`
	Timezone string `json:"timezone,omitempty"`
}

func (s *Store) CreateCampaignScheduled(name, subject, htmlBody string, autoFollowup bool, source string, opts CampaignScheduleOpts) (int64, error) {
	if source == "" {
		source = "manual"
	}
	if opts.Status == "" {
		opts.Status = "draft"
	}
	if opts.ScheduleMode == "" {
		opts.ScheduleMode = models.ScheduleModeUniform
	}

	var sched, stoStart interface{}
	if opts.ScheduledAt != nil && !opts.ScheduledAt.IsZero() {
		sched = formatDateTimeUTC(*opts.ScheduledAt)
	}
	if opts.StoStartAt != nil && !opts.StoStartAt.IsZero() {
		stoStart = formatDateTimeUTC(*opts.StoStartAt)
	}

	res, err := s.db.Exec(`
		INSERT INTO campaigns (name, subject, html_body, status, auto_followup, source, scheduled_at, schedule_mode, sto_start_at, owner_user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, name, subject, htmlBody, opts.Status, autoFollowup, source, sched, opts.ScheduleMode, stoStart, s.ownerArg())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) GetOpenTimesByEmail(email string, since time.Time) ([]time.Time, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	rows, err := s.db.Query(`
		SELECT re.opened_at
		FROM read_events re
		INNER JOIN recipients r ON r.id = re.recipient_id
		WHERE LOWER(TRIM(r.email)) = ?
		  AND re.opened_at >= ?
		  AND COALESCE(re.kind, 'human') = 'human'
		ORDER BY re.opened_at ASC
	`, email, formatDateTimeUTC(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []time.Time
	for rows.Next() {
		var openedAt string
		if err := rows.Scan(&openedAt); err != nil {
			return nil, err
		}
		if t, ok := parseDateTime(openedAt); ok {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetSTOHourForEmail(email string) (hour int, sampleCount int, err error) {
	since := services.STOLookbackSince(time.Now())
	opens, err := s.GetOpenTimesByEmail(email, since)
	if err != nil {
		return 0, 0, err
	}
	sampleCount = len(opens)
	hour = services.ComputeSTOHour(opens)
	if sampleCount < services.STOMinOpens {
		hour = services.STODefaultHour()
	}
	_, _ = s.db.Exec(`
		UPDATE contacts SET sto_hour = ?, sto_computed_at = CURRENT_TIMESTAMP
		WHERE LOWER(TRIM(email)) = LOWER(TRIM(?))
	`, hour, email)
	return hour, sampleCount, nil
}

// STO 发送时间的依据。
const (
	STOBasisHabit   = "habit"   // 过去至少打开 2 次，按最常打开的钟点
	STOBasisLocal   = "local"   // 没有习惯，按店铺所在地工作日上午 9–11 点
	STOBasisDefault = "default" // 没有习惯也不知道在哪，用 services.STODefaultHour
)

// storeLocationForEmail 找这个邮箱所在店铺的时区（按国家、州、地址猜）。
func (s *Store) storeLocationForEmail(email string) *time.Location {
	var country, state, address sql.NullString
	err := s.db.QueryRow(`
		SELECT a.country, a.state, a.address
		FROM contacts c INNER JOIN accounts a ON a.id = c.account_id
		WHERE LOWER(TRIM(c.email)) = LOWER(TRIM(?))
		LIMIT 1
	`, email).Scan(&country, &state, &address)
	if err != nil {
		return nil
	}
	return services.GuessTimezone(country.String, state.String, address.String)
}

type stoPlan struct {
	STOPreviewRow
	base   time.Time
	window time.Duration
}

// planSTO 给每个邮箱定发送时间：有习惯按习惯，没有按当地上午，都没有按默认；
// 落在同一时间段的再均匀错开。
func (s *Store) planSTO(emails []string, stoStart time.Time) ([]STOPreviewRow, error) {
	plans := make([]stoPlan, 0, len(emails))
	for _, email := range emails {
		hour, samples, err := s.GetSTOHourForEmail(email)
		if err != nil {
			return nil, err
		}
		p := stoPlan{STOPreviewRow: STOPreviewRow{Email: email, STOHour: hour, SampleCount: samples}}
		switch {
		case samples >= services.STOMinOpens:
			p.Basis = STOBasisHabit
			p.base, p.window = services.STOScheduledAt(stoStart, hour), time.Hour
		default:
			if loc := s.storeLocationForEmail(email); loc != nil {
				p.Basis = STOBasisLocal
				p.Timezone = loc.String()
				p.base, p.window = services.STOLocalWindow(stoStart, loc)
			} else {
				p.Basis = STOBasisDefault
				p.base, p.window = services.STOScheduledAt(stoStart, services.STODefaultHour()), time.Hour
			}
		}
		p.IsDefault = p.Basis == STOBasisDefault
		plans = append(plans, p)
	}

	type key struct {
		at     int64
		window time.Duration
	}
	total := map[key]int{}
	for _, p := range plans {
		total[key{p.base.Unix(), p.window}]++
	}
	seen := map[key]int{}
	out := make([]STOPreviewRow, 0, len(plans))
	for _, p := range plans {
		k := key{p.base.Unix(), p.window}
		row := p.STOPreviewRow
		row.ScheduledAt = services.STOSpread(p.base, p.window, seen[k], total[k])
		seen[k]++
		if row.Basis != STOBasisHabit {
			row.STOHour = row.ScheduledAt.In(services.ScheduleLocation()).Hour()
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *Store) PreviewSTOSchedule(emails []string, stoStart time.Time) ([]STOPreviewRow, error) {
	return s.planSTO(emails, stoStart)
}

func (s *Store) AssignRecipientSTOSchedule(campaignID int64, stoStart time.Time) error {
	recipients, err := s.GetPendingRecipients(campaignID)
	if err != nil {
		return err
	}
	emails := make([]string, 0, len(recipients))
	for _, r := range recipients {
		emails = append(emails, r.Email)
	}
	rows, err := s.planSTO(emails, stoStart)
	if err != nil {
		return err
	}
	for i, r := range recipients {
		if _, err := s.db.Exec(
			`UPDATE recipients SET scheduled_at = ? WHERE id = ?`,
			formatDateTimeUTC(rows[i].ScheduledAt), r.ID,
		); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) SetCampaignSTOSchedule(id int64, stoStart time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`
		UPDATE campaigns SET
			status = 'scheduled',
			schedule_mode = ?,
			sto_start_at = ?,
			scheduled_at = ?
		WHERE id = ? AND status IN ('draft', 'scheduled')
	`, models.ScheduleModeSTO, formatDateTimeUTC(stoStart), formatDateTimeUTC(stoStart), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}

	if _, err := tx.Exec(`UPDATE recipients SET scheduled_at = NULL WHERE campaign_id = ?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.AssignRecipientSTOSchedule(id, stoStart)
}

func (s *Store) GetDueSTORecipients(limit int) ([]services.RecipientWithCampaignRow, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT r.id, r.campaign_id, r.email, r.name, r.website, r.tracking_token,
			r.sent_at, r.first_read_at, r.read_count, r.status, r.scheduled_at,
			COALESCE(r.html_body, ''), COALESCE(r.gen_status, ''), COALESCE(r.subject, ''),
			c.subject, c.html_body
		FROM recipients r
		INNER JOIN campaigns c ON c.id = r.campaign_id
		WHERE COALESCE(c.schedule_mode, 'uniform') = ?
		  AND c.status IN ('scheduled', 'sending')
		  AND r.status = 'pending'
		  AND r.scheduled_at IS NOT NULL
		  AND r.scheduled_at <= datetime('now')
		  -- 负责人停用或没有邮箱的先不取，免得占着名额挡住别人的
		  AND (c.owner_user_id IS NULL OR EXISTS (SELECT 1 FROM users u JOIN mailboxes m ON m.user_id = u.id
			WHERE u.id = c.owner_user_id AND u.status = 'active' AND m.smtp_host != ''))
		ORDER BY r.scheduled_at ASC
		LIMIT ?
	`, models.ScheduleModeSTO, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []services.RecipientWithCampaignRow
	for rows.Next() {
		item, err := scanRecipientWithCampaign(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func scanRecipientWithCampaign(row interface {
	Scan(dest ...interface{}) error
}) (services.RecipientWithCampaignRow, error) {
	var item services.RecipientWithCampaignRow
	var name, website, sentAt, firstRead, schedAt, recipientBody, genStatus, recipientSubject sql.NullString
	var campaignSubject, campaignBody string
	if err := row.Scan(
		&item.Recipient.ID, &item.Recipient.CampaignID, &item.Recipient.Email, &name, &website,
		&item.Recipient.TrackingToken, &sentAt, &firstRead, &item.Recipient.ReadCount, &item.Recipient.Status, &schedAt,
		&recipientBody, &genStatus, &recipientSubject, &campaignSubject, &campaignBody,
	); err != nil {
		return item, err
	}
	item.Recipient.Name = name.String
	item.Recipient.Website = website.String
	item.Recipient.SentAt = nullStringToTime(sentAt)
	item.Recipient.FirstReadAt = nullStringToTime(firstRead)
	item.Recipient.ScheduledAt = nullStringToTime(schedAt)
	item.Recipient.HTMLBody = recipientBody.String
	item.Recipient.GenStatus = genStatus.String
	item.Recipient.Subject = recipientSubject.String
	if item.Recipient.Subject != "" {
		item.Subject = item.Recipient.Subject
	} else {
		item.Subject = campaignSubject
	}
	if item.Recipient.HTMLBody != "" {
		item.HTMLBody = item.Recipient.HTMLBody
	} else {
		item.HTMLBody = campaignBody
	}
	return item, nil
}

func (s *Store) MarkCampaignSendingIfNeeded(campaignID int64) error {
	_, err := s.db.Exec(`
		UPDATE campaigns SET status = 'sending'
		WHERE id = ? AND status = 'scheduled' AND COALESCE(schedule_mode, 'uniform') = ?
	`, campaignID, models.ScheduleModeSTO)
	return err
}

func (s *Store) CountPendingRecipients(campaignID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM recipients WHERE campaign_id = ? AND status = 'pending'`, campaignID).Scan(&n)
	return n, err
}

func (s *Store) FinalizeCampaignIfDone(campaignID int64) error {
	n, err := s.CountPendingRecipients(campaignID)
	if err != nil {
		return err
	}
	if n == 0 {
		return s.UpdateCampaignStatus(campaignID, "sent")
	}
	return nil
}

func (s *Store) ClearRecipientSchedules(campaignID int64) error {
	_, err := s.db.Exec(`UPDATE recipients SET scheduled_at = NULL WHERE campaign_id = ?`, campaignID)
	return err
}
