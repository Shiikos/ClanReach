package store

import "strings"

// ContactWhatsAppByAccount 返回这家店每个联系人自己填的 WhatsApp 号码（联系人 id → 号码）。
func (s *Store) ContactWhatsAppByAccount(accountID int64) (map[int64]string, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(whatsapp, '') FROM contacts WHERE account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var wa string
		if err := rows.Scan(&id, &wa); err != nil {
			return nil, err
		}
		if wa = strings.TrimSpace(wa); wa != "" {
			out[id] = wa
		}
	}
	return out, rows.Err()
}

// SetContactWhatsApp 保存某个联系人自己的 WhatsApp 号码；空字符串表示清空（改用他的电话）。
func (s *Store) SetContactWhatsApp(contactID int64, number string) error {
	_, err := s.db.Exec(`UPDATE contacts SET whatsapp = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, strings.TrimSpace(number), contactID)
	return err
}
