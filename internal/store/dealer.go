package store

import "strings"

// SetAccountDealer 标记这家店是不是老客户（已经在卖我们的货）。
func (s *Store) SetAccountDealer(accountID int64, on bool) error {
	v := 0
	if on {
		v = 1
	}
	_, err := s.db.Exec(`UPDATE accounts SET is_dealer = ? WHERE id = ?`, v, accountID)
	return err
}

// IsAccountDealer 返回这家店是不是老客户。
func (s *Store) IsAccountDealer(accountID int64) bool {
	var v int
	_ = s.db.QueryRow(`SELECT COALESCE(is_dealer, 0) FROM accounts WHERE id = ?`, accountID).Scan(&v)
	return v == 1
}

// DealerEmailSet 返回所有老客户店里联系人的邮箱（小写）。
func (s *Store) DealerEmailSet() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT LOWER(TRIM(ct.email)) FROM contacts ct JOIN accounts a ON a.id = ct.account_id WHERE COALESCE(a.is_dealer, 0) = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var e string
		if rows.Scan(&e) == nil && e != "" {
			out[strings.ToLower(e)] = true
		}
	}
	return out, rows.Err()
}

// DealerAccountIDs 返回所有老客户店铺的 ID。
func (s *Store) DealerAccountIDs() (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT id FROM accounts WHERE COALESCE(is_dealer, 0) = 1`)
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

// CountAccounts 返回库里一共多少家店。
func (s *Store) CountAccounts() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM accounts`).Scan(&n)
	return n, err
}
