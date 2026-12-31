package store

import (
	"database/sql"
	"strings"
)

// 抄送（CC）：一家店发一封信，TO 一个人，抄送 0 到多个人。
// 角色记在 contacts.role 上：primary 是 TO，cc 是抄送，空的不参与群发（老数据都是空的，行为和以前一样）。

const (
	RolePrimary = "primary"
	RoleCC      = "cc"
)

// MailGroupMember 是店里参与群发的一个联系人。
type MailGroupMember struct {
	ContactID int64
	Email     string
	Name      string
	Role      string
	CCOff     bool
	Removed   bool // 退订或退过信
}

// accountGroup 读出一家店的联系人和角色。
func (s *Store) AccountMailGroup(accountID int64) ([]MailGroupMember, error) {
	rows, err := s.db.Query(`
		SELECT ct.id, ct.email, COALESCE(ct.manager_name, ''), COALESCE(ct.role, ''), COALESCE(ct.cc_off, 0),
		       CASE WHEN LOWER(TRIM(ct.email)) IN (SELECT email FROM do_not_contact)
		              OR LOWER(TRIM(ct.email)) IN `+bouncedEmailsSQL+`
		            THEN 1 ELSE 0 END
		FROM contacts ct WHERE ct.account_id = ? ORDER BY ct.id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailGroupMember
	for rows.Next() {
		var m MailGroupMember
		var off, removed int
		if err := rows.Scan(&m.ContactID, &m.Email, &m.Name, &m.Role, &off, &removed); err != nil {
			return nil, err
		}
		m.CCOff, m.Removed = off == 1, removed == 1
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) accountIDForEmail(email string) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT account_id FROM contacts WHERE LOWER(TRIM(email)) = ? LIMIT 1`, normEmail(email)).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

// NormalizeAccountRoles 保证一家店最多一个 TO；TO 退订或退信了，由第一个还能发的抄送人补上。
func (s *Store) NormalizeAccountRoles(accountID int64) error {
	g, err := s.AccountMailGroup(accountID)
	if err != nil || len(g) == 0 {
		return err
	}
	var primary *MailGroupMember
	for i := range g {
		if g[i].Role == RolePrimary {
			if primary == nil && !g[i].Removed {
				primary = &g[i]
				continue
			}
			// 多出来的 TO，或者已经不能发的 TO，降成抄送（不能发的人发信时会被跳过）。
			if _, err := s.db.Exec(`UPDATE contacts SET role = ? WHERE id = ?`, RoleCC, g[i].ContactID); err != nil {
				return err
			}
			g[i].Role = RoleCC
		}
	}
	if primary != nil {
		return nil
	}
	hadGroup := false
	for _, m := range g {
		if m.Role == RoleCC {
			hadGroup = true
		}
	}
	if !hadGroup {
		return nil
	}
	for _, m := range g {
		if m.Role == RoleCC && !m.Removed && !m.CCOff {
			if _, err := s.db.Exec(`UPDATE contacts SET role = ? WHERE id = ?`, RolePrimary, m.ContactID); err != nil {
				return err
			}
			// 还没发完的收件人改投给新的 TO。
			_, err := s.db.Exec(`
				UPDATE recipients SET to_addr = ?
				WHERE status IN ('pending', 'scheduled', 'ab_hold', 'sent', 'read')
				  AND LOWER(TRIM(email)) IN (SELECT LOWER(TRIM(email)) FROM contacts WHERE account_id = ?)`, m.Email, accountID)
			return err
		}
	}
	return nil
}

// MailPlan 算出发给 email 这一行收件人时实际的 TO 和抄送。
// 这个邮箱不在店里的群发组里（老数据、没分 TO/CC）时，只发给它自己。
// email 是联系人改掉的旧邮箱时，按他现在的邮箱算。
// to 为空表示这家店已经没人能发了。
func (s *Store) MailPlan(email string) (to string, cc []string, err error) {
	email, changed, err := s.currentEmail(email)
	if err != nil {
		return email, nil, err
	}
	accountID, err := s.accountIDForEmail(email)
	if err != nil || accountID == 0 {
		return email, nil, err
	}
	g, err := s.AccountMailGroup(accountID)
	if err != nil {
		return email, nil, err
	}
	inGroup := false
	for _, m := range g {
		if strings.EqualFold(strings.TrimSpace(m.Email), strings.TrimSpace(email)) && (m.Role == RolePrimary || m.Role == RoleCC) {
			inGroup = true
		}
		// 名单是按旧邮箱查的退订，换成新邮箱后要再看一次。
		if changed && m.Removed && m.Role == "" && strings.EqualFold(strings.TrimSpace(m.Email), strings.TrimSpace(email)) {
			return "", nil, nil
		}
	}
	if !inGroup {
		// 这一行记的 to_addr 可能是别人，发信前的退订检查看不到他本人。
		if dnc, err := s.IsDoNotContact(email); err != nil || dnc {
			return "", nil, err
		}
		return email, nil, nil
	}
	if err := s.NormalizeAccountRoles(accountID); err != nil {
		return email, nil, err
	}
	if g, err = s.AccountMailGroup(accountID); err != nil {
		return email, nil, err
	}
	for _, m := range g {
		if m.Role == RolePrimary && !m.Removed {
			to = m.Email
		}
	}
	if to == "" {
		return "", nil, nil
	}
	for _, m := range g {
		if m.Role == RoleCC && !m.Removed && !m.CCOff && !strings.EqualFold(m.Email, to) {
			cc = append(cc, m.Email)
		}
	}
	return to, cc, nil
}

// SetAccountMailRoles 按名单里的分法记角色：to 是 TO，ccs 是抄送，这家店的其他人不参与群发。
// 新名单分法不一样时以新名单为准。
func (s *Store) SetAccountMailRoles(accountID int64, to string, ccs []string) error {
	if accountID == 0 || strings.TrimSpace(to) == "" {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE contacts SET role = '' WHERE account_id = ?`, accountID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE contacts SET role = ?, cc_off = 0 WHERE account_id = ? AND LOWER(TRIM(email)) = ?`, RolePrimary, accountID, normEmail(to)); err != nil {
		return err
	}
	for _, e := range ccs {
		if normEmail(e) == normEmail(to) {
			continue
		}
		if _, err := tx.Exec(`UPDATE contacts SET role = ?, cc_off = 0 WHERE account_id = ? AND LOWER(TRIM(email)) = ?`, RoleCC, accountID, normEmail(e)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetContactAsTO 把这个联系人设为这家店的 TO，原来的 TO 改成抄送。
func (s *Store) SetContactAsTO(contactID int64) error {
	var accountID int64
	if err := s.db.QueryRow(`SELECT account_id FROM contacts WHERE id = ?`, contactID).Scan(&accountID); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var grouped int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM contacts WHERE account_id = ? AND COALESCE(role, '') <> ''`, accountID).Scan(&grouped); err != nil {
		return err
	}
	if grouped == 0 {
		// 第一次分 TO / 抄送：其他人默认抄送，不想抄送的可以关掉。
		if _, err := tx.Exec(`UPDATE contacts SET role = ? WHERE account_id = ?`, RoleCC, accountID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE contacts SET role = ? WHERE account_id = ? AND role = ?`, RoleCC, accountID, RolePrimary); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE contacts SET role = ?, cc_off = 0 WHERE id = ?`, RolePrimary, contactID); err != nil {
		return err
	}
	// 还没发完的收件人改投给新的 TO。
	var email string
	if err := tx.QueryRow(`SELECT email FROM contacts WHERE id = ?`, contactID).Scan(&email); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE recipients SET to_addr = ?
		WHERE status IN ('pending', 'scheduled', 'ab_hold', 'sent', 'read')
		  AND LOWER(TRIM(email)) IN (SELECT LOWER(TRIM(email)) FROM contacts WHERE account_id = ?)`, email, accountID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetContactCC 打开或关掉一个联系人的抄送。打开时，不参与群发的人也加进抄送。
func (s *Store) SetContactCC(contactID int64, on bool) error {
	if on {
		_, err := s.db.Exec(`UPDATE contacts SET cc_off = 0, role = CASE WHEN COALESCE(role, '') = '' THEN ? ELSE role END WHERE id = ?`, RoleCC, contactID)
		return err
	}
	_, err := s.db.Exec(`UPDATE contacts SET cc_off = 1 WHERE id = ? AND COALESCE(role, '') <> ?`, contactID, RolePrimary)
	return err
}

// AddNewContactAsCC 在已经分了 TO / 抄送的店里，把还没角色的这个联系人设成抄送（打开）。
// 店里还没分过的（老数据）不动，仍然每人一封。
func (s *Store) AddNewContactAsCC(contactID int64) error {
	_, err := s.db.Exec(`
		UPDATE contacts SET role = ?, cc_off = 0
		WHERE id = ? AND COALESCE(role, '') = '' 
		  AND EXISTS (SELECT 1 FROM contacts o WHERE o.account_id = contacts.account_id AND o.role = ?)`, RoleCC, contactID, RolePrimary)
	return err
}

// SetRecipientEnvelope 记下这一行收件人实际发给的 TO 和抄送。
func (s *Store) SetRecipientEnvelope(recipientID int64, to string, cc []string) error {
	_, err := s.db.Exec(`UPDATE recipients SET to_addr = ?, cc = ? WHERE id = ?`, to, strings.Join(cc, ","), recipientID)
	return err
}

// sameStoreEmailsSQL 是「和 ? 同一家店、在群发组里的所有邮箱，加上它自己」，包括改掉的旧邮箱：
// 信发到旧邮箱、对方用新邮箱回，也认得出是同一个人。参数：email, email。
const sameStoreEmailsSQL = `(
	SELECT c2.email FROM ` + contactEmailsSQL + ` c1
	JOIN ` + contactEmailsSQL + ` c2 ON c2.account_id = c1.account_id
	WHERE c1.email = ? AND ((c1.role <> '' AND c2.role <> '') OR c1.contact_id = c2.contact_id)
	UNION SELECT ?)`

// RecipientEnvelope 返回这一行收件人实际发给的 TO 和抄送（没记过时 TO 就是 email）。
func (s *Store) RecipientEnvelope(recipientID int64) (string, []string, error) {
	var email, to, cc string
	err := s.db.QueryRow(`SELECT email, COALESCE(to_addr, ''), COALESCE(cc, '') FROM recipients WHERE id = ?`, recipientID).Scan(&email, &to, &cc)
	if err != nil {
		return "", nil, err
	}
	if to == "" {
		to = email
	}
	var list []string
	for _, e := range strings.Split(cc, ",") {
		if e = strings.TrimSpace(e); e != "" {
			list = append(list, e)
		}
	}
	return to, list, nil
}

// ReplyAllCC 是回复一封客户回信时要抄送的人：那一封原信的 TO 和抄送，加上这家店现在的抄送设置，
// 去掉回信的人自己和已经退订、退信的。
func (s *Store) ReplyAllCC(recipientID int64, replier string) []string {
	replier = strings.ToLower(strings.TrimSpace(replier))
	seen := map[string]bool{replier: true}
	var out []string
	add := func(e string) {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || seen[e] {
			return
		}
		seen[e] = true
		if dnc, err := s.IsDoNotContact(e); err != nil || dnc {
			return
		}
		if bounced, err := s.IsBouncedAddress(e); err != nil || bounced {
			return
		}
		out = append(out, e)
	}
	if recipientID > 0 {
		if to, cc, err := s.RecipientEnvelope(recipientID); err == nil {
			add(to)
			for _, e := range cc {
				add(e)
			}
		}
	}
	if to, cc, err := s.MailPlan(replier); err == nil && to != "" {
		add(to)
		for _, e := range cc {
			add(e)
		}
	}
	return out
}
