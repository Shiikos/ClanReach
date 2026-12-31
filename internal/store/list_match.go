package store

import (
	"time"

	"clanreach/internal/models"
)

// FindStoreForRow 给名单里库中没有的邮箱找库里同一家店：按官网域名、电话、公司邮箱域名对。
// 只读，不改库。找不到返回 false。
func (s *Store) FindStoreForRow(email, website, phone string) (models.Account, bool) {
	return s.findStore(ImportRowInput{Email: email, Website: website, Phone: phone})
}

// FindStoreForCustomer 同上，但把名单里的店名、地址、州也算进去，和建轮次时真正归店的判断一致。
func (s *Store) FindStoreForCustomer(c models.Customer) (models.Account, bool) {
	return s.findStore(ImportRowInput{
		Email: c.Email, StoreName: c.StoreName, Website: c.Website, Phone: c.Phone,
		Address: c.Address, State: c.State, ZipCode: c.ZipCode, Country: c.Country,
	})
}

func (s *Store) findStore(row ImportRowInput) (models.Account, bool) {
	id, _, err := s.resolveAccountID(row, nil)
	if err != nil || id == 0 {
		return models.Account{}, false
	}
	acc, err := s.GetAccountByID(id)
	if err != nil {
		return models.Account{}, false
	}
	return acc, true
}

// AccountHistory 是这家店以前的往来：回复过没有、最后一次发信时间。
type AccountHistory struct {
	Replied  bool
	LastSent time.Time
}

// AccountHistoryFor 查这家店所有联系人的发信和回复记录。
func (s *Store) AccountHistoryFor(accountID int64) AccountHistory {
	var h AccountHistory
	var replied int
	var last string
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(CASE WHEN r.status = 'replied' THEN 1 ELSE 0 END), 0), COALESCE(MAX(r.sent_at), '')
		FROM recipients r JOIN `+contactEmailsSQL+` ct ON ct.email = LOWER(TRIM(r.email))
		WHERE ct.account_id = ?`, accountID).Scan(&replied, &last)
	h.Replied = replied == 1
	if last != "" {
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05", "2006-01-02T15:04:05Z"} {
			if t, err := time.Parse(layout, last); err == nil {
				h.LastSent = t
				break
			}
		}
	}
	return h
}
