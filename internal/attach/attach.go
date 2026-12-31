// Package attach 管附件文件：存在哪、多大、什么样的不收、文件名怎么清理。
// 谁在用哪个文件记在数据库里，见 store/attachments.go。
package attach

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 默认上限，启动时按 ATTACHMENT_MAX_MB、ATTACHMENT_TOTAL_MAX_MB 改，之后不变。
var (
	MaxFile  int64 = 10 << 20 // 单个
	MaxTotal int64 = 20 << 20 // 一封信合计
)

// MaxCount 是一封信最多带几个附件。
const MaxCount = 20

var (
	ErrTooLarge = errors.New("文件太大")
	ErrEmpty    = errors.New("这个文件是空的")
	ErrNoDir    = errors.New("还没有设好放附件的文件夹")
)

// MB 把字节数写成给人看的大小。
func MB(n int64) string {
	switch {
	case n >= 1<<20:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/(1<<20)), ".0") + " MB"
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", (n+512)>>10)
	}
	return fmt.Sprintf("%d 字节", max(n, 0))
}

// blockedExt 是能直接运行、常被拿来传病毒的类型，大多数邮箱也会拒收。
var blockedExt = map[string]bool{}

func init() {
	for _, e := range strings.Fields(`ade adp apk app appimage appref-ms appx appxbundle bat cab chm class cmd com command cpl deb desktop diagcab dll dmg
		elf ex_ exe gadget hta inf ins iso img vhd vhdx isp jar jnlp js jse ksh lib lnk mde msc msh msh1 msh2 mshxml msi msix msixbundle msp mst nsh
		ocx pif pkg pl ps1 ps1xml ps2 ps2xml psc1 psc2 psd1 psm1 py pyc pyw reg rpm run scf scr sct settingcontent-ms sh shb shs sys url vb vbe vbs vbscript vxd
		website workflow ws wsc wsf wsh xbap xll`) {
		blockedExt[e] = true
	}
}

// Dangerous 看文件名和开头的内容，是能直接运行的文件时返回 true。
func Dangerous(name string, head []byte) bool {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(CleanName(name)), "."))
	if blockedExt[ext] {
		return true
	}
	for _, magic := range []string{"MZ", "\x7fELF", "#!", "\xca\xfe\xba\xbe", "\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe", "\x4c\x00\x00\x00\x01\x14\x02\x00"} {
		if bytes.HasPrefix(head, []byte(magic)) {
			return true
		}
	}
	return false
}

const maxNameBytes = 180

// CleanName 清理外来的文件名：只留最后一段，去掉控制字符、改变文字方向的字符和路径符号，太长就截短，保留扩展名。
// 它只用来显示和写进邮件，从不当作磁盘上的名字。
func CleanName(name string) string {
	name = strings.ToValidUTF8(name, "")
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == '\u2028', r == '\u2029', r == utf8.RuneError:
			return -1
		case strings.ContainsRune(`<>:"|?*`, r):
			return '_'
		case unicode.IsSpace(r):
			return ' '
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ". ") // Windows 会忽略末尾的点，「a.exe.」其实是 a.exe
	if name == "" {
		return "未命名附件"
	}
	if len(name) > maxNameBytes {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		base := name[:maxNameBytes-len(ext)]
		for !utf8.ValidString(base) {
			base = base[:len(base)-1]
		}
		name = strings.TrimSpace(base) + ext
	}
	return name
}

var types = map[string]string{
	"pdf": "application/pdf", "zip": "application/zip", "txt": "text/plain; charset=utf-8", "csv": "text/csv; charset=utf-8",
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "png": "image/png", "gif": "image/gif", "webp": "image/webp", "heic": "image/heic",
	"doc": "application/msword", "xls": "application/vnd.ms-excel", "ppt": "application/vnd.ms-powerpoint",
	"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"mp4":  "video/mp4", "mp3": "audio/mpeg",
}

// ContentType 按扩展名给出发信用的类型，不认识的一律当普通文件。
func ContentType(name string) string {
	if t := types[strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))]; t != "" {
		return t
	}
	return "application/octet-stream"
}

// Dir 是放附件的文件夹。里面的文件名都是自己生成的，和用户给的名字无关。
type Dir struct{ path string }

func New(path string) *Dir {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	return &Dir{path}
}

var storedRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// NewStoredName 生成存盘用的名字。
func NewStoredName() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (d *Dir) root() (*os.Root, error) {
	if d == nil {
		return nil, ErrNoDir
	}
	return os.OpenRoot(d.path)
}

// Write 把 r 存成 stored，最多 limit 字节；出错时不留下半个文件。
func (d *Dir) Write(stored string, r io.Reader, limit int64) (size int64, sha string, err error) {
	if d == nil {
		return 0, "", ErrNoDir
	}
	if !storedRe.MatchString(stored) {
		return 0, "", errors.New("附件存盘名不对")
	}
	if err := os.MkdirAll(d.path, 0o700); err != nil {
		return 0, "", fmt.Errorf("建不了附件文件夹: %w", err)
	}
	root, err := d.root()
	if err != nil {
		return 0, "", err
	}
	defer root.Close()
	f, err := root.OpenFile(stored, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, "", fmt.Errorf("存附件失败: %w", err)
	}
	h := sha256.New()
	size, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(r, limit+1))
	if err == nil && size > limit {
		err = ErrTooLarge
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = root.Remove(stored)
		return 0, "", err
	}
	return size, hex.EncodeToString(h.Sum(nil)), nil
}

// Open 打开一个附件，不是普通文件的不认。
func (d *Dir) Open(stored string) (*os.File, error) {
	if !storedRe.MatchString(stored) {
		return nil, os.ErrNotExist
	}
	root, err := d.root()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if fi, err := root.Lstat(stored); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	return root.Open(stored)
}

// Read 读出附件并核对大小和校验值，和存的时候不一样就报错。
func (d *Dir) Read(stored string, size int64, sha string) ([]byte, error) {
	f, err := d.Open(stored)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); int64(len(data)) != size || hex.EncodeToString(sum[:]) != sha {
		return nil, errors.New("文件内容变了")
	}
	return data, nil
}

// Remove 删掉一个附件，已经没有的不算错。
func (d *Dir) Remove(stored string) error {
	if !storedRe.MatchString(stored) {
		return errors.New("附件存盘名不对")
	}
	root, err := d.root()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(stored); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
