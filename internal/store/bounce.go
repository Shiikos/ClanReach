package store

import (
	"database/sql"
	"strings"
	"time"

	"clanreach/internal/services"
)

func normMessageID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if id != "" && !strings.HasPrefix(id, "<") {
		id = "<" + id + ">"
	}
	return id
}

func joinAddrs(list []string) string {
	out := make([]string, 0, len(list))
	for _, e := range list {
		if e = normEmail(e); e != "" {
			out = append(out, e)
		}
	}
	return strings.Join(out, ",")
}

// RecordSentMail 记下一封发出去的信。没有指定用谁的身份时，算这一轮负责人的。
func (s *Store) RecordSentMail(recipientID int64, kind, messageID, to string, cc []string) error {
	return recordSentMail(s.db, s.ownerArg(), recipientID, kind, messageID, to, cc)
}

func recordSentMail(db interface {
	Exec(string, ...any) (sql.Result, error)
}, owner any, recipientID int64, kind, messageID, to string, cc []string) error {
	_, err := db.Exec(`INSERT OR IGNORE INTO sent_messages (message_id, recipient_id, kind, to_addr, cc, user_id, sent_at)
		SELECT ?, r.id, ?, ?, ?, COALESCE(?, c.owner_user_id), ? FROM recipients r JOIN campaigns c ON c.id = r.campaign_id WHERE r.id = ?`,
		normMessageID(messageID), kind, normEmail(to), joinAddrs(cc), owner, formatDateTimeUTC(time.Now()), recipientID)
	return err
}

const sentMailSelect = `SELECT m.recipient_id, r.campaign_id, m.kind, m.to_addr, m.cc, LOWER(TRIM(r.email))
	FROM sent_messages m JOIN recipients r ON r.id = m.recipient_id JOIN campaigns c ON c.id = r.campaign_id`

func scanSentMail(row *sql.Row) (m services.SentMail, ok bool, err error) {
	var cc string
	if err = row.Scan(&m.RecipientID, &m.CampaignID, &m.Kind, &m.To, &cc, &m.Email); err == sql.ErrNoRows {
		return m, false, nil
	} else if err != nil {
		return m, false, err
	}
	for _, e := range strings.Split(cc, ",") {
		if e = strings.TrimSpace(e); e != "" {
			m.CC = append(m.CC, e)
		}
	}
	return m, true, nil
}

// FindSentMail 按 Message-ID 找我们发过的信，排在前面的编号优先。
func (s *Store) FindSentMail(messageIDs []string) (services.SentMail, bool, error) {
	for _, id := range messageIDs {
		m, ok, err := scanSentMail(s.db.QueryRow(sentMailSelect+` WHERE m.message_id = ?`, normMessageID(id)))
		if err != nil || ok {
			return m, ok, err
		}
	}
	return services.SentMail{}, false, nil
}

// FindSentMailTo 找在 before 之前从这个人的邮箱发给（或抄送给）addr 的最近一封。
func (s *Store) FindSentMailTo(addr string, before time.Time) (services.SentMail, bool, error) {
	e, at := normEmail(addr), formatDateTimeUTC(before)
	m, ok, err := scanSentMail(s.db.QueryRow(sentMailSelect+`
		WHERE (m.to_addr = ? OR INSTR(',' || m.cc || ',', ',' || ? || ',') > 0)
		  AND m.sent_at <= ? AND (m.user_id IS ? OR c.owner_user_id IS ?)
		ORDER BY m.sent_at DESC, m.rowid DESC LIMIT 1`, e, e, at, s.ownerArg(), s.ownerArg()))
	if err != nil || ok {
		return m, ok, err
	}
	// 很早以前发的信没存 Message-ID，按名单里的记录找。
	return scanSentMail(s.db.QueryRow(`
		SELECT id, campaign_id, 'first', to1, cc1, e1 FROM (
			SELECT r.id, r.campaign_id, r.sent_at, LOWER(TRIM(r.email)) AS e1,
			       COALESCE((SELECT u.email FROM unsubscribe_links u WHERE u.recipient_id = r.id ORDER BY u.created_at DESC, u.rowid DESC LIMIT 1),
			                LOWER(TRIM(COALESCE(NULLIF(r.to_addr, ''), r.email)))) AS to1,
			       REPLACE(LOWER(COALESCE(r.cc, '')), ' ', '') AS cc1
			FROM recipients r JOIN campaigns c ON c.id = r.campaign_id
			WHERE r.sent_at IS NOT NULL AND r.sent_at <= ? AND c.owner_user_id IS ?
			  AND NOT EXISTS (SELECT 1 FROM sent_messages m WHERE m.recipient_id = r.id AND m.kind = 'first'))
		WHERE to1 = ? OR INSTR(',' || cc1 || ',', ',' || ? || ',') > 0
		ORDER BY sent_at DESC, id DESC LIMIT 1`, at, s.ownerArg(), e, e))
}

// RecordBounce 把事后寄回来的退信记下来。同一封退信处理两次结果一样。
func (s *Store) RecordBounce(m services.SentMail, addr, reason string) (string, error) {
	addr = normEmail(addr)
	if addr != m.To {
		// 抄送人：和发信时被拒收一样，以后不再抄送他，TO 那一行不动。
		if dnc, err := s.IsDoNotContact(addr); err != nil || dnc {
			return services.BouncedAlready, err
		}
		if replied, err := s.hasRepliedFrom(addr); err != nil || replied {
			return services.BouncedReplied, err
		}
		return services.BouncedCC, s.AddDoNotContact(addr, "抄送时退信："+reason)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var status, target string
	if err := tx.QueryRow(`SELECT status, LOWER(TRIM(COALESCE(NULLIF(to_addr, ''), email))) FROM recipients WHERE id = ?`, m.RecipientID).Scan(&status, &target); err != nil {
		return "", err
	}
	did := services.BouncedAddress
	switch status {
	case "replied":
		return services.BouncedReplied, nil
	case "bounced":
		did = services.BouncedAlready
	case "sent", "read":
		// 在系统里回信时可能发到另一个邮箱，那个邮箱退信不算这位收件人退信。
		if m.Kind != services.SentReply || addr == m.Email || addr == target {
			did = services.BouncedTO
		}
	case "failed", "pending", "scheduled", "ab_hold":
		// 上次结果不明、还没重发的：现在知道地址不行了。已经换了收件人的可以继续发。
		if addr == target {
			did = services.BouncedTO
		}
	}
	if did == services.BouncedTO {
		if _, err := tx.Exec(`UPDATE recipients SET status = 'bounced', last_error = ? WHERE id = ?`, "对方退信："+reason, m.RecipientID); err != nil {
			return "", err
		}
	}
	if _, err := tx.Exec(`INSERT INTO bounced_addresses (email, recipient_id, reason) VALUES (?, ?, ?)
		ON CONFLICT(email) DO UPDATE SET recipient_id = excluded.recipient_id, reason = excluded.reason`, addr, m.RecipientID, reason); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	// 退信的是 TO 的话，这家店由第一个抄送人补上。
	if aid, err := s.accountIDForEmail(addr); err != nil {
		return "", err
	} else if aid > 0 {
		if err := s.NormalizeAccountRoles(aid); err != nil {
			return "", err
		}
	}
	return did, nil
}

func (s *Store) hasRepliedFrom(addr string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM inbound_replies WHERE LOWER(TRIM(contact_email)) = ? AND COALESCE(category, '') <> 'out_of_office'`, addr).Scan(&n)
	return n > 0, err
}

// IsBouncedAddress 为真表示寄到这个地址的信后来被退回过，不能再发。
func (s *Store) IsBouncedAddress(email string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM bounced_addresses WHERE email = ?`, normEmail(email)).Scan(&n)
	return n > 0, err
}

// bouncedEmailsSQL 是退过信的邮箱（小写）。名单里那一行的邮箱可能是抄送人、信发给的是别人，这时算实际退信的那个。
const bouncedEmailsSQL = `(
	SELECT LOWER(TRIM(r.email)) FROM recipients r WHERE r.status = 'bounced'
	  AND NOT EXISTS (SELECT 1 FROM bounced_addresses b WHERE b.recipient_id = r.id AND b.email <> LOWER(TRIM(r.email)))
	UNION SELECT email FROM bounced_addresses)`
