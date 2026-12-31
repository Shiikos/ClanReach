package store

import "time"

// CallLog 是在客户页打出去的一通电话。
type CallLog struct {
	ID           int64  `json:"id"`
	AccountID    int64  `json:"account_id"`
	ContactID    int64  `json:"contact_id"`
	Label        string `json:"label"`  // 打给谁：联系人名字 / 店铺电话
	Number       string `json:"number"` // +1xxxxxxxxxx
	HiDeckCallID string `json:"hideck_call_id"`
	DeviceID     string `json:"device_id"`
	Status       string `json:"status"` // calling / ringing / connected / completed / missed / rejected / busy / failed
	EndReason    string `json:"end_reason"`
	Error        string `json:"error"`
	StartedAt    string `json:"started_at"` // UTC "2006-01-02 15:04:05"
	AnsweredAt   string `json:"answered_at"`
	EndedAt      string `json:"ended_at"`
	Duration     int    `json:"duration_seconds"`
	Purpose      string `json:"purpose"` // 拨号前写的：这通电话要聊什么
}

func (s *Store) ensureCallLogs() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS call_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		account_id INTEGER NOT NULL DEFAULT 0,
		contact_id INTEGER NOT NULL DEFAULT 0,
		label TEXT NOT NULL DEFAULT '',
		number TEXT NOT NULL DEFAULT '',
		hideck_call_id TEXT NOT NULL DEFAULT '',
		device_id TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'calling',
		end_reason TEXT NOT NULL DEFAULT '',
		error TEXT NOT NULL DEFAULT '',
		started_at TEXT NOT NULL DEFAULT '',
		answered_at TEXT NOT NULL DEFAULT '',
		ended_at TEXT NOT NULL DEFAULT '',
		duration_seconds INTEGER NOT NULL DEFAULT 0
	)`)
	if err != nil {
		return err
	}
	if _, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_call_logs_account ON call_logs(account_id, id)`); err != nil {
		return err
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('call_logs') WHERE name = 'purpose'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		_, err = s.db.Exec(`ALTER TABLE call_logs ADD COLUMN purpose TEXT NOT NULL DEFAULT ''`)
	}
	return err
}

const callLogCols = `id, account_id, contact_id, label, number, hideck_call_id, device_id, status, end_reason, error, started_at, answered_at, ended_at, duration_seconds, purpose`

func scanCallLog(sc interface{ Scan(...any) error }) (CallLog, error) {
	var c CallLog
	err := sc.Scan(&c.ID, &c.AccountID, &c.ContactID, &c.Label, &c.Number, &c.HiDeckCallID, &c.DeviceID,
		&c.Status, &c.EndReason, &c.Error, &c.StartedAt, &c.AnsweredAt, &c.EndedAt, &c.Duration, &c.Purpose)
	return c, err
}

// AddCallLog 记下一通刚拨出的电话，返回记录 id。
func (s *Store) AddCallLog(c CallLog) (int64, error) {
	if err := s.ensureCallLogs(); err != nil {
		return 0, err
	}
	if c.StartedAt == "" {
		c.StartedAt = formatDateTimeUTC(time.Now())
	}
	if c.Status == "" {
		c.Status = "calling"
	}
	res, err := s.db.Exec(`INSERT INTO call_logs (account_id, contact_id, label, number, hideck_call_id, device_id, status, end_reason, error, started_at, purpose, owner_user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.AccountID, c.ContactID, c.Label, c.Number, c.HiDeckCallID, c.DeviceID, c.Status, c.EndReason, c.Error, c.StartedAt, c.Purpose, s.ownerArg())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// GetCallLog 按 id 读一条。
func (s *Store) GetCallLog(id int64) (CallLog, error) {
	if err := s.ensureCallLogs(); err != nil {
		return CallLog{}, err
	}
	return scanCallLog(s.db.QueryRow(`SELECT `+callLogCols+` FROM call_logs WHERE id = ?`, id))
}

// UpdateCallLog 更新状态、接通/结束时间和时长（空字段不覆盖已有值）。
func (s *Store) UpdateCallLog(c CallLog) error {
	if err := s.ensureCallLogs(); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE call_logs SET
		status = CASE WHEN ? <> '' THEN ? ELSE status END,
		end_reason = CASE WHEN ? <> '' THEN ? ELSE end_reason END,
		error = CASE WHEN ? <> '' THEN ? ELSE error END,
		answered_at = CASE WHEN ? <> '' THEN ? ELSE answered_at END,
		ended_at = CASE WHEN ? <> '' THEN ? ELSE ended_at END,
		duration_seconds = CASE WHEN ? > 0 THEN ? ELSE duration_seconds END
		WHERE id = ?`,
		c.Status, c.Status, c.EndReason, c.EndReason, c.Error, c.Error,
		c.AnsweredAt, c.AnsweredAt, c.EndedAt, c.EndedAt, c.Duration, c.Duration, c.ID)
	return err
}

// AccountCallLogs 返回这家店最近的通话，新的在前。
func (s *Store) AccountCallLogs(accountID int64, limit int) ([]CallLog, error) {
	if err := s.ensureCallLogs(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT `+callLogCols+` FROM call_logs WHERE account_id = ? ORDER BY id DESC LIMIT ?`, accountID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallLog
	for rows.Next() {
		c, err := scanCallLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UnfinishedCallLogs 返回还没拿到结束状态的通话（最多 limit 条，用来补同步）。
func (s *Store) UnfinishedCallLogs(limit int) ([]CallLog, error) {
	if err := s.ensureCallLogs(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT `+callLogCols+` FROM call_logs
		WHERE ended_at = '' AND hideck_call_id <> '' AND status IN ('calling','ringing','waiting','connected')
		ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallLog
	for rows.Next() {
		c, err := scanCallLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
