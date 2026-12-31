package store

import "time"

// CallTranscriptLine 是通话助手认出来的对方的一句话（只有对方说的）。
type CallTranscriptLine struct {
	ID        int64  `json:"id"`
	CallLogID int64  `json:"call_log_id"`
	AccountID int64  `json:"account_id"`
	Seq       int    `json:"seq"`
	AtMs      int64  `json:"at_ms"`
	Text      string `json:"text"`
	Trans     string `json:"trans"`
	Lang      string `json:"lang"`
	Trans2    string `json:"trans2"` // 中英以外的语言再给一份英文
	Who       string `json:"who"`    // them 对方 / me 我
	CreatedAt string `json:"created_at"`
}

func (s *Store) ensureCallTranscripts() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS call_transcripts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		call_log_id INTEGER NOT NULL DEFAULT 0,
		account_id INTEGER NOT NULL DEFAULT 0,
		seq INTEGER NOT NULL DEFAULT 0,
		at_ms INTEGER NOT NULL DEFAULT 0,
		text TEXT NOT NULL DEFAULT '',
		trans TEXT NOT NULL DEFAULT '',
		lang TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT ''
	)`)
	if err != nil {
		return err
	}
	if _, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_call_transcripts_log ON call_transcripts(call_log_id, seq)`); err != nil {
		return err
	}
	// 后加的列：谁说的（早先只转写对方，空着就是对方）、中英以外语言的英文翻译。
	for _, col := range []struct{ name, def string }{
		{"who", `TEXT NOT NULL DEFAULT 'them'`},
		{"trans2", `TEXT NOT NULL DEFAULT ''`},
	} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('call_transcripts') WHERE name = ?`, col.name).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := s.db.Exec(`ALTER TABLE call_transcripts ADD COLUMN ` + col.name + ` ` + col.def); err != nil {
				return err
			}
		}
	}
	return nil
}

// AddCallTranscriptLine 存一句。
func (s *Store) AddCallTranscriptLine(l CallTranscriptLine) error {
	if err := s.ensureCallTranscripts(); err != nil {
		return err
	}
	if l.CreatedAt == "" {
		l.CreatedAt = formatDateTimeUTC(time.Now())
	}
	_, err := s.db.Exec(`INSERT INTO call_transcripts (call_log_id, account_id, seq, at_ms, text, trans, trans2, lang, who, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, l.CallLogID, l.AccountID, l.Seq, l.AtMs, l.Text, l.Trans, l.Trans2, l.Lang, firstNonEmpty(l.Who, "them"), l.CreatedAt)
	return err
}

// CallTranscript 返回一通电话的文字稿，按说话先后。
func (s *Store) CallTranscript(callLogID int64) ([]CallTranscriptLine, error) {
	if err := s.ensureCallTranscripts(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id, call_log_id, account_id, seq, at_ms, text, trans, trans2, lang, who, created_at
		FROM call_transcripts WHERE call_log_id = ? ORDER BY at_ms, seq, id`, callLogID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallTranscriptLine
	for rows.Next() {
		var l CallTranscriptLine
		if err := rows.Scan(&l.ID, &l.CallLogID, &l.AccountID, &l.Seq, &l.AtMs, &l.Text, &l.Trans, &l.Trans2, &l.Lang, &l.Who, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// CallLogsWithTranscript 返回这些通话里哪些有文字稿。
func (s *Store) CallLogsWithTranscript(accountID int64) map[int64]bool {
	out := map[int64]bool{}
	if err := s.ensureCallTranscripts(); err != nil {
		return out
	}
	rows, err := s.db.Query(`SELECT DISTINCT call_log_id FROM call_transcripts WHERE account_id = ?`, accountID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	return out
}
