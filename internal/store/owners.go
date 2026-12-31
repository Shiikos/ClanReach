package store

import "fmt"

// 客户负责人只用来分工，不限制谁能看。

// Person 是一个用户，停用的也算。
type Person struct {
	ID     int64
	Name   string
	Active bool
}

func (s *Store) People() ([]Person, error) {
	rows, err := s.db.Query(`SELECT id, name, status = 'active' FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.ID, &p.Name, &p.Active); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AccountOwners 是每家店的负责人，没有负责人的不在里面。
func (s *Store) AccountOwners() (map[int64]int64, error) {
	return s.idPairs(`SELECT a.id, u.id FROM accounts a JOIN users u ON u.id = a.owner_user_id`)
}

// AccountOwnerCounts 是每个人负责几家店。
func (s *Store) AccountOwnerCounts() (map[int64]int64, error) {
	return s.idPairs(`SELECT owner_user_id, COUNT(*) FROM accounts WHERE owner_user_id IS NOT NULL GROUP BY owner_user_id`)
}

func (s *Store) idPairs(q string) (map[int64]int64, error) {
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var k, v int64
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SetAccountsOwner 把这些店分给一个人；userID 为 0 是改成没有负责人。返回改了几家。
func (s *Store) SetAccountsOwner(ids []int64, userID int64) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	for _, id := range ids {
		res, err := tx.Exec(`UPDATE accounts SET owner_user_id = NULLIF(?, 0) WHERE id = ?`, userID, id)
		if err != nil {
			return 0, fmt.Errorf("店铺 %d: %w", id, err)
		}
		k, _ := res.RowsAffected()
		n += int(k)
	}
	return n, tx.Commit()
}

// TransferAccounts 把一个人负责的店都转给另一个人。
func (s *Store) TransferAccounts(from, to int64) (int64, error) {
	res, err := s.db.Exec(`UPDATE accounts SET owner_user_id = ? WHERE owner_user_id = ?`, to, from)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
