package store

import (
	"strings"
)

// GroupStat 是一组店（同一个国家或同一种店铺类型）发出和回复的数量。
type GroupStat struct {
	Key     string
	Sent    int
	Read    int
	Replied int
}

// 发出过的状态（退信、失败不算发出）。
const sentStatuses = `('sent', 'read', 'replied')`

// ReplyByCountryAndType 按国家和店铺类型统计这些轮次的发出、已读、回复。ids 为空时统计全部。
// 国家原样返回（调用方再翻成中文、合并写法不同的同一个国家）。
func (s *Store) ReplyByCountryAndType(ids []int64) (byCountry, byType []GroupStat, err error) {
	where := `r.status IN ` + sentStatuses
	var args []interface{}
	if len(ids) > 0 {
		where += ` AND r.campaign_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + `)`
		for _, id := range ids {
			args = append(args, id)
		}
	}
	q := `
		SELECT COALESCE(a.country, ''), COALESCE(a.store_type, ''),
		       COUNT(*),
		       SUM(CASE WHEN r.status IN ('read', 'replied') OR r.first_read_at IS NOT NULL THEN 1 ELSE 0 END),
		       SUM(CASE WHEN r.status = 'replied' THEN 1 ELSE 0 END)
		FROM recipients r
		LEFT JOIN ` + contactEmailsSQL + ` ct ON ct.email = LOWER(TRIM(r.email))
		LEFT JOIN accounts a ON a.id = ct.account_id
		WHERE ` + where + `
		GROUP BY 1, 2`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	c := map[string]*GroupStat{}
	t := map[string]*GroupStat{}
	add := func(m map[string]*GroupStat, k string, sent, read, rep int) {
		g := m[k]
		if g == nil {
			g = &GroupStat{Key: k}
			m[k] = g
		}
		g.Sent += sent
		g.Read += read
		g.Replied += rep
	}
	for rows.Next() {
		var country, stype string
		var sent, read, rep int
		if err := rows.Scan(&country, &stype, &sent, &read, &rep); err != nil {
			return nil, nil, err
		}
		add(c, strings.TrimSpace(country), sent, read, rep)
		add(t, strings.TrimSpace(stype), sent, read, rep)
	}
	for _, g := range c {
		byCountry = append(byCountry, *g)
	}
	for _, g := range t {
		byType = append(byType, *g)
	}
	return byCountry, byType, rows.Err()
}

// ReplyPredictor 按以前的回复率估计一家店回复的可能性，用来给新名单排序。
type ReplyPredictor struct {
	global    float64
	country   map[string][2]int // 发出、回复
	storeType map[string][2]int
	// emailInfo 是客户库里已有的国家和店铺类型。
	emailInfo map[string][2]string
	Samples   int
}

// NewReplyPredictor 读全部发出记录。
func (s *Store) NewReplyPredictor(normCountry func(string) string) (*ReplyPredictor, error) {
	byC, byT, err := s.ReplyByCountryAndType(nil)
	if err != nil {
		return nil, err
	}
	p := &ReplyPredictor{country: map[string][2]int{}, storeType: map[string][2]int{}, emailInfo: map[string][2]string{}}
	sent, rep := 0, 0
	for _, g := range byC {
		k := normCountry(g.Key)
		v := p.country[k]
		p.country[k] = [2]int{v[0] + g.Sent, v[1] + g.Replied}
		sent += g.Sent
		rep += g.Replied
	}
	for _, g := range byT {
		p.storeType[g.Key] = [2]int{g.Sent, g.Replied}
	}
	p.Samples = sent
	if sent > 0 {
		p.global = float64(rep) / float64(sent)
	}
	rows, err := s.db.Query(`SELECT LOWER(TRIM(ct.email)), COALESCE(a.country, ''), COALESCE(a.store_type, '') FROM contacts ct JOIN accounts a ON a.id = ct.account_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e, c, t string
		if rows.Scan(&e, &c, &t) == nil {
			p.emailInfo[e] = [2]string{normCountry(c), t}
		}
	}
	return p, rows.Err()
}

// smoothed 是带先验的回复率：样本少时往整体回复率靠。
func (p *ReplyPredictor) smoothed(v [2]int) float64 {
	const prior = 20.0
	return (float64(v[1]) + prior*p.global) / (float64(v[0]) + prior)
}

// Score 估计这家店回复的可能性（0 到 1）。country 是名单里写的国家，可以空。
func (p *ReplyPredictor) Score(email, country string, normCountry func(string) string) float64 {
	info := p.emailInfo[strings.ToLower(strings.TrimSpace(email))]
	c := normCountry(country)
	if c == "" {
		c = info[0]
	}
	score, n := 0.0, 0
	if v, ok := p.country[c]; ok && c != "" {
		score += p.smoothed(v)
		n++
	}
	if v, ok := p.storeType[info[1]]; ok && info[1] != "" {
		score += p.smoothed(v)
		n++
	}
	if n == 0 {
		return p.global
	}
	return score / float64(n)
}
