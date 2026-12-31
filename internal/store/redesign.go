package store

import (
	"database/sql"
	"sort"
	"strings"
	"time"
)

// 客户状态（只在客户详情和筛选里用）。
const (
	AccountStatusNew     = "new"     // 还没发过
	AccountStatusNone    = "none"    // 发过，没回复
	AccountStatusReplied = "replied" // 回复了
	AccountStatusSales   = "sales"   // 已转销售
	AccountStatusBounce  = "bounce"  // 发不出去
	AccountStatusUnsub   = "unsub"   // 退订 / 不再发
)

// AccountActivity 是一家店的往来概况。
type AccountActivity struct {
	Status   string
	LastText string
	LastAt   time.Time
}

type emailActivity struct {
	sentAt      time.Time
	campaign    string
	lastStatus  string
	everSent    bool
	repliedAt   time.Time
	forwarded   bool
	forwardedAt time.Time
	unsub       bool
}

// AccountActivities 一次算出所有店的状态和「最近一次」，客户列表用。
func (s *Store) AccountActivities() (map[int64]AccountActivity, error) {
	byEmail := map[string]*emailActivity{}
	get := func(e string) *emailActivity {
		e = normEmail(e)
		a := byEmail[e]
		if a == nil {
			a = &emailActivity{}
			byEmail[e] = a
		}
		return a
	}

	rows, err := s.db.Query(`
		SELECT r.email, r.status, r.sent_at, COALESCE(c.name, '')
		FROM recipients r JOIN campaigns c ON c.id = r.campaign_id
		WHERE r.sent_at IS NOT NULL OR r.status IN ('failed', 'bounced')
		ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var email, status, name string
		var sent sql.NullString
		if err := rows.Scan(&email, &status, &sent, &name); err != nil {
			rows.Close()
			return nil, err
		}
		a := get(email)
		a.lastStatus = status
		if t := nullStringToTime(sent); t != nil {
			if t.After(a.sentAt) {
				a.sentAt = *t
				a.campaign = name
			}
			a.everSent = true
		}
	}
	rows.Close()

	rows, err = s.db.Query(`SELECT ` + replyStoreEmailSQL + `, received_at, forwarded_at FROM inbound_replies ir WHERE COALESCE(category, '') NOT IN ('out_of_office')`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var email string
		var recv, fwd sql.NullString
		if err := rows.Scan(&email, &recv, &fwd); err != nil {
			rows.Close()
			return nil, err
		}
		a := get(email)
		if t := nullStringToTime(recv); t != nil && t.After(a.repliedAt) {
			a.repliedAt = *t
		} else if a.repliedAt.IsZero() {
			a.repliedAt = time.Unix(1, 0)
		}
		if fwd.Valid {
			a.forwarded = true
			if t := nullStringToTime(fwd); t != nil && t.After(a.forwardedAt) {
				a.forwardedAt = *t
			}
		}
	}
	rows.Close()

	rows, err = s.db.Query(`SELECT email FROM do_not_contact`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			rows.Close()
			return nil, err
		}
		get(email).unsub = true
	}
	rows.Close()

	rows, err = s.db.Query(`SELECT account_id, email, is_old FROM ` + contactEmailsSQL)
	if err != nil {
		return nil, err
	}
	type agg struct {
		unsubAll, anyContact                 bool
		sales, replied, sent, okSend, bounce bool
		last                                 time.Time
		lastText                             string
	}
	accs := map[int64]*agg{}
	for rows.Next() {
		var accID int64
		var email string
		var isOld bool
		if err := rows.Scan(&accID, &email, &isOld); err != nil {
			rows.Close()
			return nil, err
		}
		g := accs[accID]
		if g == nil {
			g = &agg{unsubAll: true}
			accs[accID] = g
		}
		g.anyContact = true
		a := byEmail[normEmail(email)]
		if isOld {
			// 旧邮箱只算往来：退订、退信说的是那个旧地址，不影响这家店现在能不能发。
			if a == nil {
				continue
			}
			old := *a
			old.unsub = true // 不让旧邮箱改变 unsubAll
			if old.lastStatus == "bounced" || old.lastStatus == "failed" {
				old.lastStatus, old.everSent, old.sentAt = "", false, time.Time{}
			}
			a = &old
		}
		if a == nil {
			g.unsubAll = false
			continue
		}
		if !a.unsub {
			g.unsubAll = false
		}
		if !a.repliedAt.IsZero() {
			g.replied = true
		}
		if a.forwarded {
			g.sales = true
		}
		if a.everSent {
			g.sent = true
			if a.lastStatus != "bounced" && a.lastStatus != "failed" {
				g.okSend = true
			}
		}
		if a.lastStatus == "bounced" {
			g.bounce = true
		}
		if a.sentAt.After(g.last) {
			g.last = a.sentAt
			g.lastText = a.campaign
		}
		if a.repliedAt.After(g.last) && a.repliedAt.Year() > 1971 {
			g.last = a.repliedAt
			g.lastText = "对方回复了"
		}
		if a.forwardedAt.After(g.last) {
			g.last = a.forwardedAt
			g.lastText = "转给了销售"
		}
	}
	rows.Close()

	out := make(map[int64]AccountActivity, len(accs))
	for id, g := range accs {
		st := AccountStatusNew
		switch {
		case g.anyContact && g.unsubAll:
			st = AccountStatusUnsub
		case g.sales:
			st = AccountStatusSales
		case g.replied:
			st = AccountStatusReplied
		case g.bounce && !g.okSend:
			st = AccountStatusBounce
		case g.sent:
			st = AccountStatusNone
		}
		out[id] = AccountActivity{Status: st, LastText: g.lastText, LastAt: g.last}
	}
	return out, nil
}

// AccountEvent 是客户详情里「往来记录」的一行。
type AccountEvent struct {
	What string
	At   time.Time
}

// AccountEvents 列出一家店的往来：发出、打开、回复、转销售、退订。最新的在前。
func (s *Store) AccountEvents(accountID int64, limit int) ([]AccountEvent, error) {
	var out []AccountEvent
	rows, err := s.db.Query(`
		SELECT r.status, r.sent_at, r.first_read_at, COALESCE(c.name, ''), COALESCE(r.last_error, '')
		FROM recipients r
		JOIN campaigns c ON c.id = r.campaign_id
		JOIN `+contactEmailsSQL+` ct ON ct.email = LOWER(TRIM(r.email))
		WHERE ct.account_id = ? AND (r.sent_at IS NOT NULL OR r.status IN ('failed', 'bounced', 'scheduled'))`, accountID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var status, name, lastErr string
		var sent, read sql.NullString
		if err := rows.Scan(&status, &sent, &read, &name, &lastErr); err != nil {
			rows.Close()
			return nil, err
		}
		if t := nullStringToTime(sent); t != nil {
			out = append(out, AccountEvent{What: "发出：" + name, At: *t})
		}
		if t := nullStringToTime(read); t != nil {
			out = append(out, AccountEvent{What: "打开了：" + name, At: *t})
		}
		if status == "bounced" {
			out = append(out, AccountEvent{What: "退信：" + firstNonEmpty(lastErr, "邮箱发不进去"), At: timeOr(sent)})
		}
		if status == "failed" {
			out = append(out, AccountEvent{What: "发送失败：" + name, At: timeOr(sent)})
		}
	}
	rows.Close()

	rows, err = s.db.Query(`
		SELECT ir.received_at, COALESCE(ir.category, ''), ir.answered_at, COALESCE(u.name, '')
		FROM inbound_replies ir LEFT JOIN users u ON u.id = ir.mailbox_user_id JOIN `+contactEmailsSQL+` ct ON ct.email = `+replyStoreEmailSQL+`
		WHERE ct.account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var recv, ans sql.NullString
		var cat, who string
		if err := rows.Scan(&recv, &cat, &ans, &who); err != nil {
			rows.Close()
			return nil, err
		}
		if who == "" {
			who = "我们"
		}
		what := who + "收到了回信"
		switch cat {
		case "out_of_office":
			what = "对方外出自动回复"
		case "unsubscribe":
			what = "对方要求退订"
		}
		out = append(out, AccountEvent{What: what, At: timeOr(recv)})
		if t := nullStringToTime(ans); t != nil {
			out = append(out, AccountEvent{What: who + "回复了对方", At: *t})
		}
	}
	rows.Close()
	forwards, err := s.forwardEvents(accountID)
	if err != nil {
		return nil, err
	}
	out = append(out, forwards...)

	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func timeOr(ns sql.NullString) time.Time {
	if t := nullStringToTime(ns); t != nil {
		return *t
	}
	return time.Time{}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// ---------- 备注、不再发 ----------

func (s *Store) GetAccountNotes(id int64) (string, error) {
	var n sql.NullString
	err := s.db.QueryRow(`SELECT notes FROM accounts WHERE id = ?`, id).Scan(&n)
	return n.String, err
}

func (s *Store) SetAccountNotes(id int64, notes string) error {
	_, err := s.db.Exec(`UPDATE accounts SET notes = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, strings.TrimSpace(notes), id)
	return err
}

// SetAccountDoNotContact 把一家店所有联系人加入（或移出）永久不发名单。
func (s *Store) SetAccountDoNotContact(id int64, on bool) (int, error) {
	contacts, err := s.ListContactsByAccountID(id)
	if err != nil {
		return 0, err
	}
	for _, c := range contacts {
		if on {
			if err := s.AddDoNotContact(c.Email, "手动：不再给这家发"); err != nil {
				return 0, err
			}
		} else if _, err := s.db.Exec(`DELETE FROM do_not_contact WHERE email = ?`, normEmail(c.Email)); err != nil {
			return 0, err
		}
	}
	return len(contacts), nil
}

// AccountDoNotContact 这家店是否所有联系人都在不发名单里。
func (s *Store) AccountDoNotContact(id int64) (bool, error) {
	var total, blocked int
	err := s.db.QueryRow(`
		SELECT COUNT(*), COALESCE(SUM(CASE WHEN d.email IS NOT NULL THEN 1 ELSE 0 END), 0)
		FROM contacts c LEFT JOIN do_not_contact d ON d.email = LOWER(c.email)
		WHERE c.account_id = ?`, id).Scan(&total, &blocked)
	return total > 0 && total == blocked, err
}

// DoNotContactSet 返回不发名单里的所有邮箱（小写）。
func (s *Store) DoNotContactSet() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT email FROM do_not_contact`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out[normEmail(e)] = true
	}
	return out, rows.Err()
}

// ---------- 转给销售 ----------

// 见 forwards.go。

// ---------- 活动的由头和对象 ----------

func (s *Store) SetCampaignPurpose(id int64, purpose, audience string) error {
	_, err := s.db.Exec(`UPDATE campaigns SET purpose = ?, audience = ? WHERE id = ?`, purpose, audience, id)
	return err
}

func (s *Store) GetCampaignPurpose(id int64) (purpose, audience string, err error) {
	var p, a sql.NullString
	err = s.db.QueryRow(`SELECT purpose, audience FROM campaigns WHERE id = ?`, id).Scan(&p, &a)
	return p.String, a.String, err
}

// ---------- 统计 ----------

// CampaignReplySummary 是一轮的回复家数和转销售家数（按店去重，没在客户库里的按邮箱算）。
type CampaignReplySummary struct {
	Replied int
	Sales   int
}

func (s *Store) CampaignReplySummaries() (map[int64]CampaignReplySummary, error) {
	rows, err := s.db.Query(`
		SELECT ir.campaign_id, COALESCE(CAST(ct.account_id AS TEXT), ` + replyStoreEmailSQL + `), MAX(CASE WHEN ir.forwarded_at IS NOT NULL THEN 1 ELSE 0 END)
		FROM inbound_replies ir
		LEFT JOIN ` + contactEmailsSQL + ` ct ON ct.email = ` + replyStoreEmailSQL + `
		WHERE COALESCE(ir.category, '') NOT IN ('out_of_office')
		GROUP BY ir.campaign_id, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]CampaignReplySummary{}
	for rows.Next() {
		var cid int64
		var key string
		var fwd int
		if err := rows.Scan(&cid, &key, &fwd); err != nil {
			return nil, err
		}
		v := out[cid]
		v.Replied++
		if fwd == 1 {
			v.Sales++
		}
		out[cid] = v
	}
	return out, rows.Err()
}

// ReplyStore 是统计页「回复的店」里的一项。
type ReplyStore struct {
	Name     string
	Country  string
	Campaign string
	At       time.Time
}

// RepliedStores 列出回复过的店（按店去重），campaignIDs 为空时不限轮次，since 为零时不限时间。
func (s *Store) RepliedStores(campaignIDs []int64, since time.Time) ([]ReplyStore, error) {
	q := `
		SELECT COALESCE(NULLIF(a.display_name, ''), ir.contact_email), COALESCE(a.country, ''), COALESCE(c.name, ''), ir.received_at,
		       COALESCE(CAST(a.id AS TEXT), ` + replyStoreEmailSQL + `)
		FROM inbound_replies ir
		LEFT JOIN campaigns c ON c.id = ir.campaign_id
		LEFT JOIN ` + contactEmailsSQL + ` ct ON ct.email = ` + replyStoreEmailSQL + `
		LEFT JOIN accounts a ON a.id = ct.account_id
		WHERE COALESCE(ir.category, '') NOT IN ('out_of_office')`
	var args []interface{}
	if len(campaignIDs) > 0 {
		q += ` AND ir.campaign_id IN (` + placeholders(len(campaignIDs)) + `)`
		for _, id := range campaignIDs {
			args = append(args, id)
		}
	}
	if !since.IsZero() {
		q += ` AND ir.received_at >= ?`
		args = append(args, formatDateTimeUTC(since))
	}
	q += ` ORDER BY ir.received_at DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	var out []ReplyStore
	for rows.Next() {
		var r ReplyStore
		var recv sql.NullString
		var key string
		if err := rows.Scan(&r.Name, &r.Country, &r.Campaign, &recv, &key); err != nil {
			return nil, err
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		r.At = timeOr(recv)
		out = append(out, r)
	}
	return out, rows.Err()
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// ProviderHealth 是「邮箱服务商表现」的一行。
type ProviderHealth struct {
	Provider string
	Sent     int
	Bounced  int
	Read     int
	Replied  int
}

// ProviderHealthStats 按收件人邮箱的服务商分组，统计发出、退信、打开、回复。
func (s *Store) ProviderHealthStats(campaignIDs []int64, since time.Time) ([]ProviderHealth, error) {
	q := `
		SELECT LOWER(r.email), r.status, r.first_read_at IS NOT NULL,
		       EXISTS (SELECT 1 FROM inbound_replies ir WHERE ir.recipient_id = r.id AND COALESCE(ir.category, '') <> 'out_of_office')
		FROM recipients r
		WHERE (r.sent_at IS NOT NULL OR r.status = 'bounced')`
	var args []interface{}
	if len(campaignIDs) > 0 {
		q += ` AND r.campaign_id IN (` + placeholders(len(campaignIDs)) + `)`
		for _, id := range campaignIDs {
			args = append(args, id)
		}
	}
	if !since.IsZero() {
		q += ` AND COALESCE(r.sent_at, r.scheduled_at) >= ?`
		args = append(args, formatDateTimeUTC(since))
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	type rec struct {
		domain                 string
		bounced, read, replied bool
	}
	var recs []rec
	for rows.Next() {
		var email, status string
		var read, replied bool
		if err := rows.Scan(&email, &status, &read, &replied); err != nil {
			rows.Close()
			return nil, err
		}
		d := email
		if i := strings.LastIndex(email, "@"); i >= 0 {
			d = email[i+1:]
		}
		recs = append(recs, rec{domain: d, bounced: status == "bounced", read: read || status == "read" || status == "replied", replied: replied || status == "replied"})
	}
	rows.Close()

	providers := map[string]string{}
	prow, err := s.db.Query(`SELECT domain, provider FROM domain_providers`)
	if err == nil {
		for prow.Next() {
			var d, p string
			if prow.Scan(&d, &p) == nil {
				providers[strings.ToLower(d)] = p
			}
		}
		prow.Close()
	}

	agg := map[string]*ProviderHealth{}
	for _, r := range recs {
		name := providers[r.domain]
		if name == "" {
			name = guessProviderByDomain(r.domain)
		}
		p := agg[name]
		if p == nil {
			p = &ProviderHealth{Provider: name}
			agg[name] = p
		}
		p.Sent++
		if r.bounced {
			p.Bounced++
		}
		if r.read {
			p.Read++
		}
		if r.replied {
			p.Replied++
		}
	}
	out := make([]ProviderHealth, 0, len(agg))
	for _, p := range agg {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sent != out[j].Sent {
			return out[i].Sent > out[j].Sent
		}
		return out[i].Provider < out[j].Provider
	})
	return out, nil
}

func guessProviderByDomain(d string) string {
	switch d {
	case "gmail.com", "googlemail.com":
		return "Gmail"
	case "outlook.com", "hotmail.com", "live.com", "msn.com":
		return "Outlook"
	case "yahoo.com", "aol.com", "ymail.com":
		return "Yahoo / AOL"
	case "icloud.com", "me.com", "mac.com":
		return "iCloud"
	}
	return "其他"
}

// CampaignSendDates 返回每一轮第一封信发出的时间。
func (s *Store) CampaignSendDates() (map[int64]time.Time, error) {
	rows, err := s.db.Query(`SELECT campaign_id, MIN(sent_at) FROM recipients WHERE sent_at IS NOT NULL GROUP BY campaign_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]time.Time{}
	for rows.Next() {
		var id int64
		var t sql.NullString
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		if v := nullStringToTime(t); v != nil {
			out[id] = *v
		}
	}
	return out, rows.Err()
}

// RecipientVariants 返回这一轮每个收件人的 A/B 版本（A、B，胜出后补发的是 W）。
func (s *Store) RecipientVariants(campaignID int64) (map[int64]string, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(variant, '') FROM recipients WHERE campaign_id = ?`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var v string
		if err := rows.Scan(&id, &v); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}

// BouncedEmailSet 返回以前退过信（地址无效）的邮箱。
func (s *Store) BouncedEmailSet() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT * FROM ` + bouncedEmailsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out[e] = true
	}
	return out, rows.Err()
}

// SetAccountsIntent 手动改几家店的意向：把这些店所有联系人的意向分设成同一个值。
func (s *Store) SetAccountsIntent(accountIDs []int64, score int) (int64, error) {
	if len(accountIDs) == 0 {
		return 0, nil
	}
	args := []interface{}{score}
	for _, id := range accountIDs {
		args = append(args, id)
	}
	res, err := s.db.Exec(`UPDATE contacts SET score = ?, updated_at = CURRENT_TIMESTAMP WHERE account_id IN (`+placeholders(len(accountIDs))+`)`, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------- 轮次归档 ----------

// ArchivedCampaignIDs 返回已归档的轮次。归档只是从首页和默认列表里收起来，数据和统计都还在。
func (s *Store) ArchivedCampaignIDs() (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT id FROM campaigns WHERE COALESCE(archived, 0) = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// SetCampaignArchived 归档或取消归档一轮。
func (s *Store) SetCampaignArchived(id int64, archived bool) error {
	v := 0
	if archived {
		v = 1
	}
	res, err := s.db.Exec(`UPDATE campaigns SET archived = ? WHERE id = ?`, v, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
