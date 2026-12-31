package store

import (
	"strings"
	"time"
)

// SaveResearchReport 存下这家店最近一次的完整调研报告。
func (s *Store) SaveResearchReport(accountID int64, report string) error {
	_, err := s.db.Exec(`UPDATE accounts SET research_report = ?, research_at = ? WHERE id = ?`,
		strings.TrimSpace(report), time.Now().UTC().Format("2006-01-02 15:04:05"), accountID)
	return err
}

// ResearchReport 返回这家店存下的调研报告和调研时间（UTC）；没调研过时 report 为空。
func (s *Store) ResearchReport(accountID int64) (report string, at time.Time) {
	var raw string
	_ = s.db.QueryRow(`SELECT COALESCE(research_report, ''), COALESCE(research_at, '') FROM accounts WHERE id = ?`, accountID).Scan(&report, &raw)
	if raw != "" {
		at, _ = time.Parse("2006-01-02 15:04:05", raw)
	}
	return report, at
}

// ResearchForEmail 按邮箱找到这家店的调研报告（这个人在哪家店，就用哪家店的）。
func (s *Store) ResearchForEmail(email string) string {
	var report string
	_ = s.db.QueryRow(`SELECT COALESCE(a.research_report, '') FROM contacts ct JOIN accounts a ON a.id = ct.account_id
		WHERE LOWER(TRIM(ct.email)) = LOWER(TRIM(?)) LIMIT 1`, email).Scan(&report)
	return report
}
