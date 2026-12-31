package models

import (
	"strings"
	"time"
)

type Campaign struct {
	ID           int64
	Name         string
	Subject      string
	HTMLBody     string
	Status       string
	AutoFollowup bool
	Source       string
	ScheduledAt  *time.Time
	ScheduleMode string
	StoStartAt   *time.Time
	CreatedAt    time.Time
}

const (
	ScheduleModeUniform = "uniform"
	ScheduleModeSTO     = "sto"

	CampaignSourceManual         = "manual"
	CampaignSourceAIOutreach     = "ai_outreach"
	CampaignSourceAIPersonalized = "ai_personalized"

	GenStatusPending = "pending"
	GenStatusReady   = "ready"
	GenStatusFailed  = "failed"
	GenStatusSkipped = "skipped"

	EmailLengthConcise  = "concise"
	EmailLengthStandard = "standard"

	EmailStyleProfessional = "professional"
	EmailStyleWarm         = "warm"
	EmailStyleConsultative = "consultative"
)

type AIOutreachRow struct {
	CampaignID int64
	Name       string
	Subject    string
	Status     string
	Source     string
	CreatedAt  time.Time
	Email      string
	StoreName  string
	CustomerID int64
	Stats      CampaignStats
}

type CampaignStats struct {
	Total   int
	Sent    int
	Read    int
	Pending int
	Sending int
	Failed  int
	// 统计分层：Read 是确认打开（真人），PossiblyRead 是只有苹果预加载、没有真人打开记录的，
	// Clicked 是点过信里链接的，Replied 是回了信的。
	PossiblyRead int
	Clicked      int
	Replied      int
	Bounced      int
}

type Recipient struct {
	ID            int64
	CampaignID    int64
	Email         string
	Name          string
	Website       string
	TrackingToken string
	SentAt        *time.Time
	FirstReadAt   *time.Time
	ReadCount     int
	Status        string
	ScheduledAt   *time.Time
	HTMLBody      string
	GenStatus     string
	Subject       string
	// LastError 是最近一次投递失败的原因，只在 Status 为 failed 时有值。
	LastError string
	// ToAddr 是实际发给的 TO（换过 TO 时和 Email 不同）；CC 是抄送名单，逗号分隔。
	ToAddr    string
	CC        string
	MessageID string
}

// CCList 返回抄送名单。
func (r Recipient) CCList() []string {
	var out []string
	for _, e := range strings.Split(r.CC, ",") {
		if e = strings.TrimSpace(e); e != "" {
			out = append(out, e)
		}
	}
	return out
}

type ReadEvent struct {
	ID          int64
	RecipientID int64
	IP          string
	UserAgent   string
	OpenedAt    time.Time
}

type CampaignWithStats struct {
	Campaign
	Stats CampaignStats
}

type Account struct {
	ID          int64
	DisplayName string
	Website     string
	Domain      string
	Phone       string
	Address     string
	State       string
	ZipCode     string
	Country     string
	AccountKey  string
	MatchStatus string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type Contact struct {
	ID          int64
	AccountID   int64
	Email       string
	ManagerName string
	Phone       string
	Score       int
	FitScore    int
	WorthScore  int
	AISummary   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Customer is a flattened contact + account view for lists, export, and campaigns.
type Customer struct {
	ID          int64
	AccountID   int64
	Email       string
	StoreName   string
	Website     string
	Phone       string
	ManagerName string
	Address     string
	State       string
	ZipCode     string
	Country     string
	Score       int
	FitScore    int
	WorthScore  int
	AISummary   string
	MatchStatus string
	AccountKey  string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// CC 是这家店这一轮要抄送的人（来自名单或客户库里的抄送设置）。
	CC []CCPerson
}

// CCPerson 是一个抄送人。
type CCPerson struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

type AccountListRow struct {
	Account          Account
	ContactCount     int
	TopScore         int
	FitScore         int
	WorthScore       int
	AISummary        string
	PrimaryContactID int64
	PrimaryEmail     string
	PrimaryManager   string
	PrimaryPhone     string
}

type ImportWarning struct {
	Row              int    `json:"row"`
	Email            string `json:"email"`
	Reason           string `json:"reason"`
	MatchedAccountID int64  `json:"matched_account_id"`
}

type ImportReport struct {
	Imported                     int             `json:"imported"`
	Updated                      int             `json:"updated"`
	MergedAccounts               int             `json:"merged_accounts"`
	NewContactsOnExistingAccount int             `json:"new_contacts_on_existing_account"`
	OrphanAccounts               int             `json:"orphan_accounts"`
	Warnings                     []ImportWarning `json:"warnings"`
	Total                        int             `json:"total"`
}

type DiscoveryJob struct {
	ID            int64
	Country       string
	Region        string
	MaxResults    int
	MinFitScore   int
	MinWorthScore int
	Status        string
	FoundCount    int
	QueuedCount   int
	ApprovedCount int
	ErrorMessage  string
	CreatedAt     time.Time
	FinishedAt    *time.Time
}

type ProspectLead struct {
	ID              int64
	JobID           int64
	StoreName       string
	Website         string
	Domain          string
	Phone           string
	Email           string
	Address         string
	State           string
	ZipCode         string
	Country         string
	FitScore        int
	WorthScore      int
	CompositeScore  float64
	AISummary       string
	AIRawJSON       string
	DiscoverySource string
	Status          string
	ContactID       *int64
	ReviewedAt      *time.Time
	CreatedAt       time.Time
}

func (p *ProspectLead) ToCustomer() Customer {
	return Customer{
		StoreName: p.StoreName,
		Website:   p.Website,
		Phone:     p.Phone,
		Email:     p.Email,
		Address:   p.Address,
		State:     p.State,
		ZipCode:   p.ZipCode,
		Country:   p.Country,
	}
}

type ProspectScoreResult struct {
	SearchNote      string `json:"-"` // 哪个搜索服务没用上、为什么；空就是都用上了
	FitScore        int    `json:"fit_score"`
	WorthScore      int    `json:"worth_score"`
	Recommendation  string `json:"recommendation"`
	SummaryMarkdown string `json:"summary_markdown"`
	DetectedChannel string `json:"detected_channel"`
}

func ProspectScoresToContactScore(fit, worth int) int {
	avg := float64(fit+worth) / 2.0
	score := int(avg * 10)
	if score > 100 {
		return 100
	}
	if score < 0 {
		return 0
	}
	return score
}

type SystemLog struct {
	ID        int64
	Level     string
	Source    string
	Message   string
	CreatedAt time.Time
}

func (c *Customer) GetConfidence() string {
	if c.Score >= 70 {
		return "High"
	} else if c.Score >= 30 {
		return "Medium"
	}
	return "Low"
}

// InboundReply 是客户回给我们的一封信（从收件箱读到，并且对上了某个活动收件人）。
type InboundReply struct {
	ID           int64
	SourceID     int64 // 邮箱标识和 UID 拼成的编号，用来去重
	RecipientID  int64
	CampaignID   int64
	CampaignName string
	ContactEmail string
	FromName     string
	Subject      string
	Body         string
	ReceivedAt   time.Time
	IsRead       bool
	AnsweredAt   *time.Time
	// 我们发出的原信的 Message-ID，回复时用来让对方客户端放进同一个对话。
	OriginalMessageID string
	OriginalSubject   string
	// 自动分类，见 services.Reply* 常量。
	Category string
	// 转给销售的时间和收件人；没转过为 nil。
	ForwardedAt *time.Time
	ForwardedTo string
	// 这位联系人所在的店（没在客户库里时为空）。
	AccountID int64
	StoreName string
	Country   string
	Website   string
	// 对方用另一个邮箱回信时，我们原来发给的那个人；信上本来就有他时为空。
	AsEmail string
	InJunk  bool   // 在垃圾箱里找到的
	MailID  string // 来信自己的 Message-ID
}
