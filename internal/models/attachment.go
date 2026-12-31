package models

// Attachment 是一个附件。ID 为 0 表示没存在系统里，原因在 Note。
type Attachment struct {
	ID   int64
	Name string
	Size int64 // 0 = 不知道
	Note string
}
