package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"time"
)

const clickSecretKey = "click_secret"

// EnsureClickSecret 返回点击链接的签名密钥，第一次运行时随机生成并保存。
func (s *Store) EnsureClickSecret() (string, error) {
	v, err := s.GetSetting(clickSecretKey)
	if err != nil {
		return "", err
	}
	if v != "" {
		return v, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	v = hex.EncodeToString(b)
	return v, s.SetSetting(clickSecretKey, v)
}

// ClickResult 是一次点击的处理结果。
type ClickResult struct {
	Kind string // human / scanner
	// FirstClick 表示这是这个收件人第一次被确认的点击。
	FirstClick bool
	// CountedAsOpen 表示之前没有打开记录，这次点击同时记为第一次打开。
	CountedAsOpen bool
}

// RecordClick 记录收件人点了信里的链接。真人点击同时说明信被打开过：
// 没有确认打开记录时补上，图片被屏蔽（比如 Outlook 默认不显示图片）的打开也能统计到。
func (s *Store) RecordClick(recipientID int64, target, ip, userAgent string) (ClickResult, error) {
	var res ClickResult
	tx, err := s.db.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	var sentAt sql.NullString
	var clickCount, readCount int
	if err := tx.QueryRow(`SELECT sent_at, COALESCE(click_count, 0), read_count FROM recipients WHERE id = ?`, recipientID).Scan(&sentAt, &clickCount, &readCount); err != nil {
		return res, err
	}
	nowT := time.Now()
	now := formatDateTimeUTC(nowT)
	res.Kind = classifyOpenEvent(ip, userAgent, nullStringToTime(sentAt), nowT, nil)
	if res.Kind == OpenKindPrefetch {
		// 只有 "Mozilla/5.0" 的点击不是苹果预加载（预加载不点链接），按真人算。
		res.Kind = OpenKindHuman
	}

	if _, err := tx.Exec(`INSERT INTO click_events (recipient_id, url, ip, user_agent, kind, clicked_at) VALUES (?, ?, ?, ?, ?, ?)`,
		recipientID, target, ip, userAgent, res.Kind, now); err != nil {
		return res, err
	}
	if res.Kind == OpenKindHuman {
		if _, err := tx.Exec(`UPDATE recipients SET clicked_at = COALESCE(clicked_at, ?), click_count = COALESCE(click_count, 0) + 1 WHERE id = ?`, now, recipientID); err != nil {
			return res, err
		}
		res.FirstClick = clickCount == 0
		if res.FirstClick {
			if _, err := tx.Exec(`UPDATE contacts SET score = `+clampedScoreExpr+`, updated_at = CURRENT_TIMESTAMP WHERE email = (SELECT email FROM recipients WHERE id = ?)`, FirstClickScore, recipientID); err != nil {
				return res, err
			}
		}
		if readCount == 0 {
			res.CountedAsOpen = true
			if _, err := tx.Exec(`UPDATE recipients SET status = CASE WHEN status = 'sent' THEN 'read' ELSE status END, first_read_at = COALESCE(first_read_at, ?), read_count = 1 WHERE id = ?`, now, recipientID); err != nil {
				return res, err
			}
			if _, err := tx.Exec(`UPDATE contacts SET score = `+clampedScoreExpr+`, updated_at = CURRENT_TIMESTAMP WHERE email = (SELECT email FROM recipients WHERE id = ?)`, firstReadScoreBonus, recipientID); err != nil {
				return res, err
			}
		}
	}
	return res, tx.Commit()
}
