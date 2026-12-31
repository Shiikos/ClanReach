package store

import "strings"

// RoundCustomer 是轮次里一个收件人在客户库里对应的店和联系人。
type RoundCustomer struct {
	AccountID   int64
	StoreName   string
	ContactName string
}

// CustomersByEmail 把客户库里所有联系人按邮箱（小写、去空格，包括改掉的旧邮箱）列出来，
// 轮次页用它把发信时的名单和客户库现在的数据对上。
func (s *Store) CustomersByEmail() (map[string]RoundCustomer, error) {
	rows, err := s.db.Query(`SELECT ce.email, ct.account_id, COALESCE(a.display_name, ''), COALESCE(ct.manager_name, '')
		FROM ` + contactEmailsSQL + ` ce JOIN contacts ct ON ct.id = ce.contact_id JOIN accounts a ON a.id = ct.account_id
		WHERE COALESCE(ce.email, '') != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]RoundCustomer{}
	for rows.Next() {
		var email string
		var rc RoundCustomer
		if err := rows.Scan(&email, &rc.AccountID, &rc.StoreName, &rc.ContactName); err != nil {
			return nil, err
		}
		rc.StoreName = strings.TrimSpace(rc.StoreName)
		rc.ContactName = strings.TrimSpace(rc.ContactName)
		out[email] = rc
	}
	return out, rows.Err()
}
