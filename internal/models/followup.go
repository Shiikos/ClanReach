package models

import "time"

const (
	FollowupConditionUnread    = "unread"    // 对方还没打开
	FollowupConditionUnreplied = "unreplied" // 对方还没回复
)

type CampaignFollowup struct {
	ID         int64
	CampaignID int64
	// Step 是第几封跟进信（1 或 2）。
	Step      int
	DelayDays int
	Condition string
	Subject   string
	HTMLBody  string
	Status    string
	CreatedAt time.Time
	// SentCount 是这一步已经发出的数量，只在活动页展示时填充。
	SentCount int
	// UnknownCount 是无法确认是否已送达的数量，这些不会自动重发。
	UnknownCount int
}

type FollowupLog struct {
	ID          int64
	RecipientID int64
	FollowupID  int64
	SentAt      time.Time
}
