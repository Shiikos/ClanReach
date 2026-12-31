package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"clanreach/internal/attach"
	"clanreach/internal/models"
	"clanreach/internal/secret"
)

const readDedupeWindow = 60 * time.Second

var ErrCampaignSending = errors.New("活动正在发送中，无法删除")

func parseDateTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{
		"2006-01-02 15:04:05",
		time.RFC3339,
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05.999999999-07:00",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil && !t.IsZero() {
			return t, true
		}
	}
	return time.Time{}, false
}

func nullStringToTime(ns sql.NullString) *time.Time {
	if !ns.Valid {
		return nil
	}
	if t, ok := parseDateTime(ns.String); ok {
		return &t
	}
	return nil
}

func formatDateTimeUTC(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05")
}

type Store struct {
	db    *sql.DB
	box   *secret.Box // 加解密邮箱密码和 API 密钥，见 secrets.go
	owner int64       // 以谁的身份工作，见 As
	files *attach.Dir // 附件文件夹，见 attachments.go
}

func New(db *sql.DB) *Store {
	return &Store{db: db}
}

const campaignSelectCols = `id, name, subject, html_body, status, auto_followup, COALESCE(source, 'manual'), scheduled_at, COALESCE(schedule_mode, 'uniform'), sto_start_at, created_at`

func scanCampaign(scanner interface {
	Scan(dest ...interface{}) error
}) (models.Campaign, error) {
	var c models.Campaign
	var createdAt string
	var scheduledAt, stoStartAt sql.NullString
	if err := scanner.Scan(&c.ID, &c.Name, &c.Subject, &c.HTMLBody, &c.Status, &c.AutoFollowup, &c.Source, &scheduledAt, &c.ScheduleMode, &stoStartAt, &createdAt); err != nil {
		return c, err
	}
	if c.ScheduleMode == "" {
		c.ScheduleMode = models.ScheduleModeUniform
	}
	if t, ok := parseDateTime(createdAt); ok {
		c.CreatedAt = t
	}
	c.ScheduledAt = nullStringToTime(scheduledAt)
	c.StoStartAt = nullStringToTime(stoStartAt)
	return c, nil
}

func (s *Store) CreateCampaign(name, subject, htmlBody string, autoFollowup bool, source string) (int64, error) {
	return s.CreateCampaignWithSchedule(name, subject, htmlBody, autoFollowup, source, "draft", nil)
}

func (s *Store) CreateCampaignWithSchedule(name, subject, htmlBody string, autoFollowup bool, source, status string, scheduledAt *time.Time) (int64, error) {
	return s.CreateCampaignScheduled(name, subject, htmlBody, autoFollowup, source, CampaignScheduleOpts{
		Status:       status,
		ScheduleMode: models.ScheduleModeUniform,
		ScheduledAt:  scheduledAt,
	})
}

func (s *Store) AddRecipient(campaignID int64, email, name, token string) error {
	return s.addRecipient(campaignID, email, name, "", token, "")
}

func (s *Store) AddRecipientForAI(campaignID int64, email, name, website, token string) error {
	return s.addRecipient(campaignID, email, name, website, token, models.GenStatusPending)
}

func (s *Store) addRecipient(campaignID int64, email, name, website, token, genStatus string) error {
	_, err := s.db.Exec(
		`INSERT INTO recipients (campaign_id, email, name, website, tracking_token, status, gen_status) VALUES (?, ?, ?, ?, ?, 'pending', ?)`,
		campaignID, email, name, nullIfEmpty(website), token, genStatus,
	)
	return err
}

func nullIfEmpty(s string) interface{} {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func (s *Store) GetCampaign(id int64) (*models.Campaign, error) {
	c, err := scanCampaign(s.db.QueryRow(
		`SELECT `+campaignSelectCols+` FROM campaigns WHERE id = ?`, id,
	))
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) ListCampaigns() ([]models.CampaignWithStats, error) {
	rows, err := s.db.Query(`SELECT ` + campaignSelectCols + ` FROM campaigns ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// 先读完再查统计：连接池只有一个连接时，边读边查会卡死。
	var camps []models.Campaign
	for rows.Next() {
		c, err := scanCampaign(rows)
		if err != nil {
			return nil, err
		}
		camps = append(camps, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	list := make([]models.CampaignWithStats, 0, len(camps))
	for _, c := range camps {
		stats, err := s.GetCampaignStats(c.ID)
		if err != nil {
			return nil, err
		}
		list = append(list, models.CampaignWithStats{Campaign: c, Stats: stats})
	}
	return list, nil
}

func (s *Store) GetCampaignStats(campaignID int64) (models.CampaignStats, error) {
	var st models.CampaignStats
	err := s.db.QueryRow(`
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN status IN ('sent','read','replied') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN first_read_at IS NOT NULL THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'sending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN first_read_at IS NULL AND possible_open_at IS NOT NULL THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN clicked_at IS NOT NULL THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'replied' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'bounced' THEN 1 ELSE 0 END), 0)
		FROM recipients WHERE campaign_id = ?`, campaignID,
	).Scan(&st.Total, &st.Sent, &st.Read, &st.Pending, &st.Sending, &st.Failed, &st.PossiblyRead, &st.Clicked, &st.Replied, &st.Bounced)
	return st, err
}

func scanRecipientFields(row interface {
	Scan(dest ...interface{}) error
}) (models.Recipient, error) {
	var r models.Recipient
	var name, website, sentAt, firstRead, schedAt, htmlBody, genStatus, subject sql.NullString
	if err := row.Scan(&r.ID, &r.CampaignID, &r.Email, &name, &website, &r.TrackingToken,
		&sentAt, &firstRead, &r.ReadCount, &r.Status, &schedAt, &htmlBody, &genStatus, &subject, &r.LastError,
		&r.ToAddr, &r.CC, &r.MessageID); err != nil {
		return r, err
	}
	r.Name = name.String
	r.Website = website.String
	r.SentAt = nullStringToTime(sentAt)
	r.FirstReadAt = nullStringToTime(firstRead)
	r.ScheduledAt = nullStringToTime(schedAt)
	r.HTMLBody = htmlBody.String
	r.GenStatus = genStatus.String
	r.Subject = subject.String
	return r, nil
}

const recipientSelectCols = `id, campaign_id, email, name, website, tracking_token, sent_at, first_read_at, read_count, status, scheduled_at, COALESCE(html_body, ''), COALESCE(gen_status, ''), COALESCE(subject, ''), COALESCE(last_error, ''), COALESCE(to_addr, ''), COALESCE(cc, ''), COALESCE(message_id, '')`

func (s *Store) ListRecipients(campaignID int64) ([]models.Recipient, error) {
	rows, err := s.db.Query(`SELECT `+recipientSelectCols+` FROM recipients WHERE campaign_id = ?`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var recipients []models.Recipient
	for rows.Next() {
		r, err := scanRecipientFields(rows)
		if err != nil {
			return nil, err
		}
		recipients = append(recipients, r)
	}
	return recipients, rows.Err()
}

func (s *Store) GetPendingRecipients(campaignID int64) ([]models.Recipient, error) {
	rows, err := s.db.Query(`SELECT `+recipientSelectCols+` FROM recipients WHERE campaign_id = ? AND status = 'pending'`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var recipients []models.Recipient
	for rows.Next() {
		r, err := scanRecipientFields(rows)
		if err != nil {
			return nil, err
		}
		recipients = append(recipients, r)
	}
	return recipients, rows.Err()
}

func (s *Store) MarkRecipientSent(id int64) error {
	_, err := s.db.Exec(
		`UPDATE recipients SET status = 'sent', sent_at = CURRENT_TIMESTAMP WHERE id = ?`, id)
	return err
}

func (s *Store) UpdateRecipientHTMLBody(id int64, htmlBody, genStatus string) error {
	return s.UpdateRecipientGeneratedContent(id, "", htmlBody, genStatus)
}

func (s *Store) UpdateRecipientGeneratedContent(id int64, subject, htmlBody, genStatus string) error {
	switch genStatus {
	case models.GenStatusFailed, models.GenStatusSkipped:
		_, err := s.db.Exec(
			`UPDATE recipients SET subject = ?, html_body = ?, gen_status = ?, status = 'skipped' WHERE id = ?`,
			nullIfEmpty(subject), htmlBody, genStatus, id,
		)
		return err
	default:
		_, err := s.db.Exec(
			`UPDATE recipients SET subject = ?, html_body = ?, gen_status = ? WHERE id = ?`,
			nullIfEmpty(subject), htmlBody, genStatus, id,
		)
		return err
	}
}

func (s *Store) CountRecipientsByGenStatus(campaignID int64, genStatus string) (int, error) {
	var n int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM recipients WHERE campaign_id = ? AND COALESCE(gen_status, '') = ?`,
		campaignID, genStatus,
	).Scan(&n)
	return n, err
}

func (s *Store) CountRecipientGenStats(campaignID int64) (pending, ready, failed, skipped int, err error) {
	err = s.db.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN COALESCE(gen_status, '') = 'pending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(gen_status, '') = 'ready' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(gen_status, '') = 'failed' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(gen_status, '') = 'skipped' THEN 1 ELSE 0 END), 0)
		FROM recipients WHERE campaign_id = ?`, campaignID,
	).Scan(&pending, &ready, &failed, &skipped)
	return
}

func (s *Store) UpdateCampaignStatus(id int64, status string) error {
	_, err := s.db.Exec(`UPDATE campaigns SET status = ? WHERE id = ?`, status, id)
	return err
}

func (s *Store) SetCampaignSchedule(id int64, scheduledAt time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`
		UPDATE campaigns SET status = 'scheduled', scheduled_at = ?, schedule_mode = ?, sto_start_at = NULL
		WHERE id = ? AND status IN ('draft', 'scheduled')
	`, formatDateTimeUTC(scheduledAt), models.ScheduleModeUniform, id)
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
	return tx.Commit()
}

func (s *Store) ClearCampaignSchedule(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`
		UPDATE campaigns SET status = 'draft', scheduled_at = NULL, sto_start_at = NULL, schedule_mode = ?
		WHERE id = ? AND status = 'scheduled'
	`, models.ScheduleModeUniform, id)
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
	return tx.Commit()
}

func (s *Store) ClearScheduleOnSend(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE campaigns SET scheduled_at = NULL, sto_start_at = NULL, schedule_mode = ? WHERE id = ?`, models.ScheduleModeUniform, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE recipients SET scheduled_at = NULL WHERE campaign_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetDueScheduledCampaigns() ([]models.Campaign, error) {
	rows, err := s.db.Query(`
		SELECT `+campaignSelectCols+`
		FROM campaigns
		WHERE status = 'scheduled'
		  AND scheduled_at IS NOT NULL
		  AND scheduled_at <= datetime('now')
		  AND COALESCE(schedule_mode, 'uniform') = ?
		ORDER BY scheduled_at ASC
	`, models.ScheduleModeUniform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Campaign
	for rows.Next() {
		c, err := scanCampaign(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Store) ClaimScheduledCampaign(id int64) (bool, error) {
	res, err := s.db.Exec(`
		UPDATE campaigns SET status = 'sending', scheduled_at = NULL
		WHERE id = ? AND status = 'scheduled' AND scheduled_at IS NOT NULL AND scheduled_at <= datetime('now')
		  AND COALESCE(schedule_mode, 'uniform') = ?
	`, id, models.ScheduleModeUniform)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Store) UpdateCampaign(id int64, name, subject, htmlBody string, autoFollowup bool) error {
	res, err := s.db.Exec(
		`UPDATE campaigns SET name = ?, subject = ?, html_body = ?, auto_followup = ? WHERE id = ?`,
		name, subject, htmlBody, autoFollowup, id,
	)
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
	return nil
}

func (s *Store) DeleteCampaign(id int64) error {
	campaign, err := s.GetCampaign(id)
	if err != nil {
		return err
	}
	if campaign.Status == "sending" {
		return ErrCampaignSending
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		DELETE FROM read_events WHERE recipient_id IN (
			SELECT id FROM recipients WHERE campaign_id = ?
		)`, id)
	if err != nil {
		return err
	}

	_, err = tx.Exec(`
		DELETE FROM followup_logs WHERE recipient_id IN (
			SELECT id FROM recipients WHERE campaign_id = ?
		) OR followup_id IN (
			SELECT id FROM campaign_followups WHERE campaign_id = ?
		)`, id, id)
	if err != nil {
		return err
	}

	_, err = tx.Exec(`DELETE FROM campaign_followups WHERE campaign_id = ?`, id)
	if err != nil {
		return err
	}

	_, err = tx.Exec(`DELETE FROM recipients WHERE campaign_id = ?`, id)
	if err != nil {
		return err
	}

	res, err := tx.Exec(`DELETE FROM campaigns WHERE id = ?`, id)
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
	return tx.Commit()
}

func (s *Store) GetRecipientByToken(token string) (*models.Recipient, error) {
	row := s.db.QueryRow(`SELECT `+recipientSelectCols+` FROM recipients WHERE tracking_token = ?`, token)
	r, err := scanRecipientFields(row)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// OpenResult 是一次追踪像素加载的处理结果。
type OpenResult struct {
	Recorded bool   // false 表示和上一次加载太近，被去重
	Kind     string // human / prefetch / scanner / self，见 open_quality.go
	// FirstConfirmed 表示这是这封信第一次被真人打开（意向分只在这时加）。
	FirstConfirmed bool
	// FirstPossible 表示这是第一次「可能打开」（意向分 +2）。
	FirstPossible bool
}

func (s *Store) RecordRead(recipientID int64, ip, userAgent string) (bool, error) {
	res, err := s.RecordOpen(recipientID, ip, userAgent)
	return res.Recorded, err
}

// RecordOpen 记录一次追踪像素加载，并按类型更新收件人的打开状态。
func (s *Store) RecordOpen(recipientID int64, ip, userAgent string) (OpenResult, error) {
	var res OpenResult
	tx, err := s.db.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	var lastOpened sql.NullString
	err = tx.QueryRow(
		`SELECT opened_at FROM read_events WHERE recipient_id = ? ORDER BY id DESC LIMIT 1`,
		recipientID,
	).Scan(&lastOpened)
	if err != nil && err != sql.ErrNoRows {
		return res, err
	}
	if lastOpened.Valid {
		if t, ok := parseDateTime(lastOpened.String); ok && time.Since(t) < readDedupeWindow {
			return res, nil
		}
	}

	var readCount int
	var sentAtRaw, possibleAt sql.NullString
	if err := tx.QueryRow(`SELECT read_count, sent_at, possible_open_at FROM recipients WHERE id = ?`, recipientID).Scan(&readCount, &sentAtRaw, &possibleAt); err != nil {
		return res, err
	}

	// 这个 IP 算上这次，打开过的不同收件人是否已达到「自己这边」的门槛。
	selfIPs := map[string]bool{}
	if ip != "" && !isMailProxyUA(userAgent) {
		var others int
		if err := tx.QueryRow(`
			SELECT COUNT(DISTINCT recipient_id) FROM read_events
			WHERE ip = ? AND recipient_id <> ?
			  AND COALESCE(user_agent, '') <> 'Mozilla/5.0'
			  AND LOWER(COALESCE(user_agent, '')) NOT LIKE '%googleimageproxy%'
			  AND LOWER(COALESCE(user_agent, '')) NOT LIKE '%yahoomailproxy%'`, ip, recipientID).Scan(&others); err != nil {
			return res, err
		}
		if others+1 >= selfIPRecipientThreshold {
			selfIPs[ip] = true
		}
	}

	nowT := time.Now()
	now := formatDateTimeUTC(nowT)
	res.Kind = classifyOpenEvent(ip, userAgent, nullStringToTime(sentAtRaw), nowT, selfIPs)

	err = nil
	switch res.Kind {
	case OpenKindHuman:
		if readCount == 0 {
			// 只有「已发送」会变成「已读」；已回复、退信等状态更重要，不能被打开记录覆盖。
			_, err = tx.Exec(
				`UPDATE recipients SET status = CASE WHEN status = 'sent' THEN 'read' ELSE status END, first_read_at = ?, read_count = 1 WHERE id = ?`,
				now, recipientID,
			)
			if err == nil {
				_, err = tx.Exec(`UPDATE contacts SET score = `+clampedScoreExpr+`, updated_at = CURRENT_TIMESTAMP WHERE email = (SELECT email FROM recipients WHERE id = ?)`, firstReadScoreBonus, recipientID)
			}
			res.FirstConfirmed = true
		} else {
			_, err = tx.Exec(`UPDATE recipients SET read_count = read_count + 1 WHERE id = ?`, recipientID)
		}
	case OpenKindPrefetch:
		_, err = tx.Exec(`UPDATE recipients SET possible_open_at = COALESCE(possible_open_at, ?) WHERE id = ?`, now, recipientID)
		if err == nil && !possibleAt.Valid && readCount == 0 {
			_, err = tx.Exec(`UPDATE contacts SET score = `+clampedScoreExpr+`, updated_at = CURRENT_TIMESTAMP WHERE email = (SELECT email FROM recipients WHERE id = ?)`, PossibleOpenScore, recipientID)
			res.FirstPossible = true
		}
	}
	if err != nil {
		return res, err
	}

	if _, err := tx.Exec(
		`INSERT INTO read_events (recipient_id, ip, user_agent, opened_at, kind) VALUES (?, ?, ?, ?, ?)`,
		recipientID, ip, userAgent, now, res.Kind,
	); err != nil {
		return res, err
	}
	res.Recorded = true
	return res, tx.Commit()
}

func (s *Store) InsertReadEvent(recipientID int64, openedAt time.Time, ip, userAgent string) error {
	_, err := s.db.Exec(
		`INSERT INTO read_events (recipient_id, ip, user_agent, opened_at) VALUES (?, ?, ?, ?)`,
		recipientID, ip, userAgent, formatDateTimeUTC(openedAt),
	)
	return err
}

func (s *Store) GetCampaignWithStats(id int64) (*models.CampaignWithStats, error) {
	c, err := s.GetCampaign(id)
	if err != nil {
		return nil, err
	}
	stats, err := s.GetCampaignStats(id)
	if err != nil {
		return nil, err
	}
	return &models.CampaignWithStats{Campaign: *c, Stats: stats}, nil
}

// ReplyRate 是回复人数占已发出人数的比例，是最可靠的效果指标。
func ReplyRate(stats models.CampaignStats) string {
	if stats.Sent == 0 {
		return "0%"
	}
	return fmt.Sprintf("%.1f%%", float64(stats.Replied)/float64(stats.Sent)*100)
}

func ReadRate(stats models.CampaignStats) string {
	if stats.Sent == 0 {
		return "0%"
	}
	pct := float64(stats.Read) / float64(stats.Sent) * 100
	return fmt.Sprintf("%.1f%%", pct)
}

// DB 返回底层连接，给登录服务和测试用。
func (s *Store) DB() *sql.DB { return s.db }
