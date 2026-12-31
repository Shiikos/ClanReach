package store

import (
	"database/sql"
	"strings"
	"time"
)

// 打开记录分类。追踪像素被加载不等于有人看了信：
//
//	human    真人打开（包括 Gmail / Yahoo 的图片代理，它们在用户打开邮件时才去取图）
//	prefetch 苹果「邮件隐私保护」在后台预先加载，用户不一定看了，算「可能打开」
//	scanner  安全扫描、脚本，或者发出后几秒内就出现的加载，不算打开
//	self     自己这边（发件人在 Foxmail、已发送里查看）打开，不算打开
//
// 只有 human 记录算「确认打开」：它决定 first_read_at、read_count、status=read、意向分，
// 也是 STO 最佳发送时间和打开时间线的依据。
const (
	OpenKindHuman    = "human"
	OpenKindPrefetch = "prefetch"
	OpenKindScanner  = "scanner"
	OpenKindSelf     = "self"
)

// 同一个 IP 打开过这么多不同收件人的信，就认为是自己这边（公司网络、发件人自己的邮箱客户端）。
// 群发的客户分散在各地，几乎不会共用一个出口 IP；邮件代理（Gmail、Yahoo、苹果）不受此规则影响。
const selfIPRecipientThreshold = 5

// 发出后这么短时间内的加载，几乎都是收件服务器的安全扫描。
const scannerWindowAfterSend = 10 * time.Second

var scannerUAMarkers = []string{
	"bot", "crawler", "spider", "python", "curl", "wget", "go-http-client", "java/", "okhttp",
	"got (", "axios", "node-fetch", "headless", "barracuda", "mimecast", "proofpoint",
	"symantec", "forcepoint", "trendmicro", "sophos", "fortinet", "cisco", "ironport", "zscaler",
}

func isMailProxyUA(ua string) bool {
	l := strings.ToLower(ua)
	return strings.Contains(l, "googleimageproxy") || strings.Contains(l, "yahoomailproxy") || strings.TrimSpace(ua) == "Mozilla/5.0"
}

// classifyOpenEvent 判断一次加载是什么。selfIPs 是已知的自己这边的 IP。
func classifyOpenEvent(ip, ua string, sentAt *time.Time, openedAt time.Time, selfIPs map[string]bool) string {
	trimmed := strings.TrimSpace(ua)
	lower := strings.ToLower(trimmed)
	if trimmed == "" {
		return OpenKindScanner
	}
	for _, m := range scannerUAMarkers {
		if strings.Contains(lower, m) {
			return OpenKindScanner
		}
	}
	// 苹果邮件隐私保护：UA 只有 "Mozilla/5.0"，从苹果的代理出口加载。
	if trimmed == "Mozilla/5.0" {
		return OpenKindPrefetch
	}
	if !isMailProxyUA(trimmed) && selfIPs[ip] {
		return OpenKindSelf
	}
	if sentAt != nil && !sentAt.IsZero() && openedAt.Sub(*sentAt) >= 0 && openedAt.Sub(*sentAt) < scannerWindowAfterSend {
		return OpenKindScanner
	}
	return OpenKindHuman
}

// selfIPSet 找出打开过很多不同收件人邮件的 IP（不含邮件代理）。
func selfIPSet(q interface {
	Query(string, ...interface{}) (*sql.Rows, error)
}) (map[string]bool, error) {
	rows, err := q.Query(`
		SELECT ip FROM read_events
		WHERE COALESCE(ip, '') <> ''
		  AND COALESCE(user_agent, '') <> 'Mozilla/5.0'
		  AND LOWER(COALESCE(user_agent, '')) NOT LIKE '%googleimageproxy%'
		  AND LOWER(COALESCE(user_agent, '')) NOT LIKE '%yahoomailproxy%'
		GROUP BY ip
		HAVING COUNT(DISTINCT recipient_id) >= ?`, selfIPRecipientThreshold)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var ip string
		if err := rows.Scan(&ip); err != nil {
			return nil, err
		}
		out[ip] = true
	}
	return out, rows.Err()
}

// RecomputeOpenQuality 按上面的规则重新给所有打开记录分类，并重算每个收件人的打开状态。
// 启动时运行一次，修正历史数据；之后新的打开在 RecordRead 里实时分类。
func (s *Store) RecomputeOpenQuality() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	selfIPs, err := selfIPSet(tx)
	if err != nil {
		return err
	}

	type ev struct {
		id       int64
		ip, ua   string
		sentAt   *time.Time
		openedAt time.Time
	}
	rows, err := tx.Query(`
		SELECT e.id, COALESCE(e.ip, ''), COALESCE(e.user_agent, ''), r.sent_at, e.opened_at
		FROM read_events e JOIN recipients r ON r.id = e.recipient_id`)
	if err != nil {
		return err
	}
	var evs []ev
	for rows.Next() {
		var e ev
		var sent, opened sql.NullString
		if err := rows.Scan(&e.id, &e.ip, &e.ua, &sent, &opened); err != nil {
			rows.Close()
			return err
		}
		e.sentAt = nullStringToTime(sent)
		if t := nullStringToTime(opened); t != nil {
			e.openedAt = *t
		}
		evs = append(evs, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range evs {
		kind := classifyOpenEvent(e.ip, e.ua, e.sentAt, e.openedAt, selfIPs)
		if _, err := tx.Exec(`UPDATE read_events SET kind = ? WHERE id = ?`, kind, e.id); err != nil {
			return err
		}
	}

	// 重算收件人：只用真人打开。已回复、退信等状态保持不变，只在 sent / read 之间调整。
	if _, err := tx.Exec(`
		UPDATE recipients SET
			first_read_at = (SELECT MIN(opened_at) FROM read_events e WHERE e.recipient_id = recipients.id AND e.kind = 'human'),
			read_count = (SELECT COUNT(*) FROM read_events e WHERE e.recipient_id = recipients.id AND e.kind = 'human'),
			possible_open_at = (SELECT MIN(opened_at) FROM read_events e WHERE e.recipient_id = recipients.id AND e.kind = 'prefetch')
		WHERE EXISTS (SELECT 1 FROM read_events e WHERE e.recipient_id = recipients.id)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE recipients SET status = 'sent' WHERE status = 'read' AND first_read_at IS NULL`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE recipients SET status = 'read' WHERE status = 'sent' AND first_read_at IS NOT NULL`); err != nil {
		return err
	}
	return tx.Commit()
}
