// Package backup 在程序运行时把数据库、上传的图片和附件打包成一个 zip。
// 主密钥不放进去：和数据库放在一起，加密就没有意义了。
package backup

import (
	"archive/zip"
	"compress/flate"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const (
	prefix       = "clanreach-backup-"
	manifestName = "backup.json"
	dbName       = "data.db"
	appName      = "clanreach"
	spareSpace   = 64 << 20 // 除了备份本身，再留这么多空间
)

var (
	nameRe    = regexp.MustCompile(`^clanreach-backup-\d{8}-\d{6}\.zip$`)
	partialRe = regexp.MustCompile(`^clanreach-backup-\d{8}-\d{6}\.partial(\.db|\.check)?(-journal|-wal|-shm)?$`)

	ErrNoSpace = errors.New("磁盘空间不够")
	ErrBadDir  = errors.New("备份文件夹不能放在网页能直接打开的文件夹里")
)

const readme = `这是 ClanReach 的备份。

data.db       数据库
uploads/      上传的图片
attachments/  附件（没有就没有这个文件夹）

里面有客户资料，请保管好，不要随便发给别人。
主密钥 master.key 不在这里。没有它，邮箱密码和 API 密钥解不开，要单独保管。
恢复步骤见项目 README 的「备份」一节。
`

type Config struct {
	DB          *sql.DB
	DBPath      string
	Dir         string   // 备份放在哪里
	Uploads     string   // 上传的图片
	Attachments string   // 附件，可能还没有
	Public      []string // 网页能直接打开的文件夹，备份不能放进去
	KeyFile     string   // 主密钥，万一在上面几个文件夹里也不能打包

	freeSpace func(dir string) (free uint64, ok bool) // 测试时替换
	wrap      func(io.Writer) io.Writer               // 测试时用来模拟写到一半失败
}

// File 是一份备份。
type File struct {
	Name string
	Size int64
	At   time.Time
}

type manifest struct {
	App string    `json:"app"`
	At  time.Time `json:"created_at"`
}

// Run 备份一次。校验通过才会出现在文件夹里；失败时不留半成品。
func (c Config) Run(ctx context.Context, now time.Time) (File, error) {
	if err := c.checkDir(); err != nil {
		return File{}, err
	}
	if _, err := os.Stat(c.Dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(c.Dir, 0o700); err != nil {
			return File{}, fmt.Errorf("建备份文件夹失败: %w", err)
		}
	}
	c.CleanPartial()
	if err := c.checkSpace(); err != nil {
		return File{}, err
	}
	base := filepath.Join(c.Dir, prefix+now.Format("20060102-150405"))
	partial, target := base+".partial", base+".zip"
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		return File{}, fmt.Errorf("%s 已经有了，过一会儿再试", filepath.Base(target))
	}
	defer c.CleanPartial()
	if err := c.write(ctx, partial, now); err != nil {
		return File{}, friendly("备份失败", err)
	}
	if err := verify(ctx, partial, partial+".check"); err != nil {
		return File{}, friendly("备份没通过检查", err)
	}
	if err := os.Rename(partial, target); err != nil {
		return File{}, friendly("备份失败", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return File{}, err
	}
	return File{Name: filepath.Base(target), Size: info.Size(), At: now}, nil
}

func friendly(what string, err error) error {
	const windowsDiskFull = syscall.Errno(112)
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, windowsDiskFull) && os.PathSeparator == '\\' || strings.Contains(err.Error(), "database or disk is full") {
		return fmt.Errorf("%w: %v", ErrNoSpace, err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// realPath 尽量换成真正的绝对路径；还没建的文件夹从最近的上级开始换。
func realPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	if parent := filepath.Dir(abs); parent != abs {
		return filepath.Join(realPath(parent), filepath.Base(abs))
	}
	return abs
}

func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (c Config) checkDir() error {
	dir := realPath(c.Dir)
	for _, p := range append([]string{c.Uploads}, c.Public...) {
		if p != "" && within(realPath(p), dir) {
			return ErrBadDir
		}
	}
	return nil
}

// checkSpace 最多要同时放下：打好的包，加上一份解出来检查的数据库。
func (c Config) checkSpace() error {
	var need uint64
	for _, p := range []string{c.DBPath, c.DBPath + "-wal"} {
		if info, err := os.Stat(p); err == nil {
			need += 2 * uint64(info.Size())
		}
	}
	err := c.walk(func(_, _ string, info fs.FileInfo) error { need += uint64(info.Size()); return nil })
	if err != nil {
		return fmt.Errorf("读取要备份的文件失败: %w", err)
	}
	need += spareSpace
	freeOf := c.freeSpace
	if freeOf == nil {
		freeOf = freeSpace
	}
	if free, ok := freeOf(c.Dir); ok && free < need {
		return fmt.Errorf("%w：要 %s，只剩 %s", ErrNoSpace, SizeText(int64(need)), SizeText(int64(free)))
	}
	return nil
}

// walk 逐个列出上传的图片和附件。快捷方式之类的不跟，备份文件夹和主密钥不算。
func (c Config) walk(fn func(path, name string, info fs.FileInfo) error) error {
	backups, key := realPath(c.Dir), ""
	if c.KeyFile != "" {
		key = realPath(c.KeyFile)
	}
	for _, x := range []struct{ dir, name string }{{c.Uploads, "uploads"}, {c.Attachments, "attachments"}} {
		if x.dir == "" {
			continue
		}
		root := realPath(x.dir)
		if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // 列出来以后刚被删掉
			}
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p == backups {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || p == key || d.Name() == "master.key" {
				return nil
			}
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			return fn(p, x.name+"/"+filepath.ToSlash(rel), info)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (c Config) write(ctx context.Context, partial string, now time.Time) (err error) {
	// 先用 SQLite 自己的办法存一份完整的副本，期间别处照常读写。先建好空文件，权限才是只有自己能读。
	snapshot := partial + ".db"
	f, err := os.OpenFile(snapshot, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if _, err := c.DB.ExecContext(ctx, `VACUUM INTO ?`, snapshot); err != nil {
		return err
	}
	out, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	var w io.Writer = out
	if c.wrap != nil {
		w = c.wrap(out)
	}
	z := zip.NewWriter(w)
	z.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, flate.BestSpeed) })
	meta, err := json.Marshal(manifest{App: appName, At: now.UTC()})
	if err != nil {
		return err
	}
	for name, body := range map[string]string{manifestName: string(meta), "README.txt": readme} {
		e, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		if _, err := io.WriteString(e, body); err != nil {
			return err
		}
	}
	if err := addFile(ctx, z, snapshot, dbName, zip.Deflate, now); err != nil {
		return err
	}
	if err := os.Remove(snapshot); err != nil {
		return err
	}
	// 数据库先存、文件后拷，数据库里提到的文件这时都已经在了。图片本来就压过，不再压。
	err = c.walk(func(p, name string, info fs.FileInfo) error {
		err := addFile(ctx, z, p, name, zip.Store, info.ModTime())
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	return out.Sync()
}

func addFile(ctx context.Context, z *zip.Writer, path, name string, method uint16, mod time.Time) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: mod})
	if err != nil {
		return err
	}
	_, err = io.Copy(w, ctxReader{ctx, in})
	return err
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// verify 把打好的包从头读一遍，再把里面的数据库解出来，打开做完整性检查。
func verify(ctx context.Context, path, tmp string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	found := false
	for _, f := range z.File {
		var w io.Writer = io.Discard
		var out *os.File
		if f.Name == dbName {
			found = true
			if out, err = os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err != nil {
				return err
			}
			w = out
		}
		r, err := f.Open()
		if err == nil {
			_, err = io.Copy(w, ctxReader{ctx, r}) // 读到头会核对校验码
			r.Close()
		}
		if out != nil {
			if cerr := out.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	if !found {
		return errors.New("里面没有数据库")
	}
	return checkDB(ctx, tmp)
}

func checkDB(ctx context.Context, path string) error {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	var result string
	if err := conn.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("数据库不完整: %s", result)
	}
	var n int
	return conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_settings`).Scan(&n)
}

// CleanPartial 删掉没做完的半成品，只认自己起的名字。
func (c Config) CleanPartial() {
	entries, _ := os.ReadDir(c.Dir)
	for _, e := range entries {
		if e.Type().IsRegular() && partialRe.MatchString(e.Name()) {
			_ = os.Remove(filepath.Join(c.Dir, e.Name()))
		}
	}
}

// List 列出自己做的备份，新的在前。名字对、里面的标记也对才算，别的文件不管。
func (c Config) List() ([]File, error) {
	entries, err := os.ReadDir(c.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []File
	for _, e := range entries {
		if !e.Type().IsRegular() || !nameRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if at, ok := readManifest(filepath.Join(c.Dir, e.Name())); ok {
			out = append(out, File{Name: e.Name(), Size: info.Size(), At: at})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}

func readManifest(path string) (time.Time, bool) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return time.Time{}, false
	}
	defer z.Close()
	f, err := z.Open(manifestName)
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	var m manifest
	if err := json.NewDecoder(io.LimitReader(f, 4096)).Decode(&m); err != nil || m.App != appName {
		return time.Time{}, false
	}
	return m.At, true
}

// Prune 只留最近 keep 份，latest 是刚做好的那份，一定留着。
func (c Config) Prune(keep int, latest string) error {
	list, err := c.List()
	if err != nil {
		return err
	}
	kept := 1
	var errs []error
	for _, f := range list {
		if f.Name == latest {
			continue
		}
		if kept < max(keep, 1) {
			kept++
			continue
		}
		errs = append(errs, os.Remove(filepath.Join(c.Dir, f.Name)))
	}
	return errors.Join(errs...)
}

// Open 打开一份备份给人下载。名字只认自己起的，不能带路径。
func (c Config) Open(name string) (*os.File, error) {
	if !nameRe.MatchString(name) {
		return nil, fs.ErrNotExist
	}
	path := filepath.Join(c.Dir, name)
	if info, err := os.Lstat(path); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	return os.Open(path)
}

// SizeText 把字节数写成好读的大小。
func SizeText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KB", (n+1023)/1024)
}
