package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"clanreach/config"
	"clanreach/internal/secret"
)

// As 返回以某个用户的身份工作的 Store：新建的数据记到他名下，发信用他的邮箱，只看得到他收到的回信。
// 不调用 As 的 Store 没有邮箱，也看不到任何人的回信。
func (s *Store) As(userID int64) *Store {
	c := *s
	c.owner = userID
	return &c
}

func (s *Store) ownerArg() any {
	if s.owner == 0 {
		return nil
	}
	return s.owner
}

// Mailbox 是一个人的发信和收信邮箱。
type Mailbox struct {
	UserID     int64
	Assigned   bool // 管理员分配的：本人能用，不能改
	From       string
	SenderName string
	Signature  string
	SMTPHost   string
	SMTPPort   int
	SMTPUser   string
	SMTPPass   string
	Security   string
	Auth       string
	IMAPHost   string
	IMAPPort   int
	IMAPUser   string
	IMAPPass   string // 空 = 和发信密码一样
	SaveToSent bool
	PollError  string // 上次收信失败的原因
}

// CanSend 为真表示能发信。
func (m *Mailbox) CanSend() bool { return m != nil && m.SMTPHost != "" && m.From != "" }

// CanRead 为真表示能读回信。
func (m *Mailbox) CanRead() bool {
	return m != nil && m.IMAPHost != "" && m.IMAPUser != "" && (m.IMAPPass != "" || m.SMTPPass != "")
}

func (m *Mailbox) imapPass() string {
	if m.IMAPPass != "" {
		return m.IMAPPass
	}
	return m.SMTPPass
}

const mailboxCols = `user_id, assigned, from_email, sender_name, signature, smtp_host, smtp_port, smtp_user, smtp_pass, smtp_security, smtp_auth,
	imap_host, imap_port, imap_user, imap_pass, save_to_sent, poll_error`

func passName(kind string, userID int64) string {
	return "mailbox_" + kind + ":" + strconv.FormatInt(userID, 10)
}

func (s *Store) openNamed(name, v string) (string, error) {
	if !secret.IsSealed(v) {
		return v, nil
	}
	if s.box == nil {
		return "", fmt.Errorf("%s 是加密的，但没有加载主密钥", name)
	}
	return s.box.Open(name, v)
}

func (s *Store) sealNamed(name, v string) (string, error) {
	if v == "" || s.box == nil {
		return v, nil
	}
	return s.box.Seal(name, v)
}

func (s *Store) scanMailbox(row interface{ Scan(...any) error }) (*Mailbox, error) {
	var m Mailbox
	if err := row.Scan(&m.UserID, &m.Assigned, &m.From, &m.SenderName, &m.Signature, &m.SMTPHost, &m.SMTPPort, &m.SMTPUser, &m.SMTPPass, &m.Security, &m.Auth,
		&m.IMAPHost, &m.IMAPPort, &m.IMAPUser, &m.IMAPPass, &m.SaveToSent, &m.PollError); err != nil {
		return nil, err
	}
	var err error
	if m.SMTPPass, err = s.openNamed(passName("smtp", m.UserID), m.SMTPPass); err != nil {
		return nil, err
	}
	m.IMAPPass, err = s.openNamed(passName("imap", m.UserID), m.IMAPPass)
	return &m, err
}

// GetMailbox 取一个人的邮箱；没有时返回 nil。
func (s *Store) GetMailbox(userID int64) (*Mailbox, error) {
	m, err := s.scanMailbox(s.db.QueryRow(`SELECT `+mailboxCols+` FROM mailboxes WHERE user_id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return m, err
}

// ActiveMailboxes 返回启用中的用户的邮箱，收信用。
func (s *Store) ActiveMailboxes() ([]*Mailbox, error) {
	rows, err := s.db.Query(`SELECT ` + mailboxCols + ` FROM mailboxes WHERE user_id IN (SELECT id FROM users WHERE status = 'active') ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Mailbox
	for rows.Next() {
		m, err := s.scanMailbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MailboxInfo 是用户管理里能看到的邮箱信息，不含密码。
type MailboxInfo struct {
	From     string
	Assigned bool
	CanSend  bool
}

func (s *Store) MailboxInfos() (map[int64]MailboxInfo, error) {
	rows, err := s.db.Query(`SELECT user_id, from_email, assigned, from_email != '' AND smtp_host != '' FROM mailboxes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]MailboxInfo{}
	for rows.Next() {
		var id int64
		var i MailboxInfo
		if err := rows.Scan(&id, &i.From, &i.Assigned, &i.CanSend); err != nil {
			return nil, err
		}
		out[id] = i
	}
	return out, rows.Err()
}

// SaveMailbox 存一个人的邮箱。换了收信的账号时，收信进度从头算（只读以后新来的信）。
func (s *Store) SaveMailbox(m *Mailbox) error {
	sp, err := s.sealNamed(passName("smtp", m.UserID), m.SMTPPass)
	if err != nil {
		return err
	}
	ip, err := s.sealNamed(passName("imap", m.UserID), m.IMAPPass)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO mailboxes (user_id, assigned, from_email, sender_name, signature, smtp_host, smtp_port, smtp_user, smtp_pass, smtp_security, smtp_auth,
			imap_host, imap_port, imap_user, imap_pass, save_to_sent, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET assigned = excluded.assigned, from_email = excluded.from_email, sender_name = excluded.sender_name, signature = excluded.signature,
			smtp_host = excluded.smtp_host, smtp_port = excluded.smtp_port, smtp_user = excluded.smtp_user, smtp_pass = excluded.smtp_pass,
			smtp_security = excluded.smtp_security, smtp_auth = excluded.smtp_auth, imap_pass = excluded.imap_pass, save_to_sent = excluded.save_to_sent,
			poll_validity = CASE WHEN imap_host = excluded.imap_host AND imap_user = excluded.imap_user THEN poll_validity ELSE 0 END,
			poll_uid = CASE WHEN imap_host = excluded.imap_host AND imap_user = excluded.imap_user THEN poll_uid ELSE 0 END,
			poll_error = '', imap_host = excluded.imap_host, imap_port = excluded.imap_port, imap_user = excluded.imap_user, updated_at = excluded.updated_at`,
		m.UserID, m.Assigned, m.From, m.SenderName, m.Signature, m.SMTPHost, m.SMTPPort, m.SMTPUser, sp, m.Security, m.Auth,
		m.IMAPHost, m.IMAPPort, m.IMAPUser, ip, m.SaveToSent, time.Now().Unix())
	if err != nil {
		return err
	}
	if err := s.forgetFolders(m.UserID, m.IMAPHost+"|"+m.IMAPUser); err != nil {
		return err
	}
	return s.applyDefaultLimit(m.UserID)
}

// SaveSignature 只改姓名和签名，用管理员分配的邮箱的人也能改。
func (s *Store) SaveSignature(userID int64, name, signature string) error {
	_, err := s.db.Exec(`INSERT INTO mailboxes (user_id, sender_name, signature) VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET sender_name = excluded.sender_name, signature = excluded.signature`, userID, name, signature)
	return err
}

// ClearMailbox 收回邮箱，姓名和签名留着。
func (s *Store) ClearMailbox(userID int64) error {
	_, err := s.db.Exec(`UPDATE mailboxes SET assigned = 0, from_email = '', smtp_host = '', smtp_user = '', smtp_pass = '', imap_host = '', imap_user = '', imap_pass = '',
		poll_validity = 0, poll_uid = 0, poll_error = '' WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	return s.forgetFolders(userID, "")
}

// SetMyPollError 记下收信失败的原因，恢复后传空。
func (s *Store) SetMyPollError(msg string) error {
	_, err := s.db.Exec(`UPDATE mailboxes SET poll_error = ? WHERE user_id = ? AND poll_error != ?`, msg, s.owner, msg)
	return err
}

// GetIMAPPollState、SetIMAPPollState 是这个人邮箱的收信进度：记下检查到哪封信，下次只看新来的。
func (s *Store) GetIMAPPollState() (uidValidity, lastUID uint32, err error) {
	err = s.db.QueryRow(`SELECT poll_validity, poll_uid FROM mailboxes WHERE user_id = ?`, s.owner).Scan(&uidValidity, &lastUID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return uidValidity, lastUID, err
}

func (s *Store) SetIMAPPollState(uidValidity, lastUID uint32) error {
	_, err := s.db.Exec(`UPDATE mailboxes SET poll_validity = ?, poll_uid = ? WHERE user_id = ?`, uidValidity, lastUID, s.owner)
	return err
}

var (
	ErrNoMailbox     = errors.New("还没有发信邮箱。请先到「我的邮箱」填好，或请管理员分配")
	ErrOwnerDisabled = errors.New("这一轮的负责人已停用，先不发。请管理员在「用户管理」里把他的轮次转给别人")
)

// CampaignSender 返回以这一轮负责人的身份工作的 Store。负责人停用时返回 ErrOwnerDisabled。
func (s *Store) CampaignSender(campaignID int64) (*Store, error) {
	var owner sql.NullInt64
	var status sql.NullString
	err := s.db.QueryRow(`SELECT c.owner_user_id, u.status FROM campaigns c LEFT JOIN users u ON u.id = c.owner_user_id WHERE c.id = ?`, campaignID).Scan(&owner, &status)
	if err != nil {
		return nil, err
	}
	if !owner.Valid {
		return nil, ErrNoMailbox
	}
	if status.String != "active" {
		return nil, ErrOwnerDisabled
	}
	return s.As(owner.Int64), nil
}

// OwnerCounts 数出每个人名下还没发完或还在自动跟进的轮次。
func (s *Store) OwnerCounts() (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT owner_user_id, COUNT(*) FROM campaigns WHERE owner_user_id IS NOT NULL AND (status IN ('draft', 'scheduled', 'sending') OR auto_followup = 1) GROUP BY owner_user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// TransferCampaigns 把一个人的全部轮次转给另一个人，以后从新负责人的邮箱发。
func (s *Store) TransferCampaigns(from, to int64) (int64, error) {
	res, err := s.db.Exec(`UPDATE campaigns SET owner_user_id = ? WHERE owner_user_id = ?`, to, from)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

const keyMailboxAdopted = "mailbox_adopted"

// legacyMailKeys 是以前全系统共用一个邮箱时的设置项。
var legacyMailKeys = []string{KeySMTPHost, KeySMTPPort, KeySMTPUser, KeySMTPPass, KeySMTPFrom, KeySMTPSecurity, KeySMTPAuth,
	KeyIMAPHost, KeyIMAPPort, KeyIMAPUser, KeyIMAPPass, KeySaveToSent, KeySenderName, KeyEmailSignature, "imap_poll_state"}

// AdoptMailbox 把以前共用的邮箱设置（或环境变量里的初始值）变成第一个管理员的邮箱，只做一次。还没有用户时什么都不做。
func (s *Store) AdoptMailbox(base *config.Config) error {
	all, err := s.GetAllSettings()
	if err != nil || all[keyMailboxAdopted] == "1" {
		return err
	}
	var id int64
	if err := s.db.QueryRow(`SELECT COALESCE(MIN(id), 0) FROM users`).Scan(&id); err != nil || id == 0 {
		return err
	}
	get := func(key, def string) string {
		switch v := strings.TrimSpace(all[key]); v {
		case "":
			return def
		case Cleared:
			return ""
		default:
			return v
		}
	}
	port := func(key string, def int) int {
		if n, err := strconv.Atoi(get(key, "")); err == nil && n > 0 {
			return n
		}
		return def
	}
	m := &Mailbox{
		UserID: id, From: get(KeySMTPFrom, base.SMTPFrom), SenderName: get(KeySenderName, ""), Signature: get(KeyEmailSignature, ""),
		SMTPHost: get(KeySMTPHost, base.SMTPHost), SMTPPort: port(KeySMTPPort, max(base.SMTPPort, 1)), SMTPUser: get(KeySMTPUser, base.SMTPUser), SMTPPass: get(KeySMTPPass, base.SMTPPass),
		Security: get(KeySMTPSecurity, "starttls"), Auth: get(KeySMTPAuth, "auto"),
		IMAPHost: get(KeyIMAPHost, ""), IMAPPort: port(KeyIMAPPort, 993), IMAPUser: get(KeyIMAPUser, ""), IMAPPass: get(KeyIMAPPass, ""), SaveToSent: get(KeySaveToSent, "1") != "0",
	}
	cur, err := s.GetMailbox(id)
	if err != nil {
		return err
	}
	if cur == nil && (m.From != "" || m.SMTPHost != "" || m.IMAPHost != "" || m.SenderName != "" || m.Signature != "") {
		if err := s.SaveMailbox(m); err != nil {
			return err
		}
		var validity, uid uint32
		if _, err := fmt.Sscanf(all["imap_poll_state"], "%d:%d", &validity, &uid); err == nil {
			if err := s.As(id).SetIMAPPollState(validity, uid); err != nil {
				return err
			}
		}
	}
	for _, k := range legacyMailKeys {
		if _, err := s.db.Exec(`DELETE FROM app_settings WHERE key = ?`, k); err != nil {
			return err
		}
	}
	return s.SetSetting(keyMailboxAdopted, "1")
}

// CountRecipients 数一轮有几位收件人。
func (s *Store) CountRecipients(campaignID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM recipients WHERE campaign_id = ?`, campaignID).Scan(&n)
	return n, err
}
