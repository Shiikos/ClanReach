package services

import (
	"fmt"
	"slices"
	"strings"

	"github.com/emersion/go-imap"
)

// junkFolderNames 是服务器没标 \Junk 时常见的垃圾箱名字（小写，不含上级文件夹），前面的优先。
var junkFolderNames = []string{"junk", "spam", "junk e-mail", "junk email", "junk mail", "bulk mail", "垃圾邮件", "垃圾箱", "垃圾邮箱"}

// matchJunkFolder 从文件夹列表里找出垃圾箱，没有时返回空。
func matchJunkFolder(list []*imap.MailboxInfo) string {
	best, name := len(junkFolderNames), ""
	for _, mb := range list {
		if slices.ContainsFunc(mb.Attributes, func(a string) bool { return strings.EqualFold(a, imap.NoSelectAttr) }) {
			continue
		}
		if slices.ContainsFunc(mb.Attributes, func(a string) bool { return strings.EqualFold(a, imap.JunkAttr) }) {
			return mb.Name
		}
		last := mb.Name
		if i := strings.LastIndex(last, mb.Delimiter); mb.Delimiter != "" && i >= 0 {
			last = last[i+len(mb.Delimiter):]
		}
		if i := slices.Index(junkFolderNames, strings.ToLower(strings.TrimSpace(last))); i >= 0 && i < best {
			best, name = i, mb.Name
		}
	}
	return name
}

// OpenJunk 换到垃圾箱，同样只读。
func (s *imapSession) OpenJunk() (string, error) {
	ch := make(chan *imap.MailboxInfo, 32)
	done := make(chan error, 1)
	go func() { done <- s.c.List("", "*", ch) }()
	var list []*imap.MailboxInfo
	for mb := range ch {
		if len(list) < 2000 {
			list = append(list, mb)
		}
	}
	if err := <-done; err != nil {
		return "", fmt.Errorf("列出文件夹失败: %w", err)
	}
	name := matchJunkFolder(list)
	if name == "" {
		return "", nil
	}
	mbox, err := s.c.Select(name, true)
	if err != nil {
		return "", fmt.Errorf("打开「%s」失败: %w", name, err)
	}
	s.mbox = mbox
	return name, nil
}
