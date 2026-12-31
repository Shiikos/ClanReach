package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"clanreach/config"
	"clanreach/internal/backup"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

const (
	keyBackupOn    = "backup_on" // 0 = 关；没设过算开
	keyBackupTime  = "backup_time"
	keyBackupKeep  = "backup_keep"
	keyBackupState = "backup_state"

	defaultBackupTime = "03:30"
	defaultBackupKeep = 7
	maxBackupKeep     = 365

	backupRetryAfter = time.Hour     // 没成功时隔多久再试
	backupTimeout    = 3 * time.Hour // 再久多半是卡住了
)

type backups struct {
	backup.Config
	running atomic.Bool
	now     func() time.Time
}

func newBackups(cfg *config.Config, st *store.Store) *backups {
	dir := cfg.BackupDir
	if dir == "" {
		dir = filepath.Join(filepath.Dir(cfg.DatabasePath), "backups")
	}
	files := cfg.AttachmentsDir // 和收发附件用的是同一个，config.Load 会填好默认值
	if files == "" {
		files = filepath.Join(filepath.Dir(cfg.DatabasePath), "attachments")
	}
	return &backups{now: time.Now, Config: backup.Config{
		DB: st.DB(), DBPath: cfg.DatabasePath, Dir: dir,
		Uploads: "uploads", Attachments: files,
		Public: []string{"web"}, KeyFile: cfg.MasterKeyFile,
	}}
}

// backupState 是最近一次备份的结果，存在设置表里，重启后还在。
type backupState struct {
	At        time.Time `json:"at"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	Name      string    `json:"name,omitempty"`
	Size      int64     `json:"size,omitempty"`
	SuccessAt time.Time `json:"success_at"`
	Note      string    `json:"note,omitempty"` // 备份成了，但清理旧的没成
}

type backupSettings struct {
	On   bool
	Time string
	Keep int
}

func (h *Handler) backupSettings() (backupSettings, error) {
	s := backupSettings{On: true, Time: defaultBackupTime, Keep: defaultBackupKeep}
	on, err := h.store.GetSetting(keyBackupOn)
	if err != nil {
		return s, err
	}
	at, err := h.store.GetSetting(keyBackupTime)
	if err != nil {
		return s, err
	}
	keep, err := h.store.GetSetting(keyBackupKeep)
	if err != nil {
		return s, err
	}
	s.On = on != "0"
	if _, err := time.Parse("15:04", at); err == nil {
		s.Time = at
	}
	if n, err := strconv.Atoi(keep); err == nil && n >= 1 && n <= maxBackupKeep {
		s.Keep = n
	}
	return s, nil
}

func (h *Handler) backupState() (backupState, error) {
	var s backupState
	raw, err := h.store.GetSetting(keyBackupState)
	if err != nil || raw == "" {
		return s, err
	}
	return s, json.Unmarshal([]byte(raw), &s)
}

// lastBackupTime 是最近一个该备份的时刻，按系统时区。
func lastBackupTime(now time.Time, at string) time.Time {
	t, err := time.Parse("15:04", at)
	if err != nil {
		t, _ = time.Parse("15:04", defaultBackupTime)
	}
	now = now.In(zone())
	due := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, zone())
	if due.After(now) {
		due = time.Date(now.Year(), now.Month(), now.Day()-1, t.Hour(), t.Minute(), 0, 0, zone())
	}
	return due
}

// backupDue 看现在该不该备份：最近一个该备份的时刻之后还没成功过就该。电脑那时没开的，开了就会补上。
func backupDue(now time.Time, set backupSettings, st backupState) bool {
	if !set.On {
		return false
	}
	if !st.OK && !st.At.IsZero() && now.Sub(st.At) < backupRetryAfter && !st.At.After(now) {
		return false
	}
	return st.SuccessAt.Before(lastBackupTime(now, set.Time)) || st.SuccessAt.After(now.Add(time.Hour)) // 后一种是系统时间被往回调过
}

// StartBackups 启动每天的自动备份。
func (h *Handler) StartBackups() {
	h.backups.CleanPartial() // 上次做到一半就退出留下的
	go func() {
		time.Sleep(30 * time.Second) // 先让别的启动完
		for ; ; time.Sleep(time.Minute) {
			h.backupTick()
		}
	}()
}

func (h *Handler) backupTick() {
	set, err := h.backupSettings()
	if err != nil {
		log.Printf("[Backup] 读取设置失败: %v", err)
		return
	}
	st, err := h.backupState()
	if err != nil {
		log.Printf("[Backup] 读取上次结果失败: %v", err)
		return
	}
	if backupDue(h.backups.now(), set, st) && h.backups.running.CompareAndSwap(false, true) {
		h.doBackup()
	}
}

// doBackup 备份一次并记下结果。调用前要先把 running 设好。
func (h *Handler) doBackup() {
	b := h.backups
	defer b.running.Store(false)
	now := b.now()
	st, err := h.backupState()
	if err != nil {
		log.Printf("[Backup] 读取上次结果失败: %v", err)
	}
	f, err := h.runBackup(now)
	st.At, st.OK, st.Error, st.Note = now, err == nil, "", ""
	if err != nil {
		st.Error = "备份失败，详细原因看日志"
		if errors.Is(err, backup.ErrNoSpace) {
			st.Error = "磁盘空间不够，清理一下或换个地方放备份"
		} else if errors.Is(err, backup.ErrBadDir) {
			st.Error = backup.ErrBadDir.Error() + "，请改 BACKUP_DIR"
		}
		log.Printf("[Backup] %v", err)
		h.store.AddSystemLog("error", "backup", fmt.Sprintf("备份没成功: %v", err))
	} else {
		st.SuccessAt, st.Name, st.Size = now, f.Name, f.Size
		// 新的做好了才清旧的。
		set, err := h.backupSettings()
		if err == nil {
			err = b.Prune(set.Keep, f.Name)
		}
		if err != nil {
			st.Note = "旧备份没清理掉，留意磁盘空间"
			log.Printf("[Backup] 清理旧备份失败: %v", err)
		}
		h.store.AddSystemLog("info", "backup", fmt.Sprintf("备份好了：%s（%s）", f.Name, backup.SizeText(f.Size)))
	}
	raw, err := json.Marshal(st)
	if err == nil {
		err = h.store.SetSetting(keyBackupState, string(raw))
	}
	if err != nil {
		log.Printf("[Backup] 记录结果失败: %v", err)
	}
}

func (h *Handler) runBackup(now time.Time) (f backup.File, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
	defer cancel()
	return h.backups.Run(ctx, now.In(zone()))
}

// backupTrouble 是首页的提示，没问题返回空。
func (h *Handler) backupTrouble() string {
	set, err := h.backupSettings()
	if err != nil || !set.On {
		return ""
	}
	if st, err := h.backupState(); err == nil && !st.OK && !st.At.IsZero() {
		return st.Error
	}
	return ""
}

func (h *Handler) backupStatus() (gin.H, error) {
	st, err := h.backupState()
	if err != nil {
		return nil, err
	}
	set, err := h.backupSettings()
	if err != nil {
		return nil, err
	}
	list, err := h.backups.List()
	if err != nil {
		return nil, err
	}
	rows := make([]gin.H, 0, len(list))
	for _, f := range list {
		rows = append(rows, gin.H{"Name": f.Name, "Size": backup.SizeText(f.Size), "At": f.At})
	}
	return gin.H{"State": st, "Auto": set.On, "Size": backup.SizeText(st.Size), "Running": h.backups.running.Load(), "Files": rows}, nil
}

func (h *Handler) ShowBackup(c *gin.Context) {
	set, err := h.backupSettings()
	if err != nil {
		c.String(http.StatusInternalServerError, "读取设置失败，请稍后再试")
		return
	}
	data, err := h.backupStatus()
	if err != nil {
		c.String(http.StatusInternalServerError, "读取备份失败，请稍后再试")
		return
	}
	dir, err := filepath.Abs(h.backups.Dir)
	if err != nil {
		dir = h.backups.Dir
	}
	data["Title"], data["Set"], data["Dir"], data["MaxKeep"] = "自动备份", set, dir, maxBackupKeep
	data["KeyFile"], data["KeyInEnv"] = h.cfg.MasterKeyFile, strings.TrimSpace(h.cfg.MasterKey) != ""
	h.page(c, http.StatusOK, "backup.html", data)
}

// BackupStatusFragment 返回「最近一次」和列表这一块，备份时页面隔几秒取一次。
func (h *Handler) BackupStatusFragment(c *gin.Context) {
	data, err := h.backupStatus()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取备份失败"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.HTML(http.StatusOK, "backup-status", data)
}

func (h *Handler) SaveBackupSettings(c *gin.Context) {
	var req struct {
		On   bool   `json:"on"`
		Time string `json:"time"`
		Keep int    `json:"keep"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	at, err := time.Parse("15:04", strings.TrimSpace(req.Time))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "时间要写成 03:30 这样"})
		return
	}
	if req.Keep < 1 || req.Keep > maxBackupKeep {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("保留份数要填 1 到 %d", maxBackupKeep)})
		return
	}
	on := "0"
	if req.On {
		on = "1"
	}
	for _, kv := range [][2]string{{keyBackupTime, at.Format("15:04")}, {keyBackupKeep, strconv.Itoa(req.Keep)}, {keyBackupOn, on}} {
		if err := h.store.SetSetting(kv[0], kv[1]); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存失败，请再试一次"})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"message": "已保存"})
}

func (h *Handler) BackupNow(c *gin.Context) {
	if !h.backups.running.CompareAndSwap(false, true) {
		c.JSON(http.StatusConflict, gin.H{"error": "正在备份，请等它做完"})
		return
	}
	go h.doBackup()
	c.JSON(http.StatusOK, gin.H{"message": "开始备份了"})
}

// AskBackupDownload 先确认身份，再给下载地址。浏览器直接打开下载地址时没法弹出密码框。
func (h *Handler) AskBackupDownload(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	f, err := h.backups.Open(req.Name)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "这份备份已经不在了"})
		return
	}
	f.Close()
	c.JSON(http.StatusOK, gin.H{"url": "/api/settings/backup/files/" + req.Name})
}

func (h *Handler) DownloadBackup(c *gin.Context) {
	name := c.Param("name")
	f, err := h.backups.Open(name)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "这份备份已经不在了"})
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取备份失败"})
		return
	}
	if u := currentUser(c); u != nil {
		h.auth.Audit(c.Request.Context(), "backup.downloaded", u.ID, 0, clientOf(c), name)
	}
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`) // 名字只有固定的字符
	c.Header("Cache-Control", "no-store")
	http.ServeContent(c.Writer, c.Request, name, info.ModTime(), f)
}
