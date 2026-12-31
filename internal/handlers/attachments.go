package handlers

import (
	"database/sql"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"clanreach/config"
	"clanreach/internal/attach"
	"clanreach/internal/models"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// 附件：先单个上传拿到编号，提交表单时带上编号。文件存在哪、谁能下载见 store/attachments.go。

func setupAttachments(cfg *config.Config, st *store.Store) {
	if cfg.AttachmentMaxMB > 0 {
		attach.MaxFile = int64(cfg.AttachmentMaxMB) << 20
	}
	if cfg.AttachmentTotalMaxMB > 0 {
		attach.MaxTotal = max(int64(cfg.AttachmentTotalMaxMB)<<20, attach.MaxFile)
	}
	st.UseAttachments(attach.New(cfg.AttachmentsDir))
}

// attachmentIDs 读表单里的附件编号。
func attachmentIDs(c *gin.Context) []int64 {
	var out []int64
	for _, v := range c.PostFormArray("attachment") {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 && len(out) < 100 {
			out = append(out, id)
		}
	}
	return out
}

// attachErr 把附件的错误换成状态码和能给用户看的话。
func attachErr(err error) (int, string) {
	if store.IsAttachmentInput(err) {
		return http.StatusBadRequest, err.Error()
	}
	if errors.Is(err, attach.ErrNoDir) {
		return http.StatusInternalServerError, err.Error()
	}
	log.Printf("[attach] %v", err)
	return http.StatusInternalServerError, "处理附件时出错，请重试"
}

// postedAttachments 用来在表单出错重新显示时把已经传好的附件放回去；已经不在的去掉。
func (h *Handler) postedAttachments(c *gin.Context) []models.Attachment {
	var out []models.Attachment
	for _, id := range attachmentIDs(c) {
		if a, err := h.mine(c).CheckAttachments([]int64{id}); err == nil {
			out = append(out, a...)
		}
	}
	return out
}

// UploadAttachment：POST /api/attachments，一次一个文件。
func (h *Handler) UploadAttachment(c *gin.Context) {
	tooLarge := "单个附件不能超过 " + attach.MB(attach.MaxFile)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, attach.MaxFile+(1<<20))
	mr, err := c.Request.MultipartReader()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择文件"})
		return
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请选择文件"})
			return
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "没传完，请重试"})
			return
		}
		if part.FormName() != "file" {
			continue
		}
		a, err := h.mine(c).SaveAttachment(partFileName(part.Header.Get("Content-Disposition")), part)
		var mb *http.MaxBytesError
		switch {
		case errors.As(err, &mb):
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": tooLarge})
		case errors.Is(err, io.ErrUnexpectedEOF):
			c.JSON(http.StatusBadRequest, gin.H{"error": "没传完，请重试"})
		case err != nil:
			code, msg := attachErr(err)
			c.JSON(code, gin.H{"error": msg})
		default:
			c.JSON(http.StatusOK, gin.H{"id": a.ID, "name": a.Name, "size": a.Size, "size_text": attach.MB(a.Size)})
		}
		return
	}
}

func partFileName(disposition string) string {
	_, params, err := mime.ParseMediaType(disposition)
	if err != nil {
		return ""
	}
	return params["filename"]
}

// DownloadAttachment：GET /attachments/:id。一律按下载返回，不在页面里打开。
func (h *Handler) DownloadAttachment(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	a, f, err := h.mine(c).OpenAttachment(id)
	if errors.Is(err, sql.ErrNoRows) {
		c.String(http.StatusNotFound, "找不到这个附件，或者你没有权限下载")
		return
	}
	if errors.Is(err, os.ErrNotExist) {
		c.String(http.StatusNotFound, "这个附件的文件不见了")
		return
	}
	if err != nil {
		_, msg := attachErr(err)
		c.String(http.StatusInternalServerError, msg)
		return
	}
	defer f.Close()
	ascii := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' || r == '%' {
			return '_'
		}
		return r
	}, a.Name)
	hd := c.Writer.Header()
	hd.Set("Content-Type", "application/octet-stream")
	hd.Set("Content-Disposition", `attachment; filename="`+ascii+`"; filename*=UTF-8''`+strings.ReplaceAll(url.QueryEscape(a.Name), "+", "%20"))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "private, no-store")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(c.Writer, c.Request, "", time.Time{}, f)
}

// CleanAttachments 删掉没人用的附件，出错只记日志。
func (h *Handler) CleanAttachments() {
	if n, err := h.store.CleanAttachments(time.Now()); err != nil {
		log.Printf("[attach] 清理附件出错，下次再试: %v", err)
	} else if n > 0 {
		log.Printf("[attach] 删掉了 %d 个没人用的附件", n)
	}
}
