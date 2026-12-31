package store

import (
	"bufio"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"clanreach/internal/attach"
	"clanreach/internal/models"
	"clanreach/internal/services"
)

// 附件：文件在 attach.Dir 里，谁在用记在 attachment_links（发出的）和 inbound_attachments（收到的）里。
// 上传时先不属于任何信，提交表单时才连上。没人用的由 CleanAttachments 删。

// UseAttachments 设好放附件的文件夹。
func (s *Store) UseAttachments(d *attach.Dir) { s.files = d }

// AttachmentInputError 是用户能自己改正的问题，可以直接显示。
type AttachmentInputError struct{ msg string }

func (e *AttachmentInputError) Error() string { return e.msg }

func attachInput(format string, args ...any) error {
	return &AttachmentInputError{fmt.Sprintf(format, args...)}
}

func IsAttachmentInput(err error) bool {
	var e *AttachmentInputError
	return errors.As(err, &e)
}

const (
	// unusedAttachmentDays：传了却一直没发的，留这么多天，填到一半的信回来还能接着用。
	unusedAttachmentDays = 7
	// 每个人传了没用的附件最多占多少地方。
	maxUnusedBytes = 300 << 20
)

// SaveAttachment 存一个用户上传的附件。
func (s *Store) SaveAttachment(name string, r io.Reader) (models.Attachment, error) {
	name = attach.CleanName(name)
	br := bufio.NewReader(r)
	head, err := br.Peek(16)
	if err != nil && !errors.Is(err, io.EOF) {
		return models.Attachment{}, err
	}
	if len(head) == 0 {
		return models.Attachment{}, attachInput("「%s」是空的", name)
	}
	if attach.Dangerous(name, head) {
		return models.Attachment{}, attachInput("「%s」是能直接运行的文件，对方邮箱多半会拒收，不能作为附件", name)
	}
	var unused int64
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(size), 0) FROM attachments WHERE user_id IS ? AND used = 0`, s.ownerArg()).Scan(&unused); err != nil {
		return models.Attachment{}, err
	}
	if unused > maxUnusedBytes {
		return models.Attachment{}, attachInput("你传了很多还没用上的附件，先把写到一半的信发出去，或过几天再传")
	}
	a, err := s.writeAttachment(name, br, attach.MaxFile)
	if errors.Is(err, attach.ErrTooLarge) {
		return a, attachInput("「%s」太大，单个附件不能超过 %s", name, attach.MB(attach.MaxFile))
	}
	return a, err
}

// writeAttachment 先记到数据库再写文件，中途停电也知道有这个文件，以后能清掉。
func (s *Store) writeAttachment(name string, r io.Reader, limit int64) (models.Attachment, error) {
	a := models.Attachment{Name: name}
	stored := attach.NewStoredName()
	res, err := s.db.Exec(`INSERT INTO attachments (stored, name, user_id) VALUES (?, ?, ?)`, stored, name, s.ownerArg())
	if err != nil {
		return a, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return a, err
	}
	size, sha, err := s.files.Write(stored, r, limit)
	if err != nil {
		_, _ = s.db.Exec(`DELETE FROM attachments WHERE id = ?`, id)
		return a, &fileError{err}
	}
	if _, err := s.db.Exec(`UPDATE attachments SET size = ?, sha256 = ?, state = 'ready' WHERE id = ?`, size, sha, id); err != nil {
		return a, err // 文件由 CleanAttachments 清掉
	}
	a.ID, a.Size = id, size
	return a, nil
}

// fileError 是写文件出错，和数据库出错分开。
type fileError struct{ error }

func (e *fileError) Unwrap() error { return e.error }

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

type storedFile struct {
	models.Attachment
	stored, sha string
}

// pickAttachments 按编号取附件，并检查个数和总大小。只能用自己传的，或者已经在某一轮里的（复制成新一轮时）。
func (s *Store) pickAttachments(q querier, ids []int64) ([]storedFile, error) {
	var out []storedFile
	var total int64
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		var f storedFile
		err := q.QueryRow(`SELECT id, name, size, stored, sha256 FROM attachments a WHERE id = ? AND state = 'ready'
			AND (user_id IS ? OR EXISTS (SELECT 1 FROM attachment_links l WHERE l.attachment_id = a.id AND l.campaign_id IS NOT NULL))`, id, s.ownerArg()).
			Scan(&f.ID, &f.Name, &f.Size, &f.stored, &f.sha)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, attachInput("有个附件已经不在了，请去掉它，重新选一次文件")
		}
		if err != nil {
			return nil, err
		}
		total += f.Size
		out = append(out, f)
	}
	if len(out) > attach.MaxCount {
		return nil, attachInput("一封信最多带 %d 个附件", attach.MaxCount)
	}
	if total > attach.MaxTotal {
		return nil, attachInput("附件一共 %s，超过了一封信 %s 的上限，请去掉几个", attach.MB(total), attach.MB(attach.MaxTotal))
	}
	return out, nil
}

// CheckAttachments 看这些附件能不能随信发，返回名字和大小。
func (s *Store) CheckAttachments(ids []int64) ([]models.Attachment, error) {
	files, err := s.pickAttachments(s.db, ids)
	if err != nil {
		return nil, err
	}
	var out []models.Attachment
	for _, f := range files {
		h, err := s.files.Open(f.stored)
		if err != nil {
			return nil, attachInput("附件「%s」的文件不见了，请去掉它，重新选一次文件", f.Name)
		}
		h.Close()
		out = append(out, f.Attachment)
	}
	return out, nil
}

// LoadAttachments 读出要随信发的附件。
func (s *Store) LoadAttachments(ids []int64) ([]services.MailAttachment, error) {
	files, err := s.pickAttachments(s.db, ids)
	if err != nil {
		return nil, err
	}
	return s.readFiles(files)
}

func (s *Store) readFiles(files []storedFile) ([]services.MailAttachment, error) {
	var out []services.MailAttachment
	for _, f := range files {
		data, err := s.files.Read(f.stored, f.Size, f.sha)
		if err != nil {
			return nil, &services.AttachmentError{Name: f.Name, Err: err}
		}
		out = append(out, services.MailAttachment{Name: f.Name, Data: data})
	}
	return out, nil
}

// SetCampaignAttachments 把这一轮的附件换成 ids，按给的顺序。只影响还没发的信。
func (s *Store) SetCampaignAttachments(campaignID int64, ids []int64) error {
	if _, err := s.CheckAttachments(ids); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 先标记用过，占住写锁，后面查到的不会再被别人改。
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE attachments SET used = 1 WHERE id = ? AND state = 'ready'`, id); err != nil {
			return err
		}
	}
	var status string
	if err := tx.QueryRow(`SELECT status FROM campaigns WHERE id = ?`, campaignID).Scan(&status); err != nil {
		return err
	}
	if status == "sending" {
		return attachInput("这一轮正在发送，等发完再改附件")
	}
	files, err := s.pickAttachments(tx, ids)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM attachment_links WHERE campaign_id = ?`, campaignID); err != nil {
		return err
	}
	for _, f := range files {
		if _, err := tx.Exec(`INSERT INTO attachment_links (attachment_id, campaign_id) VALUES (?, ?)`, f.ID, campaignID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const campaignFilesSQL = `SELECT a.id, a.name, a.size, a.stored, a.sha256 FROM attachment_links l JOIN attachments a ON a.id = l.attachment_id WHERE l.campaign_id = ? ORDER BY l.id`

func (s *Store) campaignFiles(campaignID int64) ([]storedFile, error) {
	rows, err := s.db.Query(campaignFilesSQL, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedFile
	for rows.Next() {
		var f storedFile
		if err := rows.Scan(&f.ID, &f.Name, &f.Size, &f.stored, &f.sha); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) ListCampaignAttachments(campaignID int64) ([]models.Attachment, error) {
	files, err := s.campaignFiles(campaignID)
	var out []models.Attachment
	for _, f := range files {
		out = append(out, f.Attachment)
	}
	return out, err
}

// CampaignAttachments 读出这一轮要带的附件；有一个读不出来就返回 services.AttachmentError。
func (s *Store) CampaignAttachments(campaignID int64) ([]services.MailAttachment, error) {
	files, err := s.campaignFiles(campaignID)
	if err != nil {
		return nil, err
	}
	return s.readFiles(files)
}

// AnswerAttachments 返回我们在系统里回这封信时带的附件，按回复编号分。
func (s *Store) AnswerAttachments(inboundID int64) (map[int64][]models.Attachment, error) {
	rows, err := s.db.Query(`SELECT l.answer_id, a.id, a.name, a.size FROM attachment_links l JOIN attachments a ON a.id = l.attachment_id
		JOIN inbound_answers n ON n.id = l.answer_id WHERE n.inbound_reply_id = ? ORDER BY l.id`, inboundID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]models.Attachment{}
	for rows.Next() {
		var answer int64
		var a models.Attachment
		if err := rows.Scan(&answer, &a.ID, &a.Name, &a.Size); err != nil {
			return nil, err
		}
		out[answer] = append(out[answer], a)
	}
	return out, rows.Err()
}

// SaveInboundAttachments 存下一封来信的附件。同一封信只存一次。
// 文件写不进去时照样记下名字，写明没存下来；只有数据库出错才返回错误。
func (s *Store) SaveInboundAttachments(sourceID int64, files []services.InboundFile) error {
	if len(files) == 0 {
		return nil
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM inbound_attachments WHERE source_id = ?`, sourceID).Scan(&n); err != nil || n > 0 {
		return err
	}
	ids := make([]any, len(files))
	for i := range files {
		f := &files[i]
		f.Name = attach.CleanName(f.Name)
		if f.Data == nil {
			continue
		}
		a, err := s.writeAttachment(f.Name, strings.NewReader(string(f.Data)), int64(len(f.Data)))
		var fe *fileError
		if errors.As(err, &fe) {
			f.Note = "没能存下来，请到邮箱里看"
			_ = s.AddSystemLog("error", "imap", fmt.Sprintf("回信里的附件「%s」没能存下来：%v", f.Name, fe))
			continue
		}
		if err != nil {
			return err
		}
		ids[i] = a.ID
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, f := range files {
		if _, err := tx.Exec(`INSERT INTO inbound_attachments (source_id, idx, name, size, note, attachment_id) VALUES (?, ?, ?, ?, ?, ?)`, sourceID, i, f.Name, f.Size, f.Note, ids[i]); err != nil {
			return err
		}
		if ids[i] != nil {
			if _, err := tx.Exec(`UPDATE attachments SET used = 1 WHERE id = ?`, ids[i]); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// InboundAttachments 返回一封来信的附件。调用的地方要先确认这封信是他自己的。
func (s *Store) InboundAttachments(sourceID int64) ([]models.Attachment, error) {
	rows, err := s.db.Query(`SELECT COALESCE(attachment_id, 0), name, size, note FROM inbound_attachments WHERE source_id = ? ORDER BY idx`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.Attachment
	for rows.Next() {
		var a models.Attachment
		if err := rows.Scan(&a.ID, &a.Name, &a.Size, &a.Note); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// OpenAttachment 打开一个附件给用户下载。没权限和不存在一样，都返回 sql.ErrNoRows；文件丢了返回 os.ErrNotExist。
// 轮次里的附件能看客户的人都能下；来信里的、回信时带的，只有那个邮箱的主人能下。
func (s *Store) OpenAttachment(id int64) (models.Attachment, *os.File, error) {
	var a models.Attachment
	var stored string
	me := s.ownerArg()
	err := s.db.QueryRow(`SELECT a.id, a.name, a.size, a.stored FROM attachments a WHERE a.id = ? AND a.state = 'ready' AND (
			EXISTS (SELECT 1 FROM attachment_links l WHERE l.attachment_id = a.id AND l.campaign_id IS NOT NULL)
			OR EXISTS (SELECT 1 FROM attachment_links l JOIN inbound_answers n ON n.id = l.answer_id JOIN inbound_replies r ON r.id = n.inbound_reply_id WHERE l.attachment_id = a.id AND r.mailbox_user_id IS ?)
			OR EXISTS (SELECT 1 FROM inbound_attachments i JOIN inbound_replies r ON r.source_id = i.source_id WHERE i.attachment_id = a.id AND r.mailbox_user_id IS ?)
			OR EXISTS (SELECT 1 FROM inbound_attachments i JOIN possible_replies p ON p.source_id = i.source_id WHERE i.attachment_id = a.id AND p.user_id IS ?)
			OR (a.used = 0 AND a.user_id IS ?))`, id, me, me, me, me).Scan(&a.ID, &a.Name, &a.Size, &stored)
	if err != nil {
		return a, nil, err
	}
	f, err := s.files.Open(stored)
	return a, f, err
}

const unusedAttachmentSQL = `(state = 'deleting' OR (
	NOT EXISTS (SELECT 1 FROM attachment_links l WHERE l.attachment_id = attachments.id)
	AND NOT EXISTS (SELECT 1 FROM inbound_attachments i WHERE i.attachment_id = attachments.id)
	AND (used = 1 OR created_at < ?)))`

// CleanAttachments 删掉没人用的附件：用过、现在没有哪封信用的马上删；传了没用上的留 7 天。
// 只删数据库里有记录的文件，文件夹里不认识的东西不碰。返回删掉的个数。
func (s *Store) CleanAttachments(now time.Time) (int, error) {
	old := formatDateTimeUTC(now.AddDate(0, 0, -unusedAttachmentDays))
	// 存了附件、信却没存成的。
	if _, err := s.db.Exec(`DELETE FROM inbound_attachments WHERE created_at < ? AND source_id NOT IN (SELECT source_id FROM inbound_replies)
		AND source_id NOT IN (SELECT source_id FROM possible_replies)`, old); err != nil {
		return 0, err
	}
	rows, err := s.db.Query(`SELECT id, stored FROM attachments WHERE `+unusedAttachmentSQL, old)
	if err != nil {
		return 0, err
	}
	type item struct {
		id     int64
		stored string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.stored); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	var last error
	for _, it := range items {
		// 再确认一次没人用，标上以后别的信就连不上它了，然后才删文件。
		res, err := s.db.Exec(`UPDATE attachments SET state = 'deleting' WHERE id = ? AND `+unusedAttachmentSQL, it.id, old)
		if err != nil {
			return n, err
		}
		if k, err := res.RowsAffected(); err != nil || k == 0 {
			continue
		}
		if err := s.files.Remove(it.stored); err != nil {
			last = err // 正被占用之类的，下次再删
			continue
		}
		if _, err := s.db.Exec(`DELETE FROM attachments WHERE id = ?`, it.id); err != nil {
			return n, err
		}
		n++
	}
	return n, last
}
