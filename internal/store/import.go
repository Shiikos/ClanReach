package store

import (
	"database/sql"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

// ImportRowInput is one row from Excel or campaign upsert.
type ImportRowInput struct {
	RowNum      int
	Email       string
	StoreName   string
	Website     string
	Phone       string
	ManagerName string
	Address     string
	State       string
	ZipCode     string
	Country     string
	AccountKey  string
	ScoreSet    bool
	ScoreValue  int
	FillOnly    bool // 只补空白，不改已有的店铺和联系人资料（新建轮次、往轮次加人时用）
}

// ImportBatchContext tracks account_key mappings within a single import batch.
type ImportBatchContext struct {
	AccountKeyMap map[string]int64
}

func (ctx *ImportBatchContext) accountKeyID(key string) (int64, bool) {
	if ctx == nil || ctx.AccountKeyMap == nil || strings.TrimSpace(key) == "" {
		return 0, false
	}
	id, ok := ctx.AccountKeyMap[strings.TrimSpace(key)]
	return id, ok
}

func (ctx *ImportBatchContext) setAccountKey(key string, accountID int64) {
	if ctx == nil {
		return
	}
	if ctx.AccountKeyMap == nil {
		ctx.AccountKeyMap = make(map[string]int64)
	}
	key = strings.TrimSpace(key)
	if key != "" {
		ctx.AccountKeyMap[key] = accountID
	}
}

type attachResult struct {
	AccountID int64
	Reason    string
	Merged    bool
	IsNew     bool
	IsUpdate  bool
}

// ImportContacts processes multiple rows and returns a report plus contact IDs
// that need AI scoring (newly created contacts without an Excel score).
func (s *Store) ImportContacts(rows []ImportRowInput) (*models.ImportReport, []int64, error) {
	ctx := &ImportBatchContext{AccountKeyMap: make(map[string]int64)}
	report := &models.ImportReport{Total: len(rows)}
	var scoreQueue []int64

	for _, row := range rows {
		res, err := s.ImportContactRow(row, ctx)
		if err != nil {
			return nil, nil, err
		}
		if res.IsUpdate {
			report.Updated++
		} else {
			report.Imported++
		}
		if res.Reason == "fuzzy_name_country" || res.Reason == "account_key" {
			report.Warnings = append(report.Warnings, models.ImportWarning{
				Row:              row.RowNum,
				Email:            row.Email,
				Reason:           res.Reason,
				MatchedAccountID: res.AccountID,
			})
		}
		if res.Merged {
			report.MergedAccounts++
		}
		if !res.IsUpdate && res.Reason != "" && res.Reason != "new_orphan" {
			report.NewContactsOnExistingAccount++
		}
		acc, err := s.GetAccountByID(res.AccountID)
		if err == nil && acc.MatchStatus == "orphan" {
			report.OrphanAccounts++
		}
		contact, err := s.GetContactByEmail(row.Email)
		if err != nil {
			return nil, nil, err
		}
		if row.ScoreSet {
			if err := s.SetCustomerScore(contact.ID, row.ScoreValue); err != nil {
				return nil, nil, err
			}
		} else if res.IsNew {
			scoreQueue = append(scoreQueue, contact.ID)
		}
	}
	return report, scoreQueue, nil
}

// ImportContactRow 写入一个联系人，并决定他归哪家店：
//   - 邮箱已经在库里：留在原来的店，不搬家。只有两种例外：导入表里用 account_key 指定了同一家店，
//     或者原来的店只是光有邮箱时建的占位店。
//   - 新邮箱：官网域名、电话、公司邮箱域名对得上，或者店名相近而且地址一样，并且资料没有冲突，
//     才挂到已有的店，这时只补那家店的空白；拿不准就新建一家，保持分开。
//
// 任何情况下都不会把两家已有的店合并。
func (s *Store) ImportContactRow(row ImportRowInput, ctx *ImportBatchContext) (attachResult, error) {
	email := strings.TrimSpace(strings.ToLower(row.Email))
	if email == "" {
		return attachResult{}, sql.ErrNoRows
	}

	contact, err := s.GetContactByEmail(email)
	if err == nil {
		return s.updateExistingContact(contact, email, row, ctx)
	}
	if err != sql.ErrNoRows {
		return attachResult{}, err
	}

	targetID, reason, err := s.resolveAccountID(row, ctx)
	if err != nil {
		return attachResult{}, err
	}
	if targetID != 0 {
		if err := s.FillAccountBlanks(targetID, accountFromRow(row)); err != nil {
			return attachResult{}, err
		}
	} else {
		if targetID, err = s.createOrphanAccountFromRow(row); err != nil {
			return attachResult{}, err
		}
		reason = "new_orphan"
	}
	s.rememberAccountKey(targetID, row, ctx)
	if _, _, err := s.UpsertContactFields(email, targetID, row.ManagerName, row.Phone); err != nil {
		return attachResult{}, err
	}
	return attachResult{AccountID: targetID, Reason: reason, IsNew: true}, nil
}

func (s *Store) updateExistingContact(contact models.Contact, email string, row ImportRowInput, ctx *ImportBatchContext) (attachResult, error) {
	res := attachResult{AccountID: contact.AccountID, Reason: "keep_current", IsUpdate: true}
	acc, err := s.GetAccountByID(contact.AccountID)
	if err != nil {
		return attachResult{}, err
	}

	targetID, reason := int64(0), ""
	if isPlaceholderAccount(acc, email) {
		if targetID, reason, err = s.resolveAccountID(row, ctx); err != nil {
			return attachResult{}, err
		}
	} else if targetID, err = s.accountIDByKey(row, ctx); err != nil {
		return attachResult{}, err
	} else if targetID != 0 {
		reason = "account_key"
	}

	if targetID != 0 && targetID != contact.AccountID {
		if err := s.MoveContactToAccount(contact.ID, targetID); err != nil {
			return attachResult{}, err
		}
		if err := s.DropPlaceholderInto(contact.AccountID, targetID, email); err != nil {
			return attachResult{}, err
		}
		if err := s.FillAccountBlanks(targetID, accountFromRow(row)); err != nil {
			return attachResult{}, err
		}
		res.AccountID, res.Reason, res.Merged = targetID, reason, true
	} else if row.FillOnly {
		if err := s.FillAccountBlanks(contact.AccountID, accountFromRow(row)); err != nil {
			return attachResult{}, err
		}
	} else if err := s.EnrichAccount(contact.AccountID, accountFromRow(row)); err != nil {
		return attachResult{}, err
	}
	s.rememberAccountKey(res.AccountID, row, ctx)

	name, phone := row.ManagerName, row.Phone
	if row.FillOnly {
		if strings.TrimSpace(contact.ManagerName) != "" {
			name = ""
		}
		if strings.TrimSpace(contact.Phone) != "" {
			phone = ""
		}
	}
	if _, _, err := s.UpsertContactFields(email, res.AccountID, name, phone); err != nil {
		return attachResult{}, err
	}
	return res, nil
}

func (s *Store) rememberAccountKey(accountID int64, row ImportRowInput, ctx *ImportBatchContext) {
	if strings.TrimSpace(row.AccountKey) != "" {
		_ = s.SetAccountKey(accountID, row.AccountKey)
		ctx.setAccountKey(row.AccountKey, accountID)
	}
}

// accountIDByKey 按导入表里指定的 account_key 找店，没有返回 0。
func (s *Store) accountIDByKey(row ImportRowInput, ctx *ImportBatchContext) (int64, error) {
	key := strings.TrimSpace(row.AccountKey)
	if key == "" {
		return 0, nil
	}
	if id, ok := ctx.accountKeyID(key); ok {
		return id, nil
	}
	acc, err := s.GetAccountByAccountKey(key)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	ctx.setAccountKey(key, acc.ID)
	return acc.ID, nil
}

// resolveAccountID 给还没有店的联系人找库里已有的店，没有把握返回 0。
func (s *Store) resolveAccountID(row ImportRowInput, ctx *ImportBatchContext) (int64, string, error) {
	if id, err := s.accountIDByKey(row, ctx); err != nil || id != 0 {
		return id, "account_key", err
	}

	want := services.StoreIdentity{Website: row.Website, Phone: row.Phone, Address: row.Address, State: row.State, Country: row.Country}
	fits := func(a models.Account) bool {
		return !services.StoresConflict(want, services.StoreIdentity{Website: a.Website, Phone: a.Phone, Address: a.Address, State: a.State, Country: a.Country})
	}

	if domain := services.StoreDomain(row.Website); domain != "" {
		if acc, err := s.GetAccountByDomain(domain); err == nil && fits(acc) {
			return acc.ID, "domain", nil
		}
	}

	if phoneNorm := services.NormalizePhoneForMatch(row.Phone); phoneNorm != "" {
		if acc, err := s.GetAccountByPhoneNorm(phoneNorm); err == nil && fits(acc) {
			return acc.ID, "phone", nil
		}
	}

	if d := services.EmailDomain(row.Email); d != "" && !services.IsFreeEmailDomain(d) && !services.IsSharedPlatformHost(d) {
		if acc, err := s.GetAccountByDomain(d); err == nil && fits(acc) {
			return acc.ID, "email_domain", nil
		}
	}

	// 店名相近只是线索，要地址也一样才算同一家。
	if strings.TrimSpace(row.StoreName) != "" && strings.TrimSpace(row.Address) != "" {
		accounts, err := s.ListAccountsForFuzzyMatch(row.Country)
		if err != nil {
			return 0, "", err
		}
		var candidates []services.FuzzyAccountCandidate
		for _, a := range accounts {
			if services.SameAddress(row.Address, a.Address) && fits(a) {
				candidates = append(candidates, services.FuzzyAccountCandidate{AccountID: a.ID, DisplayName: a.DisplayName, Country: a.Country})
			}
		}
		if id, reason, _ := services.MatchAccountByFuzzyName(row.StoreName, row.Country, candidates, 0.85); id != 0 {
			return id, reason, nil
		}
	}

	return 0, "", nil
}

func (s *Store) createOrphanAccountFromRow(row ImportRowInput) (int64, error) {
	acc := accountFromRow(row)
	if strings.TrimSpace(acc.DisplayName) == "" {
		if local, _, ok := strings.Cut(row.Email, "@"); ok && local != "" {
			acc.DisplayName = local
		} else {
			acc.DisplayName = "未命名店铺"
		}
	}
	return s.CreateAccount(&acc)
}

func accountFromRow(row ImportRowInput) models.Account {
	return models.Account{
		DisplayName: strings.TrimSpace(row.StoreName),
		Website:     row.Website,
		Phone:       services.NormalizePhoneForMatch(row.Phone),
		Address:     row.Address,
		State:       row.State,
		ZipCode:     row.ZipCode,
		Country:     row.Country,
		AccountKey:  row.AccountKey,
	}
}
