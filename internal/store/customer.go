package store

import (
	"database/sql"
	"fmt"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

const customerJoinFrom = `
FROM contacts ct
JOIN accounts ac ON ct.account_id = ac.id
`

const customerSelectCols = `
ct.id, ct.account_id, ct.email, ac.display_name AS store_name, ac.website,
COALESCE(NULLIF(ct.phone, ''), ac.phone) AS phone,
ct.manager_name, ac.address, ac.state, ac.zip_code, ac.country,
ct.score, ct.fit_score, ct.worth_score, ct.ai_summary,
ac.match_status, ac.account_key, ct.created_at, ct.updated_at
`

func scanCustomer(row interface {
	Scan(dest ...interface{}) error
}) (models.Customer, error) {
	var c models.Customer
	var createdAt, updatedAt string
	var storeName, website, phone, managerName, address, state, zipCode, country, matchStatus, accountKey, aiSummary sql.NullString
	err := row.Scan(
		&c.ID, &c.AccountID, &c.Email, &storeName, &website, &phone, &managerName,
		&address, &state, &zipCode, &country, &c.Score, &c.FitScore, &c.WorthScore, &aiSummary,
		&matchStatus, &accountKey, &createdAt, &updatedAt,
	)
	if err != nil {
		return c, err
	}
	c.StoreName = storeName.String
	c.Website = website.String
	c.Phone = phone.String
	c.ManagerName = managerName.String
	c.Address = address.String
	c.State = state.String
	c.ZipCode = zipCode.String
	c.Country = country.String
	c.AISummary = aiSummary.String
	c.MatchStatus = matchStatus.String
	c.AccountKey = accountKey.String
	if t, ok := parseDateTime(createdAt); ok {
		c.CreatedAt = t
	}
	if t, ok := parseDateTime(updatedAt); ok {
		c.UpdatedAt = t
	}
	return c, nil
}

// UpsertCustomer 把轮次名单里的人记进客户库：没有的新建，已有的只补空白，不改已有资料，也不会合并店铺。
func (s *Store) UpsertCustomer(c *models.Customer) error {
	_, err := s.ImportContactRow(ImportRowInput{
		Email:       c.Email,
		StoreName:   c.StoreName,
		Website:     c.Website,
		Phone:       c.Phone,
		ManagerName: c.ManagerName,
		Address:     c.Address,
		State:       c.State,
		ZipCode:     c.ZipCode,
		Country:     c.Country,
		FillOnly:    true,
	}, nil)
	return err
}

func (s *Store) GetCustomerByEmail(email string) (models.Customer, error) {
	query := `SELECT ` + customerSelectCols + customerJoinFrom + ` WHERE ct.email = ?`
	row := s.db.QueryRow(query, email)
	return scanCustomer(row)
}

func (s *Store) GetCustomerByEmailNormalized(email string) (models.Customer, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" {
		return models.Customer{}, sql.ErrNoRows
	}
	query := `SELECT ` + customerSelectCols + customerJoinFrom + ` WHERE LOWER(TRIM(ct.email)) = ?`
	row := s.db.QueryRow(query, email)
	return scanCustomer(row)
}

func (s *Store) ListCustomers() ([]models.Customer, error) {
	query := `SELECT ` + customerSelectCols + customerJoinFrom + ` ORDER BY ct.score DESC, ct.id DESC`
	rows, err := s.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Customer
	for rows.Next() {
		c, err := scanCustomer(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Store) ListCustomersByIDs(ids []int64) ([]models.Customer, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `SELECT ` + customerSelectCols + customerJoinFrom + ` WHERE ct.id IN (` +
		strings.Join(placeholders, ",") + `) ORDER BY ct.score DESC, ct.id DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Customer
	for rows.Next() {
		c, err := scanCustomer(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Store) ListCustomersByAccountIDs(accountIDs []int64) ([]models.Customer, error) {
	if len(accountIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(accountIDs))
	args := make([]interface{}, len(accountIDs))
	for i, id := range accountIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `SELECT ` + customerSelectCols + customerJoinFrom + ` WHERE ct.account_id IN (` +
		strings.Join(placeholders, ",") + `) ORDER BY ct.score DESC, ct.id DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Customer
	for rows.Next() {
		c, err := scanCustomer(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

// 意向分范围 0–100。以前每次打开都 +5、每次发送 -1，分数会无限涨或变成负数。
const (
	minIntentScore      = 0
	maxIntentScore      = 100
	firstReadScoreBonus = 5
	// 不同行为的意向分权重，每封信每种行为只加一次。
	// 可能打开：只有苹果邮箱后台预加载，不确定对方看了没有。
	PossibleOpenScore = 2
	// 点击信里的链接，比打开更说明有兴趣。
	FirstClickScore = 10
	// 回信，最强的信号。
	ReplyScore = 20
)

// FirstReadScore 是第一次确认打开加的分，供日志显示。
const FirstReadScore = firstReadScoreBonus

// clampedScoreExpr 是 score + ? 限制在 0–100 之间的 SQL 表达式。
var clampedScoreExpr = fmt.Sprintf("MAX(%d, MIN(%d, COALESCE(score, 0) + ?))", minIntentScore, maxIntentScore)

func (s *Store) UpdateCustomerScore(email string, delta int) error {
	query := `UPDATE contacts SET score = ` + clampedScoreExpr + `, updated_at = CURRENT_TIMESTAMP WHERE email = ?`
	_, err := s.db.Exec(query, delta, email)
	return err
}

func (s *Store) SetCustomerScore(id int64, score int) error {
	query := `UPDATE contacts SET score = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`
	_, err := s.db.Exec(query, score, id)
	return err
}

// SetContactAIScores writes the CRM intention score plus prospect-style fit/worth/summary.
func (s *Store) SetContactAIScores(id int64, score, fit, worth int, summary string) error {
	_, err := s.db.Exec(`
		UPDATE contacts SET score = ?, fit_score = ?, worth_score = ?, ai_summary = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, score, fit, worth, summary, id)
	return err
}

func (s *Store) GetCustomerByID(id int64) (models.Customer, error) {
	query := `SELECT ` + customerSelectCols + customerJoinFrom + ` WHERE ct.id = ?`
	row := s.db.QueryRow(query, id)
	return scanCustomer(row)
}

func (s *Store) GetCustomerByAccountID(accountID int64) (models.Customer, error) {
	query := `SELECT ` + customerSelectCols + customerJoinFrom + ` WHERE ct.account_id = ? ORDER BY ct.score DESC, ct.id ASC LIMIT 1`
	row := s.db.QueryRow(query, accountID)
	return scanCustomer(row)
}

func (s *Store) UpdateCustomerByID(id int64, c models.Customer) error {
	contact, err := s.GetContactByID(id)
	if err != nil {
		return err
	}

	if err := s.UpdateContact(id, models.Contact{
		ManagerName: c.ManagerName,
		Phone:       c.Phone,
	}); err != nil {
		return err
	}

	accPatch := models.Account{
		DisplayName: c.StoreName,
		Website:     c.Website,
		Phone:       c.Phone,
		Address:     c.Address,
		State:       c.State,
		ZipCode:     c.ZipCode,
		Country:     c.Country,
	}
	if err := s.EnrichAccount(contact.AccountID, accPatch); err != nil {
		return err
	}

	return nil
}

func (s *Store) ApplyCustomerEnrichment(contactID int64, patch services.CustomerEnrichmentPatch) ([]string, error) {
	contact, err := s.GetContactByID(contactID)
	if err != nil {
		return nil, err
	}
	account, err := s.GetAccountByID(contact.AccountID)
	if err != nil {
		return nil, err
	}
	cust, err := s.GetCustomerByID(contactID)
	if err != nil {
		return nil, err
	}

	accPatch, contactPatch, applied := services.MergeEnrichmentIfEmpty(cust, contact, account, patch)
	if len(applied) == 0 {
		return nil, nil
	}

	hasAccountPatch := accPatch.DisplayName != "" || accPatch.Website != "" || accPatch.Phone != "" ||
		accPatch.Address != "" || accPatch.State != "" || accPatch.ZipCode != "" || accPatch.Country != ""
	if hasAccountPatch {
		if err := s.EnrichAccount(contact.AccountID, accPatch); err != nil {
			return applied, err
		}
	}

	if contactPatch.Phone != "" {
		contactPatch.ManagerName = contact.ManagerName
		if err := s.UpdateContact(contactID, contactPatch); err != nil {
			return applied, err
		}
	}

	return applied, nil
}
