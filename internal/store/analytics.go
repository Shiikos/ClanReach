package store

import (
	"clanreach/internal/services"
	"database/sql"
	"fmt"
	"time"

	"clanreach/internal/models"
)

func (s *Store) GetGlobalAnalytics() (*models.GlobalAnalytics, error) {
	var ga models.GlobalAnalytics
	err := s.db.QueryRow(`
		SELECT
			(SELECT COUNT(*) FROM campaigns),
			COALESCE(SUM(CASE WHEN r.status IN ('sent','read','replied') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN r.first_read_at IS NOT NULL THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN r.status = 'sent' THEN 1 ELSE 0 END), 0)
		FROM recipients r
	`).Scan(&ga.TotalCampaigns, &ga.TotalSent, &ga.TotalRead, &ga.TotalUnread)
	if err != nil {
		return nil, err
	}
	if ga.TotalSent > 0 {
		ga.OverallReadRate = float64(ga.TotalRead) / float64(ga.TotalSent) * 100
	}

	var avgRate sql.NullFloat64
	_ = s.db.QueryRow(`
		SELECT AVG(
			CASE WHEN sent_cnt > 0 THEN read_cnt * 100.0 / sent_cnt ELSE 0 END
		) FROM (
			SELECT
				c.id,
				SUM(CASE WHEN r.status IN ('sent','read','replied') THEN 1 ELSE 0 END) AS sent_cnt,
				SUM(CASE WHEN r.first_read_at IS NOT NULL THEN 1 ELSE 0 END) AS read_cnt
			FROM campaigns c
			LEFT JOIN recipients r ON r.campaign_id = c.id
			GROUP BY c.id
		)
	`).Scan(&avgRate)
	if avgRate.Valid {
		ga.AvgReadRate = avgRate.Float64
	}
	return &ga, nil
}

func (s *Store) ListCampaignAnalytics() ([]models.CampaignAnalytics, error) {
	rows, err := s.db.Query(`
		SELECT
			c.id, c.name, c.subject, c.status, c.created_at,
			COUNT(r.id),
			COALESCE(SUM(CASE WHEN r.status IN ('sent','read','replied') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN r.first_read_at IS NOT NULL THEN 1 ELSE 0 END), 0),
			COALESCE(AVG(CASE WHEN r.first_read_at IS NOT NULL THEN r.read_count END), 0),
			AVG(CASE WHEN r.first_read_at IS NOT NULL AND r.sent_at IS NOT NULL AND r.first_read_at IS NOT NULL
				THEN (julianday(r.first_read_at) - julianday(r.sent_at)) * 1440 END)
		FROM campaigns c
		LEFT JOIN recipients r ON r.campaign_id = c.id
		GROUP BY c.id
		ORDER BY
			CASE WHEN SUM(CASE WHEN r.status IN ('sent','read','replied') THEN 1 ELSE 0 END) > 0
				THEN SUM(CASE WHEN r.first_read_at IS NOT NULL THEN 1 ELSE 0 END) * 1.0 /
					SUM(CASE WHEN r.status IN ('sent','read','replied') THEN 1 ELSE 0 END)
				ELSE 0 END DESC,
			c.id DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.CampaignAnalytics
	for rows.Next() {
		var ca models.CampaignAnalytics
		var createdAt string
		var avgMin sql.NullFloat64
		if err := rows.Scan(
			&ca.ID, &ca.Name, &ca.Subject, &ca.Status, &createdAt,
			&ca.Total, &ca.Sent, &ca.Read, &ca.AvgOpenCount, &avgMin,
		); err != nil {
			return nil, err
		}
		t, _ := time.Parse("2006-01-02 15:04:05", createdAt)
		if t.IsZero() {
			t, _ = time.Parse(time.RFC3339, createdAt)
		}
		loc := services.ScheduleLocation()
		ca.CreatedAt = t.In(loc)
		if ca.Sent > 0 {
			ca.ReadRate = float64(ca.Read) / float64(ca.Sent) * 100
		}
		if avgMin.Valid {
			v := avgMin.Float64
			ca.AvgReadMinutes = &v
		}
		list = append(list, ca)
	}
	return list, rows.Err()
}

func (s *Store) GetCampaignAnalytics(id int64) (*models.CampaignDetailAnalytics, error) {
	list, err := s.ListCampaignAnalytics()
	if err != nil {
		return nil, err
	}
	var base *models.CampaignAnalytics
	for i := range list {
		if list[i].ID == id {
			base = &list[i]
			break
		}
	}
	if base == nil {
		return nil, fmt.Errorf("活动不存在")
	}

	dist, err := s.getOpenDistribution(id)
	if err != nil {
		return nil, err
	}
	timeline, err := s.GetReadTimeline(id)
	if err != nil {
		return nil, err
	}

	return &models.CampaignDetailAnalytics{
		CampaignAnalytics: *base,
		OpenDistribution:  dist,
		Timeline:          timeline,
	}, nil
}

func (s *Store) getOpenDistribution(campaignID int64) (models.OpenDistribution, error) {
	var d models.OpenDistribution
	err := s.db.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN read_count = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN read_count BETWEEN 2 AND 3 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN read_count > 3 THEN 1 ELSE 0 END), 0)
		FROM recipients WHERE campaign_id = ? AND first_read_at IS NOT NULL
	`, campaignID).Scan(&d.Once, &d.TwoThree, &d.More)
	return d, err
}

func (s *Store) GetReadTimeline(campaignID int64) ([]models.ReadTimelinePoint, error) {
	rows, err := s.db.Query(`
		SELECT re.opened_at
		FROM read_events re
		JOIN recipients r ON r.id = re.recipient_id
		WHERE r.campaign_id = ? AND COALESCE(re.kind, 'human') = 'human'
		ORDER BY re.opened_at
	`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	loc := services.ScheduleLocation()
	var list []models.ReadTimelinePoint
	for rows.Next() {
		var openedAt string
		if err := rows.Scan(&openedAt); err != nil {
			return nil, err
		}
		t, ok := parseDateTime(openedAt)
		if !ok {
			continue
		}
		bucket := t.In(loc).Format("2006-01-02 15:00")
		if n := len(list); n > 0 && list[n-1].Bucket == bucket {
			list[n-1].Count++
			continue
		}
		list = append(list, models.ReadTimelinePoint{Bucket: bucket, Count: 1})
	}
	return list, rows.Err()
}

func FormatReadRate(rate float64) string {
	return fmt.Sprintf("%.1f%%", rate)
}

func FormatMinutes(m *float64) string {
	if m == nil {
		return "-"
	}
	if *m < 60 {
		return fmt.Sprintf("%.0f 分钟", *m)
	}
	return fmt.Sprintf("%.1f 小时", *m/60)
}

func (s *Store) SyncDomainProviders(resolver func(domain string) string) error {
	rows, err := s.db.Query(`
		SELECT DISTINCT SUBSTR(email, INSTR(email, '@') + 1) AS domain
		FROM recipients
		WHERE domain NOT IN (SELECT domain FROM domain_providers)
		  AND email LIKE '%@%'
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	var domains []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err == nil && d != "" {
			domains = append(domains, d)
		}
	}
	rows.Close()

	if len(domains) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO domain_providers (domain, provider) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, d := range domains {
		provider := resolver(d)
		if _, err := stmt.Exec(d, provider); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) GetProviderAnalytics() ([]models.ProviderAnalytics, error) {
	rows, err := s.db.Query(`
		SELECT 
			dp.provider,
			COUNT(r.id) AS total_sent,
			SUM(CASE WHEN r.first_read_at IS NOT NULL THEN 1 ELSE 0 END) AS total_read
		FROM recipients r
		JOIN domain_providers dp ON SUBSTR(r.email, INSTR(r.email, '@') + 1) = dp.domain
		WHERE r.status IN ('sent','read','replied')
		GROUP BY dp.provider
		ORDER BY total_sent DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.ProviderAnalytics
	for rows.Next() {
		var pa models.ProviderAnalytics
		if err := rows.Scan(&pa.Provider, &pa.TotalSent, &pa.TotalRead); err != nil {
			return nil, err
		}
		if pa.TotalSent > 0 {
			pa.ReadRate = float64(pa.TotalRead) / float64(pa.TotalSent) * 100
		}
		list = append(list, pa)
	}
	return list, rows.Err()
}
