package store

import (
	"fmt"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

// MergeAccountsOptions controls a manual account merge from the duplicate review UI.
type MergeAccountsOptions struct {
	IntoID           int64
	FromIDs          []int64
	FieldSources     map[string]int64
	ImportContactIDs []int64
}

// ListAccountsWithContactsForDuplicateScan loads all accounts and contacts for similarity detection.
func (s *Store) ListAccountsWithContactsForDuplicateScan() ([]services.DuplicateScanRow, error) {
	rows, err := s.db.Query(`SELECT ` + accountSelectCols + ` FROM accounts ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}

	var accounts []models.Account
	for rows.Next() {
		acc, err := scanAccount(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		accounts = append(accounts, acc)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]services.DuplicateScanRow, 0, len(accounts))
	for _, acc := range accounts {
		contacts, err := s.ListContactsByAccountID(acc.ID)
		if err != nil {
			return nil, err
		}
		briefs := make([]services.ContactBrief, 0, len(contacts))
		for _, c := range contacts {
			briefs = append(briefs, services.ContactBrief{
				ID:          c.ID,
				Email:       c.Email,
				ManagerName: c.ManagerName,
				Phone:       c.Phone,
			})
		}
		out = append(out, services.DuplicateScanRow{
			AccountID:   acc.ID,
			DisplayName: acc.DisplayName,
			Website:     acc.Website,
			Domain:      acc.Domain,
			Phone:       acc.Phone,
			Address:     acc.Address,
			State:       acc.State,
			ZipCode:     acc.ZipCode,
			Country:     acc.Country,
			Contacts:    briefs,
		})
	}
	return out, nil
}

// MergeAccountsWithOptions merges source accounts into a target using user-selected field sources.
func (s *Store) MergeAccountsWithOptions(opts MergeAccountsOptions) error {
	if opts.IntoID <= 0 {
		return fmt.Errorf("无效的目标店铺")
	}
	fromSet := make(map[int64]struct{}, len(opts.FromIDs))
	for _, id := range opts.FromIDs {
		if id == opts.IntoID {
			return fmt.Errorf("源店铺不能与目标店铺相同")
		}
		if id <= 0 {
			return fmt.Errorf("无效的源店铺 ID")
		}
		fromSet[id] = struct{}{}
	}
	if len(fromSet) == 0 {
		return fmt.Errorf("请至少选择一个待合并店铺")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	accounts := make(map[int64]models.Account)
	allIDs := append([]int64{opts.IntoID}, opts.FromIDs...)
	for _, id := range allIDs {
		row := tx.QueryRow(`SELECT `+accountSelectCols+` FROM accounts WHERE id = ?`, id)
		acc, err := scanAccount(row)
		if err != nil {
			return fmt.Errorf("店铺 %d 不存在", id)
		}
		accounts[id] = acc
	}

	merged := accounts[opts.IntoID]
	merged.DisplayName = pickAccountStringField(accounts, opts.FieldSources, "display_name", merged.DisplayName)
	merged.Website = pickAccountStringField(accounts, opts.FieldSources, "website", merged.Website)
	merged.Phone = pickAccountStringField(accounts, opts.FieldSources, "phone", merged.Phone)
	merged.Address = pickAccountStringField(accounts, opts.FieldSources, "address", merged.Address)
	merged.State = pickAccountStringField(accounts, opts.FieldSources, "state", merged.State)
	merged.ZipCode = pickAccountStringField(accounts, opts.FieldSources, "zip_code", merged.ZipCode)
	merged.Country = pickAccountStringField(accounts, opts.FieldSources, "country", merged.Country)

	domain := services.StoreDomain(merged.Website)
	if domain == "" {
		domain = services.StoreDomain(merged.Domain)
	}
	status := computeMatchStatus(domain, merged.DisplayName, merged.Phone)

	for fromID := range fromSet {
		if _, err := tx.Exec(`UPDATE accounts SET domain = NULL WHERE id = ?`, fromID); err != nil {
			return err
		}
	}

	_, err = tx.Exec(`
		UPDATE accounts SET
			display_name = ?, website = ?, domain = NULLIF(?, ''), phone = ?,
			address = ?, state = ?, zip_code = ?, country = ?,
			match_status = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, merged.DisplayName, merged.Website, domain, merged.Phone,
		merged.Address, merged.State, merged.ZipCode, merged.Country,
		status, opts.IntoID)
	if err != nil {
		return err
	}

	intoEmails := make(map[string]struct{})
	emailRows, err := tx.Query(`SELECT email FROM contacts WHERE account_id = ?`, opts.IntoID)
	if err != nil {
		return err
	}
	for emailRows.Next() {
		var email string
		if err := emailRows.Scan(&email); err != nil {
			emailRows.Close()
			return err
		}
		intoEmails[strings.ToLower(strings.TrimSpace(email))] = struct{}{}
	}
	emailRows.Close()
	if err := emailRows.Err(); err != nil {
		return err
	}

	importSet := make(map[int64]struct{}, len(opts.ImportContactIDs))
	for _, id := range opts.ImportContactIDs {
		importSet[id] = struct{}{}
	}

	for contactID := range importSet {
		row := tx.QueryRow(`SELECT `+contactSelectCols+` FROM contacts WHERE id = ?`, contactID)
		contact, err := scanContact(row)
		if err != nil {
			return fmt.Errorf("联系人 %d 不存在", contactID)
		}
		if contact.AccountID == opts.IntoID {
			continue
		}
		if _, ok := fromSet[contact.AccountID]; !ok {
			return fmt.Errorf("联系人 %d 不属于待合并店铺", contactID)
		}
		emailKey := strings.ToLower(strings.TrimSpace(contact.Email))
		if _, exists := intoEmails[emailKey]; exists {
			continue
		}
		if _, err := tx.Exec(`UPDATE contacts SET account_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, opts.IntoID, contactID); err != nil {
			return err
		}
		intoEmails[emailKey] = struct{}{}
	}

	// 按选的先后来：留下的店没有负责人时，用第一家有负责人的。
	for _, fromID := range opts.FromIDs {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM contacts WHERE account_id = ?`, fromID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if err := carryAccount(tx, fromID, opts.IntoID); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM accounts WHERE id = ?`, fromID); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func pickAccountStringField(accounts map[int64]models.Account, sources map[string]int64, field, fallback string) string {
	sourceID, ok := sources[field]
	if !ok || sourceID <= 0 {
		return fallback
	}
	acc, ok := accounts[sourceID]
	if !ok {
		return fallback
	}
	switch field {
	case "display_name":
		return acc.DisplayName
	case "website":
		return acc.Website
	case "phone":
		return acc.Phone
	case "address":
		return acc.Address
	case "state":
		return acc.State
	case "zip_code":
		return acc.ZipCode
	case "country":
		return acc.Country
	default:
		return fallback
	}
}
