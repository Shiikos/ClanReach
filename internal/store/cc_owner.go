package store

import (
	"strings"

	"clanreach/internal/services"
)

// 同一家店在一轮里只发一封信。
// 一轮里同一家店可能有好几行收件人（比如按客户选店时，TO 和抄送的人都被选进来了）。
// 每一行发信时都会按店里的分法改投给 TO、抄送其他人，不处理的话这家店会收到好几封一样的信，
// 而且抄送人那一行写的称呼是抄送人的名字。

// SameStoreFirstMailOwner 返回这一轮里已经负责给 to 这家店发第一封信的另一行收件人的 id；没有返回 0。
// 算「已负责」的：已经发给 to 的行（不管它原来是谁），包括无法确认是否已送达的；或者这一行不是 TO 本人时，TO 本人那一行还在等着发。
func (s *Store) SameStoreFirstMailOwner(campaignID, recipientID int64, recipientEmail, to string) (int64, error) {
	to = normEmail(to)
	redirected := 0
	if normEmail(recipientEmail) != to {
		redirected = 1
	}
	var id int64
	err := s.db.QueryRow(`
		SELECT o.id FROM recipients o
		WHERE o.campaign_id = ? AND o.id <> ? AND (
			((o.status IN ('sending', 'sent', 'read', 'replied') OR (o.status = 'failed' AND INSTR(COALESCE(o.last_error, ''), ?) > 0)) AND LOWER(TRIM(COALESCE(NULLIF(o.to_addr, ''), o.email))) IN `+sameContactEmailsSQL+`)
			OR (? = 1 AND LOWER(TRIM(o.email)) = ? AND o.status IN ('pending', 'scheduled', 'ab_hold'))
		)
		ORDER BY o.id LIMIT 1`, campaignID, recipientID, services.DeliveryUnknownNote, to, to, redirected, to).Scan(&id)
	if err != nil {
		return 0, nil
	}
	return id, nil
}

// SameStoreFollowupOwner 跟进信用：这一轮里这家店（实际 TO 是 to）已经发出过第一封的行里，挑一行负责发跟进。
// TO 改过邮箱的，发到旧邮箱的那一行也算。优先 TO 本人那一行，没有就用 id 最小的一行。返回负责的那一行的 id（可能就是 recipientID 自己）。
func (s *Store) SameStoreFollowupOwner(campaignID, recipientID int64, to string) int64 {
	to = normEmail(to)
	var id int64
	err := s.db.QueryRow(`
		SELECT o.id FROM recipients o
		WHERE o.campaign_id = ? AND o.sent_at IS NOT NULL
		  AND o.status IN ('sent', 'read', 'replied')
		  AND LOWER(TRIM(COALESCE(NULLIF(o.to_addr, ''), o.email))) IN `+sameContactEmailsSQL+`
		ORDER BY (LOWER(TRIM(o.email)) IN `+sameContactEmailsSQL+`) DESC, o.id LIMIT 1`, campaignID, to, to, to, to).Scan(&id)
	if err != nil || id == 0 {
		return recipientID
	}
	return id
}

// MarkRecipientSkipped 这一行不单独发了（比如同一家店已经有一封信），写明原因。
func (s *Store) MarkRecipientSkipped(id int64, reason string) error {
	_, err := s.db.Exec(`UPDATE recipients SET status = 'skipped', last_error = ? WHERE id = ?`, strings.TrimSpace(reason), id)
	return err
}

// ContactNameForEmail 返回这个邮箱在客户库里的联系人名字，没有返回空。
func (s *Store) ContactNameForEmail(email string) string {
	var name string
	_ = s.db.QueryRow(`SELECT COALESCE(manager_name, '') FROM contacts WHERE LOWER(TRIM(email)) = ? ORDER BY id LIMIT 1`, normEmail(email)).Scan(&name)
	return strings.TrimSpace(name)
}
