package store

import (
	"database/sql"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

const accountSelectCols = `id, display_name, website, domain, phone, address, state, zip_code, country, account_key, match_status, created_at, updated_at`

func scanAccount(row interface {
	Scan(dest ...interface{}) error
}) (models.Account, error) {
	var a models.Account
	var createdAt, updatedAt string
	var displayName, website, domain, phone, address, state, zipCode, country, accountKey, matchStatus sql.NullString
	err := row.Scan(
		&a.ID, &displayName, &website, &domain, &phone, &address, &state, &zipCode, &country,
		&accountKey, &matchStatus, &createdAt, &updatedAt,
	)
	if err != nil {
		return a, err
	}
	a.DisplayName = displayName.String
	a.Website = website.String
	a.Domain = domain.String
	a.Phone = phone.String
	a.Address = address.String
	a.State = state.String
	a.ZipCode = zipCode.String
	a.Country = country.String
	a.AccountKey = accountKey.String
	a.MatchStatus = matchStatus.String
	if t, ok := parseDateTime(createdAt); ok {
		a.CreatedAt = t
	}
	if t, ok := parseDateTime(updatedAt); ok {
		a.UpdatedAt = t
	}
	return a, nil
}

func (s *Store) CreateAccount(a *models.Account) (int64, error) {
	domain := services.StoreDomain(a.Website)
	if domain == "" {
		domain = services.StoreDomain(a.Domain)
	}
	if domain != "" {
		if _, err := s.GetAccountByDomain(domain); err == nil {
			domain = "" // 域名已经是另一家店的（比如同一品牌的分店），这家照建，域名留空
		}
	}
	status := computeMatchStatus(domain, a.DisplayName, a.Phone)
	res, err := s.db.Exec(`
		INSERT INTO accounts (display_name, website, domain, phone, address, state, zip_code, country, account_key, match_status, owner_user_id)
		VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)
	`, a.DisplayName, a.Website, domain, a.Phone, a.Address, a.State, a.ZipCode, a.Country, a.AccountKey, status, s.ownerArg())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) GetAccountByID(id int64) (models.Account, error) {
	row := s.db.QueryRow(`SELECT `+accountSelectCols+` FROM accounts WHERE id = ?`, id)
	return scanAccount(row)
}

func (s *Store) GetAccountByDomain(domain string) (models.Account, error) {
	domain = strings.TrimSpace(domain)
	row := s.db.QueryRow(`SELECT `+accountSelectCols+` FROM accounts WHERE domain = ?`, domain)
	return scanAccount(row)
}

func (s *Store) GetAccountByPhoneNorm(phoneNorm string) (models.Account, error) {
	row := s.db.QueryRow(`SELECT `+accountSelectCols+` FROM accounts WHERE phone = ? AND phone != ''`, phoneNorm)
	return scanAccount(row)
}

func (s *Store) GetAccountByAccountKey(key string) (models.Account, error) {
	row := s.db.QueryRow(`SELECT `+accountSelectCols+` FROM accounts WHERE account_key = ? AND account_key != ''`, key)
	return scanAccount(row)
}

func (s *Store) ListAccountsForFuzzyMatch(country string) ([]models.Account, error) {
	country = strings.TrimSpace(country)
	var rows *sql.Rows
	var err error
	if country != "" {
		rows, err = s.db.Query(`SELECT `+accountSelectCols+` FROM accounts WHERE country = ? OR country IS NULL OR country = ''`, country)
	} else {
		rows, err = s.db.Query(`SELECT ` + accountSelectCols + ` FROM accounts`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

// EnrichAccount 用 fields 里填了的项更新这家店。只改这一家，绝不和别的店合并：
// 官网域名已经是另一家店的时，网址照存，域名留空，两家店保持分开（真重复的在设置里手动合并）。
func (s *Store) EnrichAccount(id int64, fields models.Account) error {
	cur, err := s.GetAccountByID(id)
	if err != nil {
		return err
	}
	return s.saveAccountFields(id, mergeAccountFields(cur, fields))
}

// FillAccountBlanks 只补这家店没填的项，已有的一律不动。
func (s *Store) FillAccountBlanks(id int64, fields models.Account) error {
	cur, err := s.GetAccountByID(id)
	if err != nil {
		return err
	}
	merged := mergeAccountFields(fields, cur)
	if cur.DisplayName == "未命名店铺" && strings.TrimSpace(fields.DisplayName) != "" {
		merged.DisplayName = fields.DisplayName
	}
	merged.Domain = cur.Domain
	if merged.DisplayName == cur.DisplayName && merged.Website == cur.Website && merged.Phone == cur.Phone &&
		merged.Address == cur.Address && merged.State == cur.State && merged.ZipCode == cur.ZipCode &&
		merged.Country == cur.Country && merged.AccountKey == cur.AccountKey {
		return nil
	}
	return s.saveAccountFields(id, merged)
}

func (s *Store) saveAccountFields(id int64, merged models.Account) error {
	domain := services.StoreDomain(merged.Website)
	if domain == "" {
		domain = services.StoreDomain(merged.Domain)
	}
	if domain != "" {
		if existing, err := s.GetAccountByDomain(domain); err == nil && existing.ID != id {
			domain = ""
		}
	}

	status := computeMatchStatus(domain, merged.DisplayName, merged.Phone)
	_, err := s.db.Exec(`
		UPDATE accounts SET
			display_name = ?, website = ?, domain = NULLIF(?, ''), phone = ?,
			address = ?, state = ?, zip_code = ?, country = ?,
			account_key = COALESCE(NULLIF(?, ''), account_key),
			match_status = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, merged.DisplayName, merged.Website, domain, merged.Phone,
		merged.Address, merged.State, merged.ZipCode, merged.Country,
		merged.AccountKey, status, id)
	return err
}

func (s *Store) SetAccountKey(id int64, key string) error {
	_, err := s.db.Exec(`UPDATE accounts SET account_key = NULLIF(?, ''), updated_at = CURRENT_TIMESTAMP WHERE id = ?`, key, id)
	return err
}

func (s *Store) UpdateAccountMatchStatus(id int64) error {
	a, err := s.GetAccountByID(id)
	if err != nil {
		return err
	}
	status := computeMatchStatus(a.Domain, a.DisplayName, a.Phone)
	_, err = s.db.Exec(`UPDATE accounts SET match_status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, status, id)
	return err
}

func (s *Store) DeleteAccountIfEmpty(id int64) error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM contacts WHERE account_id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM accounts WHERE id = ?`, id)
	return err
}

// DropPlaceholderInto 删掉搬空了的占位店，它的提醒转到 into。店里有电话、网址、地址、评级、备注这些资料的不删，留给用户自己处理。
func (s *Store) DropPlaceholderInto(id, into int64, email string) error {
	acc, err := s.GetAccountByID(id)
	if err != nil {
		return err
	}
	if !isPlaceholderAccount(acc, email) {
		return nil
	}
	var kept int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM accounts a WHERE a.id = ? AND (
		(COALESCE(a.grade, '') <> '' AND COALESCE(a.grade_ai, '') <> a.grade) OR COALESCE(a.is_dealer, 0) = 1 OR COALESCE(a.notes, '') <> '')`, id).Scan(&kept); err != nil {
		return err
	}
	if kept > 0 {
		return nil
	}
	if err := s.carryIfEmptied(id, into); err != nil {
		return err
	}
	return s.DeleteAccountIfEmpty(id)
}

// isPlaceholderAccount 为 true 表示这家店只是当初光有一个邮箱时建的占位：没有任何资料，店名是邮箱前半截或没填。
func isPlaceholderAccount(a models.Account, email string) bool {
	if strings.TrimSpace(a.Website+a.Domain+a.Phone+a.Address) != "" {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(a.DisplayName))
	local, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	return name == "" || name == "未命名店铺" || name == local
}

// DeleteAccounts removes the given accounts and all of their contacts.
// Unknown IDs are skipped. Related prospect_leads.contact_id refs are cleared.
func (s *Store) DeleteAccounts(ids []int64) (deleted int, err error) {
	if len(ids) == 0 {
		return 0, nil
	}
	seen := make(map[int64]struct{}, len(ids))
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return 0, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, id := range unique {
		var exists int
		if err := tx.QueryRow(`SELECT 1 FROM accounts WHERE id = ?`, id).Scan(&exists); err != nil {
			if err == sql.ErrNoRows {
				continue
			}
			return 0, err
		}
		if _, err := tx.Exec(`
			UPDATE prospect_leads SET contact_id = NULL
			WHERE contact_id IN (SELECT id FROM contacts WHERE account_id = ?)
		`, id); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`DELETE FROM contacts WHERE account_id = ?`, id); err != nil {
			return 0, err
		}
		res, err := tx.Exec(`DELETE FROM accounts WHERE id = ?`, id)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		if n > 0 {
			deleted++
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}

func (s *Store) CountContactsByAccount(accountID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM contacts WHERE account_id = ?`, accountID).Scan(&n)
	return n, err
}

func (s *Store) ListAccountRows() ([]models.AccountListRow, error) {
	return s.ListAccountRowsFiltered("", "")
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func (s *Store) ListAccountRowsFiltered(statusFilter, query string) ([]models.AccountListRow, error) {
	statusFilter = strings.TrimSpace(statusFilter)
	query = strings.TrimSpace(query)

	querySQL := `
		SELECT
			a.id, a.display_name, a.website, a.domain, a.phone, a.address, a.state, a.zip_code, a.country,
			a.account_key, a.match_status, a.created_at, a.updated_at,
			(SELECT COUNT(*) FROM contacts c WHERE c.account_id = a.id) AS contact_count,
			(SELECT COALESCE(MAX(c2.score), 0) FROM contacts c2 WHERE c2.account_id = a.id) AS top_score
		FROM accounts a`

	var where []string
	var args []interface{}

	if statusFilter != "" {
		where = append(where, "a.match_status = ?")
		args = append(args, statusFilter)
	}

	if query != "" {
		pattern := "%" + escapeLike(query) + "%"
		searchClause := `(
			LOWER(COALESCE(a.display_name, '')) LIKE LOWER(?) ESCAPE '\'
			OR LOWER(COALESCE(a.website, '')) LIKE LOWER(?) ESCAPE '\'
			OR LOWER(COALESCE(a.domain, '')) LIKE LOWER(?) ESCAPE '\'
			OR LOWER(COALESCE(a.phone, '')) LIKE LOWER(?) ESCAPE '\'
			OR LOWER(COALESCE(a.address, '')) LIKE LOWER(?) ESCAPE '\'
			OR LOWER(COALESCE(a.state, '')) LIKE LOWER(?) ESCAPE '\'
			OR LOWER(COALESCE(a.zip_code, '')) LIKE LOWER(?) ESCAPE '\'
			OR LOWER(COALESCE(a.country, '')) LIKE LOWER(?) ESCAPE '\'
			OR EXISTS (
				SELECT 1 FROM contacts cx WHERE cx.account_id = a.id AND (
					LOWER(COALESCE(cx.email, '')) LIKE LOWER(?) ESCAPE '\'
					OR LOWER(COALESCE(cx.manager_name, '')) LIKE LOWER(?) ESCAPE '\'
					OR LOWER(COALESCE(cx.phone, '')) LIKE LOWER(?) ESCAPE '\'
				)
			)
		)`
		where = append(where, searchClause)
		for i := 0; i < 11; i++ {
			args = append(args, pattern)
		}
	}

	if len(where) > 0 {
		querySQL += " WHERE " + strings.Join(where, " AND ")
	}
	querySQL += " ORDER BY top_score DESC, a.id DESC"

	rows, err := s.db.Query(querySQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return s.scanAccountListRows(rows)
}

func (s *Store) scanAccountListRows(rows *sql.Rows) ([]models.AccountListRow, error) {
	var list []models.AccountListRow
	for rows.Next() {
		var row models.AccountListRow
		var createdAt, updatedAt string
		var displayName, website, domain, phone, address, state, zipCode, country, accountKey, matchStatus sql.NullString
		if err := rows.Scan(
			&row.Account.ID, &displayName, &website, &domain, &phone, &address, &state, &zipCode, &country,
			&accountKey, &matchStatus, &createdAt, &updatedAt,
			&row.ContactCount, &row.TopScore,
		); err != nil {
			return nil, err
		}
		row.Account.DisplayName = displayName.String
		row.Account.Website = website.String
		row.Account.Domain = domain.String
		row.Account.Phone = phone.String
		row.Account.Address = address.String
		row.Account.State = state.String
		row.Account.ZipCode = zipCode.String
		row.Account.Country = country.String
		row.Account.AccountKey = accountKey.String
		row.Account.MatchStatus = matchStatus.String
		if t, ok := parseDateTime(createdAt); ok {
			row.Account.CreatedAt = t
		}
		if t, ok := parseDateTime(updatedAt); ok {
			row.Account.UpdatedAt = t
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range list {
		primary, err := s.getPrimaryContactForAccount(list[i].Account.ID)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		if err == nil {
			list[i].PrimaryContactID = primary.ID
			list[i].PrimaryEmail = primary.Email
			list[i].PrimaryManager = primary.ManagerName
			list[i].PrimaryPhone = primary.Phone
			list[i].FitScore = primary.FitScore
			list[i].WorthScore = primary.WorthScore
			list[i].AISummary = primary.AISummary
			if list[i].PrimaryPhone == "" {
				list[i].PrimaryPhone = list[i].Account.Phone
			}
		}
	}
	return list, nil
}

func (s *Store) ListAccountRowsByIDs(ids []int64) ([]models.AccountListRow, error) {
	all, err := s.ListAccountRows()
	if err != nil {
		return nil, err
	}
	set := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	var filtered []models.AccountListRow
	for _, row := range all {
		if _, ok := set[row.Account.ID]; ok {
			filtered = append(filtered, row)
		}
	}
	return filtered, nil
}

func (s *Store) getPrimaryContactForAccount(accountID int64) (models.Contact, error) {
	row := s.db.QueryRow(`
		SELECT `+contactSelectCols+` FROM contacts WHERE account_id = ?
		ORDER BY score DESC, id ASC LIMIT 1
	`, accountID)
	return scanContact(row)
}

func computeMatchStatus(domain, displayName, phone string) string {
	if strings.TrimSpace(domain) != "" {
		return "complete"
	}
	if strings.TrimSpace(displayName) != "" && displayName != "未命名店铺" || strings.TrimSpace(phone) != "" {
		return "partial"
	}
	return "orphan"
}

func mergeAccountFields(cur, patch models.Account) models.Account {
	out := cur
	if strings.TrimSpace(patch.DisplayName) != "" {
		out.DisplayName = patch.DisplayName
	}
	if strings.TrimSpace(patch.Website) != "" {
		out.Website = patch.Website
	}
	if strings.TrimSpace(patch.Phone) != "" {
		out.Phone = patch.Phone
	}
	if strings.TrimSpace(patch.Address) != "" {
		out.Address = patch.Address
	}
	if strings.TrimSpace(patch.State) != "" {
		out.State = patch.State
	}
	if strings.TrimSpace(patch.ZipCode) != "" {
		out.ZipCode = patch.ZipCode
	}
	if strings.TrimSpace(patch.Country) != "" {
		out.Country = patch.Country
	}
	if strings.TrimSpace(patch.AccountKey) != "" {
		out.AccountKey = patch.AccountKey
	}
	return out
}
