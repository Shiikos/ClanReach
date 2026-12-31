package store

import "database/sql"

// 联系人改邮箱后，以前的发信和回信记的还是旧邮箱。contact_old_emails 记下「旧邮箱 → 联系人」，
// 查往来时新旧邮箱都算这个人的。名单里还是旧邮箱的，发信、跟进时改发到他现在的邮箱。

// contactEmailsSQL 是每个联系人用过的所有邮箱：contact_id, account_id, email（小写、去空格）, role, is_old。
// 旧邮箱现在是另一个联系人在用时，归现在用它的人。同一个邮箱最多一行，JOIN 时不会重复计数。
const contactEmailsSQL = `(
	SELECT id AS contact_id, account_id, LOWER(TRIM(email)) AS email, COALESCE(role, '') AS role, 0 AS is_old FROM contacts
	UNION ALL
	SELECT oc.id, oc.account_id, o.email, COALESCE(oc.role, ''), 1
	FROM contact_old_emails o JOIN contacts oc ON oc.id = o.contact_id
	WHERE NOT EXISTS (SELECT 1 FROM contacts x WHERE LOWER(TRIM(x.email)) = o.email))`

// sameContactEmailsSQL 是「和 ? 同一个联系人用过的所有邮箱，加上它自己」。参数：email, email（小写、去空格）。
const sameContactEmailsSQL = `(
	SELECT c2.email FROM ` + contactEmailsSQL + ` c1
	JOIN ` + contactEmailsSQL + ` c2 ON c2.contact_id = c1.contact_id
	WHERE c1.email = ? UNION SELECT ?)`

// currentEmail 把联系人改掉的旧邮箱换成他现在的邮箱；不是旧邮箱（或现在有别人在用）时原样返回，changed 为 false。
func (s *Store) currentEmail(email string) (current string, changed bool, err error) {
	err = s.db.QueryRow(`SELECT ct.email FROM `+contactEmailsSQL+` ce JOIN contacts ct ON ct.id = ce.contact_id
		WHERE ce.is_old = 1 AND ce.email = ? LIMIT 1`, normEmail(email)).Scan(&current)
	if err == sql.ErrNoRows {
		return email, false, nil
	}
	if err != nil {
		return email, false, err
	}
	return current, true, nil
}

// SameContact 判断两个邮箱是不是同一个联系人的（改过邮箱）。
func (s *Store) SameContact(a, b string) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM `+sameContactEmailsSQL+` WHERE email = ?`, normEmail(a), normEmail(a), normEmail(b)).Scan(&n)
	return n > 0
}

// rememberOldEmail 联系人的邮箱从 oldEmail 改成 newEmail 时记下旧的；改回以前用过的邮箱时去掉那条记录。
func rememberOldEmail(tx *sql.Tx, contactID int64, oldEmail, newEmail string) error {
	oldEmail, newEmail = normEmail(oldEmail), normEmail(newEmail)
	if oldEmail == newEmail {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM contact_old_emails WHERE email = ? AND contact_id = ?`, newEmail, contactID); err != nil {
		return err
	}
	if oldEmail == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO contact_old_emails (email, contact_id) VALUES (?, ?)
		ON CONFLICT(email) DO UPDATE SET contact_id = excluded.contact_id, changed_at = CURRENT_TIMESTAMP`, oldEmail, contactID)
	return err
}
