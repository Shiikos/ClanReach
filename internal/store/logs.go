package store

import (
	"clanreach/internal/models"
)

func (s *Store) AddSystemLog(level, source, message string) error {
	_, err := s.db.Exec(`INSERT INTO system_logs (level, source, message) VALUES (?, ?, ?)`, level, source, message)
	return err
}

func (s *Store) GetSystemLogs(limit int) ([]models.SystemLog, error) {
	rows, err := s.db.Query(`
		SELECT id, level, source, message, created_at
		FROM system_logs
		ORDER BY created_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []models.SystemLog
	for rows.Next() {
		var l models.SystemLog
		var createdAt string
		if err := rows.Scan(&l.ID, &l.Level, &l.Source, &l.Message, &createdAt); err != nil {
			return nil, err
		}
		if t, ok := parseDateTime(createdAt); ok {
			l.CreatedAt = t
		}
		logs = append(logs, l)
	}
	return logs, nil
}
