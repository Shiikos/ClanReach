package services

import (
	"bytes"
	"fmt"
	"mime"
	"strings"
	"sync"
	"time"

	"clanreach/internal/attach"

	"github.com/emersion/go-imap"
	"github.com/jhillyerd/enmime"
)

// InboundFile 是来信里的一个附件。Data 为 nil 表示没存下来，原因在 Note。
type InboundFile struct {
	Name string
	Size int64 // 0 = 不知道
	Note string
	Data []byte
}

const (
	noteTooLarge  = "附件太大，请到邮箱里看"
	noteDangerous = "这类文件可能有危险，没有存下来，请到邮箱里看"
	noteUnread    = "没能读出来，请到邮箱里看"

	maxInboundFiles = 50
	bigMailTimeout  = 3 * time.Minute
)

// wholeMailLimit 是整封信最多取多少：附件合计的上限，加上编码多出来的部分。
func wholeMailLimit() int { return int(attach.MaxTotal*14/10) + 1<<20 }

// 大信要整封放进内存，同一时间只读一封。
var bigMail sync.Mutex

// partLister 能只列出附件的名字和大小，不下载内容。
type partLister interface {
	ListFiles(uid uint32) ([]InboundFile, error)
}

// readMail 取一封信的正文和附件。信太大时正文取前面一段，附件只列名字，写明要到邮箱里看。
func readMail(box MailSession, uid uint32) (string, []InboundFile, error) {
	raw, err := box.Raw(uid, maxMailBytes)
	if err != nil {
		return "", nil, err
	}
	text, files := parseMail(raw)
	if len(raw) < maxMailBytes {
		return text, files, nil
	}
	bigMail.Lock()
	defer bigMail.Unlock()
	limit, note := wholeMailLimit(), noteTooLarge
	full, err := box.Raw(uid, limit)
	if err == nil && len(full) < limit {
		text, files = parseMail(full)
		return text, files, nil
	}
	if err != nil {
		note = noteUnread
	}
	// 从这里开始不返回错误：正文已经有了，不能因为附件读不了一直卡在这封信上。
	files = nil
	if l, ok := box.(partLister); ok {
		files, _ = l.ListFiles(uid)
	}
	if len(files) == 0 {
		files = []InboundFile{{Name: "这封信的附件"}}
	}
	files = capFiles(files)
	for i := range files {
		files[i].Data = nil
		if files[i].Note == "" {
			files[i].Note = note
		}
	}
	return text, files, nil
}

func capFiles(files []InboundFile) []InboundFile {
	if n := len(files) - maxInboundFiles; n > 0 {
		files = append(files[:maxInboundFiles:maxInboundFiles], InboundFile{Name: fmt.Sprintf("还有 %d 个附件", n), Note: "附件太多，请到邮箱里看"})
	}
	return files
}

// parseMail 取出纯文本正文（只有 HTML 时转成文字）和附件。格式坏了的信正文为空，不挡住后面的信。
func parseMail(raw []byte) (string, []InboundFile) {
	env, err := enmime.ReadEnvelope(bytes.NewReader(raw))
	if err != nil {
		return "", nil
	}
	var files []InboundFile
	var total int64
	for _, list := range [][]*enmime.Part{env.Attachments, env.Inlines, env.OtherParts} {
		for _, part := range list {
			f := InboundFile{Name: partName(fileName(part), part.ContentType), Size: int64(len(part.Content))}
			switch {
			case f.Size > attach.MaxFile || total+f.Size > attach.MaxTotal:
				f.Note = noteTooLarge
			case attach.Dangerous(f.Name, part.Content):
				f.Note = noteDangerous
			case f.Size == 0:
				f.Note = "这个附件是空的"
			default:
				f.Data = part.Content
				total += f.Size
			}
			files = append(files, f)
		}
	}
	return strings.TrimSpace(env.Text), capFiles(files)
}

// fileName 取附件的名字。分段没写 Content-Type 时 enmime 不看 Content-Disposition，这里补上，免得认不出危险的扩展名。
func fileName(part *enmime.Part) string {
	if part.FileName != "" {
		return part.FileName
	}
	_, params, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	name := params["filename"]
	if d, err := new(mime.WordDecoder).DecodeHeader(name); err == nil {
		return d
	}
	return name
}

var unnamedExt = map[string]string{"message/rfc822": ".eml", "text/calendar": ".ics", "image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif",
	"application/pdf": ".pdf", "text/html": ".html", "text/plain": ".txt"}

func partName(name, contentType string) string {
	if strings.TrimSpace(name) != "" {
		return attach.CleanName(name)
	}
	return "未命名附件" + unnamedExt[strings.ToLower(contentType)]
}

// ListFiles 只问服务器这封信里有哪些附件。
func (s *imapSession) ListFiles(uid uint32) ([]InboundFile, error) {
	set := new(imap.SeqSet)
	set.AddNum(uid)
	var out []InboundFile
	err := s.fetch(set, []imap.FetchItem{imap.FetchUid, imap.FetchBodyStructure}, func(m *imap.Message) {
		if m.BodyStructure == nil {
			return
		}
		m.BodyStructure.Walk(func(_ []int, b *imap.BodyStructure) bool {
			kind := strings.ToLower(b.MIMEType)
			if kind == "multipart" {
				return true
			}
			name, _ := b.Filename()
			if name == "" && kind == "text" && !strings.EqualFold(b.Disposition, "attachment") {
				return false
			}
			size := int64(b.Size)
			if strings.EqualFold(b.Encoding, "base64") {
				size = size * 57 / 78
			}
			out = append(out, InboundFile{Name: partName(name, kind+"/"+b.MIMESubType), Size: size})
			return false
		})
	})
	return out, err
}
