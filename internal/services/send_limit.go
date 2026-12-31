package services

import (
	"errors"
	"log"
	"time"
)

// 每天发送上限和新邮箱预热。计数在数据库里（store 实现 SendCounter），这里只有规则。

// 一封信算哪一种。只有开发信（群发、自动跟进、单独写给一家的）受上限限制，其他的只计数。
const (
	SendOutreach = "outreach"
	SendReply    = "reply"
	SendTest     = "test"
)

// 预热曲线：第一天 10 封，以后每个发过开发信的日子多 5 封，直到设定的上限。
const (
	WarmupStart = 10
	WarmupStep  = 5
	// MaxDailyLimit 是能填的最大上限，再大就没有意义了。
	MaxDailyLimit = 5000
	// SuggestedDailyLimit 是页面上的建议值，也是全新安装时的默认值。
	SuggestedDailyLimit = 100
)

// ErrDailyLimit 表示这个邮箱今天到上限了，信还没有发。
var ErrDailyLimit = errors.New("这个邮箱今天到每天的发信上限了")

// QuotaError 表示数不出今天发了几封，所以信没有发。
type QuotaError struct{ Err error }

func (e *QuotaError) Error() string {
	return "数不出今天发了几封，这次没发：" + e.Err.Error()
}
func (e *QuotaError) Unwrap() error { return e.Err }

// IsQuotaError 为真时信肯定没有发，可以放回去以后再发。
func IsQuotaError(err error) bool {
	var q *QuotaError
	return errors.As(err, &q)
}

// SendCounter 记一个邮箱每天发了几封。
type SendCounter interface {
	SendQuota(from string) (SendQuota, error)
	// ReserveSend 在发信前占一个名额；到上限时返回 ErrDailyLimit。
	ReserveSend(from, kind string) (int64, error)
	// ReleaseSend 退回名额，只在确定没发出去时用。
	ReleaseSend(id int64) error
}

// SendQuota 是一个邮箱今天的上限和用量。
type SendQuota struct {
	Limit     int // 设定的上限，0 = 不限制
	Today     int // 今天的上限，预热时比 Limit 小；0 = 不限制
	Used      int // 今天已经发出的，包括回复和测试信
	WarmupDay int // 预热第几天，0 = 没开预热
}

func (q SendQuota) Limited() bool { return q.Today > 0 }
func (q SendQuota) Left() int     { return max(q.Today-q.Used, 0) }
func (q SendQuota) Full() bool    { return q.Limited() && q.Left() == 0 }

// Warming 为真表示还在预热，今天的上限比设定的小。
func (q SendQuota) Warming() bool { return q.WarmupDay > 0 && q.Today < q.Limit }

// WarmupCap 是预热第 day 天（从 1 起）最多发几封。
func WarmupCap(limit, day int) int {
	return min(limit, WarmupStart+WarmupStep*(max(day, 1)-1))
}

// Days 估算 n 封要几天发完，今天也算一天（今天已经发满时不算）。
func (q SendQuota) Days(n int) int {
	if !q.Limited() || n <= 0 {
		return 1
	}
	days, left := 0, n
	if !q.Full() {
		days, left = 1, n-q.Left()
	}
	for i := 1; left > 0; i++ {
		c := q.Limit
		if q.WarmupDay > 0 {
			c = WarmupCap(q.Limit, q.WarmupDay+i)
		}
		if c == q.Limit { // 之后每天都一样，直接算
			return days + (left+c-1)/c
		}
		left -= c
		days++
	}
	return days
}

// DayStart 是 t 那天的零点，按系统时区。
func DayStart(t time.Time) time.Time {
	t = t.In(ScheduleLocation())
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// NextDayStart 是第二天的零点，按系统时区。
func NextDayStart(t time.Time) time.Time {
	t = t.In(ScheduleLocation())
	return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
}

// SameTimeNextDay 是第二天的同一时间，按系统时区。
func SameTimeNextDay(t time.Time) time.Time {
	t = t.In(ScheduleLocation())
	return time.Date(t.Year(), t.Month(), t.Day()+1, t.Hour(), t.Minute(), t.Second(), 0, t.Location())
}

// limitReached 看这个邮箱今天是不是已经发满。
func (m *Mailer) limitReached() (bool, error) {
	if m == nil || m.Counter == nil {
		return false, nil
	}
	q, err := m.Counter.SendQuota(m.From)
	return q.Full(), err
}

// counted 先占名额再发。服务器可能收到过的（发出了、结果不明、地址被拒收）都算一封；
// 其他错误是确定没发出去的，把名额退回来。
func (m *Mailer) counted(kind string, send func() (SendResult, error)) (SendResult, error) {
	if m.Counter == nil {
		return send()
	}
	if kind == "" {
		kind = SendOutreach
	}
	id, err := m.Counter.ReserveSend(m.From, kind)
	if errors.Is(err, ErrDailyLimit) {
		return SendResult{}, err
	}
	if err != nil {
		return SendResult{}, &QuotaError{err}
	}
	res, err := send()
	if err != nil && !IsDeliveryUnknown(err) && !IsRecipientRejected(err) {
		if e := m.Counter.ReleaseSend(id); e != nil {
			log.Printf("[Mailer] 退回今天的发信名额失败，会多算一封: %v", e)
		}
	}
	return res, err
}

// limitHolder 由 store 实现：到上限后把一轮剩下的人排到以后，返回什么时候接着发、还剩几位。
type limitHolder interface {
	HoldForDailyLimit(campaignID int64, now time.Time) (resume time.Time, left int, err error)
}

type claimReleaser interface {
	ReleaseRecipientClaim(id int64) error
}

type followupLimiter interface {
	ReleaseFollowupClaim(recipientID, followupID int64) error
	// MarkFollowupHeld 记下这封跟进今天到上限停下了，今天第一次停下时返回 true。
	MarkFollowupHeld(followupID int64, now time.Time) (bool, error)
}

// unclaim 把占了位、但确定没发的收件人放回待发送。
func unclaim(store interface{}, id int64) {
	r, ok := store.(claimReleaser)
	if !ok {
		return
	}
	if err := r.ReleaseRecipientClaim(id); err != nil {
		// 放不回去就留在「正在发送」，重启时会标成失败，不会重复发。
		log.Printf("[send] 放回待发送失败 recipient=%d: %v", id, err)
	}
}
