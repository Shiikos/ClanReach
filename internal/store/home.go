package store

import (
	"database/sql"
	"time"
)

// HomeStats 是首页顶部的四个数：最近 30 天发出、确认打开、回复和发送失败。
type HomeStats struct {
	Sent    int
	Opened  int
	Replied int
	Failed  int
}

// OpenRate 返回打开率的整数百分比；没发过时返回 -1。
func (h HomeStats) OpenRate() int {
	if h.Sent == 0 {
		return -1
	}
	return h.Opened * 100 / h.Sent
}

// GetHomeStats 统计 since 之后的数据。时间在 Go 里解析，兼容库里不同的时间格式。
func (s *Store) GetHomeStats(since time.Time) (HomeStats, error) {
	var st HomeStats
	rows, err := s.db.Query(`
		SELECT r.status, r.sent_at, r.first_read_at, c.created_at
		FROM recipients r JOIN campaigns c ON c.id = r.campaign_id
		WHERE r.status IN ('sent','read','replied','failed','bounced')`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var sentAt, firstRead, created sql.NullString
		if err := rows.Scan(&status, &sentAt, &firstRead, &created); err != nil {
			return st, err
		}
		sent := nullStringToTime(sentAt)
		switch status {
		case "failed", "bounced":
			when := sent
			if when == nil {
				when = nullStringToTime(created)
			}
			if when != nil && !when.Before(since) {
				st.Failed++
			}
		default:
			if sent == nil || sent.Before(since) {
				continue
			}
			st.Sent++
			if firstRead.Valid || status == "read" || status == "replied" {
				st.Opened++
			}
			if status == "replied" {
				st.Replied++
			}
		}
	}
	return st, rows.Err()
}
