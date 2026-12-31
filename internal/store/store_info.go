package store

import (
	"strings"
	"time"
)

// StoreExtra 是店铺类型和 Instagram 这些补全出来的信息。
type StoreExtra struct {
	StoreType  string
	Instagram  string
	EnrichedAt string
}

// GetStoreExtra 读这家店的店铺类型、Instagram 和上次补全时间。
func (s *Store) GetStoreExtra(accountID int64) StoreExtra {
	var x StoreExtra
	_ = s.db.QueryRow(`SELECT COALESCE(store_type, ''), COALESCE(instagram, ''), COALESCE(enriched_at, '') FROM accounts WHERE id = ?`, accountID).
		Scan(&x.StoreType, &x.Instagram, &x.EnrichedAt)
	return x
}

// StoreInfoPatch 是要补进去的值；只填原来空着的字段。
type StoreInfoPatch struct {
	Website, StoreName, Country, City, StoreType, Instagram string
	// Searched：能查的都查了（包括用店名、地址搜），「补全」不用再查这家。
	Searched bool
}

// ApplyStoreInfo 只把空着的字段补上，返回补了哪些（中文名）。店名只在没填或者就是域名时才补。
func (s *Store) ApplyStoreInfo(accountID int64, p StoreInfoPatch) ([]string, error) {
	var name, website, domain, country, state, stype, ig string
	err := s.db.QueryRow(`SELECT COALESCE(display_name, ''), COALESCE(website, ''), COALESCE(domain, ''), COALESCE(country, ''), COALESCE(state, ''),
		COALESCE(store_type, ''), COALESCE(instagram, '') FROM accounts WHERE id = ?`, accountID).
		Scan(&name, &website, &domain, &country, &state, &stype, &ig)
	if err != nil {
		return nil, err
	}
	var filled []string
	set := func(cur *string, v, label string) {
		v = strings.TrimSpace(v)
		if v != "" && strings.TrimSpace(*cur) == "" {
			*cur = v
			filled = append(filled, label)
		}
	}
	if strings.TrimSpace(p.StoreName) != "" && (strings.TrimSpace(name) == "" || strings.TrimSpace(name) == "未命名店铺" || strings.EqualFold(strings.TrimSpace(name), domain)) {
		name = strings.TrimSpace(p.StoreName)
		filled = append(filled, "店名")
	}
	set(&website, p.Website, "官网")
	set(&country, p.Country, "国家")
	set(&state, p.City, "城市")
	set(&stype, p.StoreType, "店铺类型")
	set(&ig, p.Instagram, "Instagram")
	now, searchedAt := time.Now().UTC().Format("2006-01-02 15:04:05"), ""
	if p.Searched {
		searchedAt = now
	}
	_, err = s.db.Exec(`UPDATE accounts SET display_name = ?, website = ?, country = ?, state = ?, store_type = ?, instagram = ?,
		enriched_at = ?, searched_at = CASE WHEN ? <> '' THEN ? ELSE searched_at END, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		name, website, country, state, stype, ig, now, searchedAt, searchedAt, accountID)
	return filled, err
}

// missingInfoSQL 选出要补全的店：缺店名 / 官网 / 国家 / 店铺类型，并且
//   - 还没查过：有联系人、官网，或者（能搜索时）有店名或地址；
//   - 或者以前只看过邮箱域名、没找到官网，而现在能用店名或地址去搜：只再查一次。
//
// 参数依次是：能不能搜索（两处）、最多几家。
const missingInfoSQL = `SELECT a.id FROM accounts a
		WHERE (COALESCE(a.display_name, '') IN ('', '未命名店铺') OR COALESCE(a.website, '') = '' OR COALESCE(a.country, '') = '' OR COALESCE(a.store_type, '') = '')
		  AND ((COALESCE(a.enriched_at, '') = '' AND (COALESCE(a.website, '') <> '' OR EXISTS (SELECT 1 FROM contacts ct WHERE ct.account_id = a.id) OR (? AND ` + hasSearchClueSQL + `)))
		    OR (COALESCE(a.enriched_at, '') <> '' AND COALESCE(a.searched_at, '') = '' AND COALESCE(a.website, '') = '' AND ? AND ` + hasSearchClueSQL + `))
		ORDER BY a.id DESC LIMIT ?`

const hasSearchClueSQL = `(TRIM(COALESCE(a.display_name, '')) NOT IN ('', '未命名店铺') OR TRIM(COALESCE(a.address, '')) <> '')`

// MissingInfoLimit 是一次最多补全几家店的信息。
const MissingInfoLimit = 300

// AccountsMissingInfo 返回要补全的店；canSearch 是有没有设置能用的搜索。
func (s *Store) AccountsMissingInfo(limit int, canSearch bool) ([]int64, error) {
	rows, err := s.db.Query(missingInfoSQL, canSearch, canSearch, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}
