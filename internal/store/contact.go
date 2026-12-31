package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"clanreach/internal/models"
)

var ErrContactEmailTaken = errors.New("该邮箱已被其他联系人使用")

const contactSelectCols = `id, account_id, email, manager_name, phone, score, fit_score, worth_score, ai_summary, created_at, updated_at`

func scanContact(row interface {
	Scan(dest ...interface{}) error
}) (models.Contact, error) {
	var c models.Contact
	var createdAt, updatedAt string
	var managerName, phone, aiSummary sql.NullString
	err := row.Scan(
		&c.ID, &c.AccountID, &c.Email, &managerName, &phone, &c.Score,
		&c.FitScore, &c.WorthScore, &aiSummary, &createdAt, &updatedAt,
	)
	if err != nil {
		return c, err
	}
	c.ManagerName = managerName.String
	c.Phone = phone.String
	c.AISummary = aiSummary.String
	if t, ok := parseDateTime(createdAt); ok {
		c.CreatedAt = t
	}
	if t, ok := parseDateTime(updatedAt); ok {
		c.UpdatedAt = t
	}
	return c, nil
}

func (s *Store) CreateContact(c *models.Contact) (int64, error) {
	res, err := s.db.Exec(`
		INSERT INTO contacts (account_id, email, manager_name, phone, score)
		VALUES (?, ?, ?, ?, ?)
	`, c.AccountID, c.Email, c.ManagerName, c.Phone, c.Score)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) GetContactByID(id int64) (models.Contact, error) {
	row := s.db.QueryRow(`SELECT `+contactSelectCols+` FROM contacts WHERE id = ?`, id)
	return scanContact(row)
}

func (s *Store) GetContactByEmail(email string) (models.Contact, error) {
	row := s.db.QueryRow(`SELECT `+contactSelectCols+` FROM contacts WHERE email = ?`, strings.TrimSpace(email))
	return scanContact(row)
}

func (s *Store) ListContactsByAccountID(accountID int64) ([]models.Contact, error) {
	rows, err := s.db.Query(`SELECT `+contactSelectCols+` FROM contacts WHERE account_id = ? ORDER BY score DESC, id ASC`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Contact
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Store) ListContactIDsByAccountIDs(accountIDs []int64) ([]int64, error) {
	if len(accountIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(accountIDs))
	args := make([]interface{}, len(accountIDs))
	for i, id := range accountIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `SELECT id FROM contacts WHERE account_id IN (` + strings.Join(placeholders, ",") + `)`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) UpdateContact(id int64, c models.Contact) error {
	email := strings.TrimSpace(c.Email)
	if email == "" || !strings.Contains(email, "@") {
		return fmt.Errorf("邮箱格式无效")
	}
	existing, err := s.GetContactByEmail(email)
	if err == nil && existing.ID != id {
		return ErrContactEmailTaken
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var oldEmail string
	if err := tx.QueryRow(`SELECT COALESCE(email, '') FROM contacts WHERE id = ?`, id).Scan(&oldEmail); err != nil && err != sql.ErrNoRows {
		return err
	} else if err == nil {
		if err := rememberOldEmail(tx, id, oldEmail, email); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`
		UPDATE contacts SET email = ?, manager_name = ?, phone = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?
	`, email, strings.TrimSpace(c.ManagerName), strings.TrimSpace(c.Phone), id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteContact(id int64) (accountID int64, accountDeleted bool, err error) {
	contact, err := s.GetContactByID(id)
	if err != nil {
		return 0, false, err
	}
	accountID = contact.AccountID
	if _, err := s.db.Exec(`DELETE FROM contacts WHERE id = ?`, id); err != nil {
		return 0, false, err
	}
	n, err := s.CountContactsByAccount(accountID)
	if err != nil {
		return accountID, false, err
	}
	if n > 0 {
		return accountID, false, nil
	}
	if err := s.DeleteAccountIfEmpty(accountID); err != nil {
		return accountID, false, err
	}
	return accountID, true, nil
}

func (s *Store) UpsertContactFields(email string, accountID int64, managerName, phone string) (models.Contact, bool, error) {
	existing, err := s.GetContactByEmail(email)
	if err == nil {
		patch := existing
		if strings.TrimSpace(managerName) != "" {
			patch.ManagerName = managerName
		}
		if strings.TrimSpace(phone) != "" {
			patch.Phone = phone
		}
		if err := s.UpdateContact(existing.ID, patch); err != nil {
			return models.Contact{}, false, err
		}
		got, err := s.GetContactByID(existing.ID)
		return got, true, err
	}
	if err != sql.ErrNoRows {
		return models.Contact{}, false, err
	}
	newContact := models.Contact{
		AccountID:   accountID,
		Email:       email,
		ManagerName: managerName,
		Phone:       phone,
		Score:       50,
	}
	id, err := s.CreateContact(&newContact)
	if err != nil {
		return models.Contact{}, false, err
	}
	got, err := s.GetContactByID(id)
	return got, false, err
}

func (s *Store) MoveContactToAccount(contactID, accountID int64) error {
	_, err := s.db.Exec(`UPDATE contacts SET account_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, accountID, contactID)
	return err
}

func (s *Store) SplitContactToNewAccount(contactID int64) (int64, error) {
	contact, err := s.GetContactByID(contactID)
	if err != nil {
		return 0, err
	}
	acc, err := s.GetAccountByID(contact.AccountID)
	if err != nil {
		return 0, err
	}

	displayName := acc.DisplayName
	if displayName == "" {
		local := contact.Email
		if at := strings.Index(local, "@"); at > 0 {
			displayName = local[:at]
		} else {
			displayName = "未命名店铺"
		}
	}

	newAcc := models.Account{
		DisplayName: displayName + " (拆分)",
		MatchStatus: "orphan",
	}
	newID, err := s.CreateAccount(&newAcc)
	if err != nil {
		return 0, err
	}
	// 拆出来的店还归原来的负责人，不是谁点的归谁。
	if _, err := s.db.Exec(`UPDATE accounts SET owner_user_id = (SELECT owner_user_id FROM accounts WHERE id = ?) WHERE id = ?`, acc.ID, newID); err != nil {
		return 0, err
	}
	if err := s.MoveContactToAccount(contactID, newID); err != nil {
		return 0, err
	}
	if err := s.carryIfEmptied(acc.ID, newID); err != nil {
		return 0, err
	}
	if err := s.DeleteAccountIfEmpty(acc.ID); err != nil {
		return 0, err
	}
	return newID, nil
}
