package store

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

// replyStoreEmailSQL 是一封回信算在谁头上：对方用另一个邮箱回时算我们原来发给的那个人。
const replyStoreEmailSQL = `COALESCE((SELECT o.as_email FROM inbound_reply_info o WHERE o.source_id = ir.source_id AND o.as_email <> ''), LOWER(TRIM(ir.contact_email)))`

// IsOurAddress 为真表示这是系统里某个人的邮箱或登录邮箱。
func (s *Store) IsOurAddress(email string) (bool, error) {
	e := normEmail(email)
	var n int
	err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM mailboxes WHERE LOWER(from_email) = ? OR LOWER(imap_user) = ? OR LOWER(smtp_user) = ?)
		+ (SELECT COUNT(*) FROM users WHERE LOWER(email) = ?)`, e, e, e, e).Scan(&n)
	return n > 0, err
}

// FindReplyThread 按来信里引用的编号找它回的是我们哪封信。
func (s *Store) FindReplyThread(messageIDs []string, from string) (services.ReplyThread, bool, error) {
	m, ok, err := s.FindSentMail(messageIDs)
	if err != nil || !ok {
		return services.ReplyThread{}, false, err
	}
	return s.replyThread(m, from)
}

// FindKnownReplier 找以前用这个邮箱、在对话里回过信的人：他另写一封新信时没有引用编号。
func (s *Store) FindKnownReplier(from string) (services.ReplyThread, bool, error) {
	m := services.SentMail{Kind: services.SentReply}
	err := s.db.QueryRow(`SELECT ir.recipient_id FROM inbound_replies ir JOIN recipients r ON r.id = ir.recipient_id JOIN inbound_reply_info x ON x.source_id = ir.source_id
		WHERE LOWER(TRIM(ir.contact_email)) = ? AND x.as_email <> '' AND ir.mailbox_user_id IS ?
		ORDER BY ir.received_at DESC, ir.id DESC LIMIT 1`, normEmail(from), s.ownerArg()).Scan(&m.RecipientID)
	if errors.Is(err, sql.ErrNoRows) {
		return services.ReplyThread{}, false, nil
	}
	if err != nil {
		return services.ReplyThread{}, false, err
	}
	return s.replyThread(m, from)
}

// replyThread 算出这封信原来发给谁，以及 from 是不是信上没有的另一个邮箱。
func (s *Store) replyThread(m services.SentMail, from string) (services.ReplyThread, bool, error) {
	from = normEmail(from)
	t := services.ReplyThread{RecipientID: m.RecipientID}
	var email, to, cc, lastTo, lastCC string
	err := s.db.QueryRow(`
		SELECT r.campaign_id, LOWER(TRIM(r.email)), LOWER(TRIM(COALESCE(NULLIF(r.to_addr, ''), r.email))), LOWER(COALESCE(r.cc, '')),
		       COALESCE((SELECT to_addr FROM sent_messages m WHERE m.recipient_id = r.id AND m.kind <> 'reply' ORDER BY m.sent_at DESC, m.rowid DESC LIMIT 1), ''),
		       COALESCE((SELECT cc FROM sent_messages m WHERE m.recipient_id = r.id AND m.kind <> 'reply' ORDER BY m.sent_at DESC, m.rowid DESC LIMIT 1), '')
		FROM recipients r WHERE r.id = ?`, m.RecipientID).Scan(&t.CampaignID, &email, &to, &cc, &lastTo, &lastCC)
	if errors.Is(err, sql.ErrNoRows) {
		return services.ReplyThread{}, false, nil
	}
	if err != nil {
		return services.ReplyThread{}, false, err
	}
	original := firstNonEmpty(lastTo, to)
	known := []string{email, to}
	if m.Kind != services.SentReply { // 在系统里回的信可能就是发给另一个邮箱的，不能当成原收件人
		original = m.To
		known = append(known, m.CC...)
	}
	known = append(known, original)
	for _, e := range strings.Split(cc+","+lastCC, ",") {
		known = append(known, strings.TrimSpace(e))
	}
	if slices.Contains(known, from) {
		return t, true, nil
	}
	var same int // 同一个人改过邮箱
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM `+sameContactEmailsSQL+` WHERE email = ?`, original, original, from).Scan(&same); err != nil {
		return services.ReplyThread{}, false, err
	}
	if same == 0 {
		t.Original = original
	}
	return t, true, nil
}

// FindPossibleSender 找 from 像是哪位收件人的同事：公司域名一样，或者是同一家店里没在发信名单上的联系人。
// 只看这个人自己发过的信。
func (s *Store) FindPossibleSender(from string, before time.Time) (services.ReplyThread, bool, error) {
	from = normEmail(from)
	domain := services.EmailDomain(from)
	company := domain != "" && !services.IsFreeEmailDomain(domain) && !services.IsSharedPlatformHost(domain)
	if !company {
		domain = " 免费邮箱不按域名认 " // 带空格，和谁都对不上
	}
	at := "@" + domain
	rows, err := s.db.Query(`
		SELECT r.id, r.campaign_id, LOWER(TRIM(COALESCE(NULLIF(r.to_addr, ''), r.email))), COALESCE(a.website, ''),
		       SUBSTR(LOWER(TRIM(r.email)), -LENGTH(?1)) = ?1 OR SUBSTR(LOWER(TRIM(r.to_addr)), -LENGTH(?1)) = ?1
		       OR EXISTS (SELECT 1 FROM contacts x WHERE x.account_id = ct.account_id AND LOWER(TRIM(x.email)) = ?2)
		FROM recipients r JOIN campaigns c ON c.id = r.campaign_id
		LEFT JOIN `+contactEmailsSQL+` ct ON ct.email = LOWER(TRIM(r.email))
		LEFT JOIN accounts a ON a.id = ct.account_id
		WHERE r.sent_at IS NOT NULL AND r.sent_at <= ?3 AND c.owner_user_id IS ?4
		  AND (SUBSTR(LOWER(TRIM(r.email)), -LENGTH(?1)) = ?1 OR SUBSTR(LOWER(TRIM(r.to_addr)), -LENGTH(?1)) = ?1
		       OR INSTR(LOWER(COALESCE(a.website, '')), ?5) > 0
		       OR EXISTS (SELECT 1 FROM contacts x WHERE x.account_id = ct.account_id AND LOWER(TRIM(x.email)) = ?2))
		ORDER BY r.sent_at DESC, r.id DESC LIMIT 50`, at, from, formatDateTimeUTC(before), s.ownerArg(), domain)
	if err != nil {
		return services.ReplyThread{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var t services.ReplyThread
		var website string
		var sure sql.NullBool
		if err := rows.Scan(&t.RecipientID, &t.CampaignID, &t.Original, &website, &sure); err != nil {
			return services.ReplyThread{}, false, err
		}
		if sure.Bool || (company && services.StoreDomain(website) == domain) {
			return t, true, nil
		}
	}
	return services.ReplyThread{}, false, rows.Err()
}

// SeenInboundReply 为真表示这封信存过了：同一个位置，或者同一封信被挪到了别的文件夹。
func (s *Store) SeenInboundReply(r models.InboundReply) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM inbound_replies ir LEFT JOIN inbound_reply_info x ON x.source_id = ir.source_id WHERE ir.source_id = ?
		OR (mailbox_user_id IS ? AND LOWER(TRIM(contact_email)) = ? AND COALESCE(x.mail_id, '') = ? AND COALESCE(subject, '') = ? AND COALESCE(body, '') = ?
		    AND (COALESCE(x.mail_id, '') <> '' OR received_at = ?))`,
		r.SourceID, s.ownerArg(), normEmail(r.ContactEmail), normMessageID(r.MailID), r.Subject, r.Body, formatDateTimeUTC(r.ReceivedAt)).Scan(&n)
	return n > 0, err
}

// MarkThreadReplied 把对话里的这位收件人标成已回复，不管他现在是什么状态：收到了回信，说明信到了。
// from 是来信的邮箱，它退过信的话现在可以发了。scoreEmail 不为空、并且状态真的变了时给他加意向分。
func (s *Store) MarkThreadReplied(recipientID int64, from, scoreEmail string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE recipients SET status = 'replied', last_error = NULL,
		sent_at = COALESCE(sent_at, (SELECT MIN(sent_at) FROM sent_messages m WHERE m.recipient_id = recipients.id), CURRENT_TIMESTAMP)
		WHERE id = ? AND status <> 'replied'`, recipientID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM bounced_addresses WHERE email = ?`, normEmail(from)); err != nil {
		return false, err
	}
	if n > 0 && scoreEmail != "" {
		if _, err := tx.Exec(`UPDATE contacts SET score = `+clampedScoreExpr+`, updated_at = CURRENT_TIMESTAMP WHERE LOWER(TRIM(email)) = ?`, ReplyScore, normEmail(scoreEmail)); err != nil {
			return false, err
		}
	}
	return n > 0, tx.Commit()
}

// PostponeThread 推迟这一位收件人的自动跟进。
func (s *Store) PostponeThread(recipientID int64, until time.Time) (bool, error) {
	res, err := s.db.Exec(`UPDATE recipients SET followup_not_before = ? WHERE id = ? AND status IN ('sent', 'read')`, formatDateTimeUTC(until), recipientID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ---------- 可能是客户回信 ----------

// PossibleReply 是等用户确认的来信。
type PossibleReply struct {
	InboundReply
	StatusNew bool
}

// SeenPossibleReply 为真表示这封信存过、确认过或否认过，不用再问。
func (s *Store) SeenPossibleReply(r models.InboundReply) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM possible_replies WHERE source_id = ?
		OR (user_id IS ? AND from_email = ? AND mail_id = ? AND mail_id <> '' AND (body = ? OR status <> 'new'))`,
		r.SourceID, s.ownerArg(), normEmail(r.ContactEmail), normMessageID(r.MailID), r.Body).Scan(&n)
	return n > 0, err
}

// SavePossibleReply 存一封等确认的来信。返回是否新存入。
func (s *Store) SavePossibleReply(r models.InboundReply) (bool, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO possible_replies (source_id, user_id, recipient_id, campaign_id, as_email, from_email, from_name, subject, body, mail_id, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.SourceID, s.ownerArg(), r.RecipientID, r.CampaignID, normEmail(r.AsEmail), normEmail(r.ContactEmail), r.FromName, r.Subject, r.Body, normMessageID(r.MailID), formatDateTimeUTC(r.ReceivedAt))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

const possibleSelect = `
	SELECT p.id, p.source_id, p.recipient_id, p.campaign_id, COALESCE(c.name, ''), p.as_email, p.from_email, p.from_name, p.subject, p.body, p.mail_id, p.received_at,
	       p.status = 'new', COALESCE(a.id, 0), COALESCE(a.display_name, ''), COALESCE(a.country, '')
	FROM possible_replies p
	LEFT JOIN campaigns c ON c.id = p.campaign_id
	LEFT JOIN ` + contactEmailsSQL + ` ct ON ct.email = p.as_email
	LEFT JOIN accounts a ON a.id = ct.account_id`

func scanPossible(row interface{ Scan(...any) error }) (p PossibleReply, err error) {
	var at sql.NullString
	err = row.Scan(&p.ID, &p.SourceID, &p.RecipientID, &p.CampaignID, &p.CampaignName, &p.AsEmail, &p.ContactEmail, &p.FromName, &p.Subject, &p.Body, &p.MailID, &at,
		&p.StatusNew, &p.AccountID, &p.StoreName, &p.Country)
	p.ReceivedAt = timeOr(at)
	return p, err
}

// ListPossibleReplies 列出自己邮箱里还没确认的。
func (s *Store) ListPossibleReplies() ([]PossibleReply, error) {
	rows, err := s.db.Query(possibleSelect+` WHERE p.status = 'new' AND p.user_id IS ? ORDER BY p.received_at DESC, p.id DESC LIMIT 200`, s.ownerArg())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PossibleReply
	for rows.Next() {
		p, err := scanPossible(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) CountPossibleReplies() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM possible_replies WHERE status = 'new' AND user_id IS ?`, s.ownerArg()).Scan(&n)
	return n, err
}

func (s *Store) GetPossibleReply(id int64) (PossibleReply, error) {
	return scanPossible(s.db.QueryRow(possibleSelect+` WHERE p.id = ? AND p.user_id IS ?`, id, s.ownerArg()))
}

// FinishPossibleReply 记下用户的决定并清空内容：是客户回信的已经存到回信里，不是的不该留着。
func (s *Store) FinishPossibleReply(id int64, isReply bool) error {
	status := "dismissed"
	if isReply {
		status = "confirmed"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE possible_replies SET status = ?, from_name = '', subject = '', body = '' WHERE id = ? AND user_id IS ? AND status = 'new'`, status, id, s.ownerArg())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if !isReply { // 附件也不留，文件由 CleanAttachments 删
		if _, err := tx.Exec(`DELETE FROM inbound_attachments WHERE source_id = (SELECT source_id FROM possible_replies WHERE id = ?)
			AND source_id NOT IN (SELECT source_id FROM inbound_replies)`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// InboundReplyIDBySource 按来源编号找回信的编号。
func (s *Store) InboundReplyIDBySource(sourceID int64) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM inbound_replies WHERE source_id = ? AND mailbox_user_id IS ?`, sourceID, s.ownerArg()).Scan(&id)
	return id, err
}

// ---------- 其他文件夹的收信进度 ----------

func (s *Store) GetFolderState(account, folder string) (uidValidity, lastUID uint32, err error) {
	err = s.db.QueryRow(`SELECT validity, last_uid FROM mail_folders WHERE user_id = ? AND account_key = ? AND folder = ?`, s.owner, account, folder).Scan(&uidValidity, &lastUID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return uidValidity, lastUID, err
}

func (s *Store) SetFolderState(account, folder string, uidValidity, lastUID uint32) error {
	_, err := s.db.Exec(`INSERT INTO mail_folders (user_id, account_key, folder, validity, last_uid) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(user_id, account_key, folder) DO UPDATE SET validity = excluded.validity, last_uid = excluded.last_uid`, s.owner, account, folder, uidValidity, lastUID)
	return err
}

// SetFolderError 记下读这个文件夹失败的原因，成功时传空。返回和上次比有没有变。
func (s *Store) SetFolderError(account, folder, msg string) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO mail_folders (user_id, account_key, folder, error) SELECT ?, ?, ?, ? WHERE ? <> ''
		OR EXISTS (SELECT 1 FROM mail_folders WHERE user_id = ? AND account_key = ? AND folder = ?)
		ON CONFLICT(user_id, account_key, folder) DO UPDATE SET error = excluded.error WHERE error <> excluded.error`,
		s.owner, account, folder, msg, msg, s.owner, account, folder)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// forgetFolders 忘掉这个人别的收信账号的进度；keep 为空时全忘掉。以后再换回来时只看新来的信。
func (s *Store) forgetFolders(userID int64, keep string) error {
	_, err := s.db.Exec(`DELETE FROM mail_folders WHERE user_id = ? AND account_key <> ?`, userID, keep)
	return err
}
