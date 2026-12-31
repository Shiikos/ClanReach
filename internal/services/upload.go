package services

import (
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

var plainExtRe = regexp.MustCompile(`^\.[A-Za-z0-9]+$`)

func SaveFormFile(file *multipart.FileHeader, prefix string) (path string, cleanup func(), err error) {
	if err := os.MkdirAll(uploadsDir, 0755); err != nil {
		return "", nil, fmt.Errorf("创建上传目录失败: %w", err)
	}

	// 扩展名来自用户，只留字母和数字的，免得 Windows 上「.csv:x」这种写法存到别处去。
	ext := filepath.Ext(file.Filename)
	if !plainExtRe.MatchString(ext) {
		ext = ""
	}
	path = filepath.Join(uploadsDir, fmt.Sprintf("%s-%d%s", prefix, time.Now().UnixNano(), ext))

	src, err := file.Open()
	if err != nil {
		return "", nil, fmt.Errorf("打开上传文件失败: %w", err)
	}
	defer src.Close()

	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return "", nil, fmt.Errorf("保存文件失败: %w", err)
	}

	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		os.Remove(path)
		return "", nil, fmt.Errorf("写入文件失败: %w", err)
	}
	if err := dst.Close(); err != nil {
		os.Remove(path)
		return "", nil, fmt.Errorf("保存文件失败: %w", err)
	}

	return path, func() { _ = os.Remove(path) }, nil
}
