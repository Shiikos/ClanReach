package store

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"clanreach/internal/models"
)

// A/B 测试怎么定用哪一版。
//
// 三项都够才说某一版胜出：
//   - 每版至少发出 ABMinSent 封；
//   - 两版合计至少 ABMinReplies 封回复；
//   - 回复率的差距用 Fisher 精确检验，碰巧出现这么大差距的可能低于 ABMaxChance。
//
// 到时间还不够，就如实写「没比出明显差别」，剩下的人按原版（A 版）发，不让他们一直等。
//
// 打开率只给人看，不参与判定：苹果邮箱会预先加载图片，公司邮箱的安全扫描也会打开，
// 两版里这类邮箱的多少全凭运气，拿它定胜负常常是错的。
const (
	ABMinSent    = 30
	ABMinReplies = 6
	ABMaxChance  = 0.05
)

// ABMaxWaitHours 是「再等 24 小时」加起来最多等多久，免得剩下的人一直等下去。
const ABMaxWaitHours = 14 * 24

// A/B 测试是怎么定下来的。
const (
	ABWon    = "won"     // 比出来了
	ABNoDiff = "no_diff" // 没比出明显差别，按原版发
	ABManual = "manual"  // 用户自己选的
)

var (
	ErrABDecided = errors.New("这一轮已经定好用哪一版了，刷新页面看结果")
	ErrABSending = errors.New("测试组正在发，等这一批发完再选")
	ErrABNobody  = errors.New("没有等着发的人了，不用再选")
	ErrABSTO     = errors.New("这一轮排的是按对方习惯时间发，先取消排期再选")
	ErrABChanged = errors.New("这一轮的状态刚刚变了，刷新页面再试")
	ErrABWaitMax = fmt.Errorf("最多等 %d 天，不能再加了。可以现在选一版", ABMaxWaitHours/24)
)

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) * 100 / float64(b)
}

// fisherP 是 Fisher 精确检验的双侧 p 值：两版其实一样好时，碰巧出现这么大（或更大）差距的可能。
func fisherP(replyA, sentA, replyB, sentB int) float64 {
	total, replies := sentA+sentB, replyA+replyB
	if replyA < 0 || replyB < 0 || replyA > sentA || replyB > sentB || total == 0 {
		return 1
	}
	lf := func(n int) float64 { v, _ := math.Lgamma(float64(n) + 1); return v }
	choose := func(n, k int) float64 { return lf(n) - lf(k) - lf(n-k) }
	prob := func(a int) float64 {
		return math.Exp(choose(sentA, a) + choose(sentB, replies-a) - choose(total, replies))
	}
	seen, p := prob(replyA), 0.0
	for a := max(0, replies-sentB); a <= min(sentA, replies); a++ {
		if q := prob(a); q <= seen*(1+1e-7) {
			p += q
		}
	}
	return min(p, 1)
}

func (r ABResult) statsText() string {
	return fmt.Sprintf("A 版发 %d 封、回复 %d（%.0f%%）；B 版发 %d 封、回复 %d（%.0f%%）。打开率只作参考：A 版 %.0f%%，B 版 %.0f%%",
		r.SentA, r.ReplyA, pct(r.ReplyA, r.SentA), r.SentB, r.ReplyB, pct(r.ReplyB, r.SentB), pct(r.OpenA, r.SentA), pct(r.OpenB, r.SentB))
}

// DecideAt 是到什么时候看结果。测试组一封都没发出时返回 nil。
func (r ABResult) DecideAt() *time.Time {
	if r.LastTestSentAt == nil {
		return nil
	}
	t := r.LastTestSentAt.Add(time.Duration(r.WaitHours) * time.Hour)
	return &t
}

// DecideABWinner 到时间后定剩下的人用哪一版，规则见本文件开头。ready=false 表示还没到时间。
func DecideABWinner(r ABResult, now time.Time) (winner, outcome, note string, ready bool) {
	at := r.DecideAt()
	if at == nil || now.Before(*at) {
		return "", "", "", false
	}
	why := ""
	switch {
	case r.SentA < ABMinSent || r.SentB < ABMinSent:
		why = fmt.Sprintf("每版至少要发出 %d 封才比得出来", ABMinSent)
	case r.ReplyA+r.ReplyB < ABMinReplies:
		why = fmt.Sprintf("两版合计至少要有 %d 封回复才比得出来", ABMinReplies)
	case fisherP(r.ReplyA, r.SentA, r.ReplyB, r.SentB) >= ABMaxChance:
		why = "回复率的差距可能只是碰巧"
	}
	if why != "" {
		return "A", ABNoDiff, fmt.Sprintf("没比出明显差别，按原版（A 版）发：%s。%s。", why, r.statsText()), true
	}
	winner = "A"
	if pct(r.ReplyB, r.SentB) > pct(r.ReplyA, r.SentA) {
		winner = "B"
	}
	return winner, ABWon, fmt.Sprintf("%s 版回复率明显更高，胜出。%s。", winner, r.statsText()), true
}

// settleAB 记下用哪一版，把等着的人和测试组里还没发的人都换成这一版。
// 只有轮次还是 r 里读到的状态、还没定过、等待时间也没改过才生效，所以自动判定、手动选、再等 24 小时
// 同时发生时只有一个算数。applied=false 表示被别人抢先了，什么都没改。
//
// 在等结果的轮次改成马上接着发；测试组还没发完的（草稿、排期、到每天上限停着）保持原来的安排。
func (s *Store) settleAB(r *ABResult, version, outcome, note string) (moved int64, applied bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE campaigns SET ab_winner = ?, ab_note = ?
		WHERE id = ? AND ab_enabled = 1 AND COALESCE(ab_winner, '') = '' AND status = ? AND COALESCE(schedule_mode, '') = ? AND COALESCE(ab_wait_hours, 48) = ?`,
		version, note, r.CampaignID, r.Status, r.ScheduleMode, r.WaitHours)
	if err != nil {
		return 0, false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return 0, false, err
	}
	if _, err := tx.Exec(`INSERT INTO ab_outcomes (campaign_id, outcome) VALUES (?, ?) ON CONFLICT(campaign_id) DO UPDATE SET outcome = excluded.outcome`,
		r.CampaignID, outcome); err != nil {
		return 0, false, err
	}
	var offer string
	if err := tx.QueryRow(`SELECT COALESCE(offer_key, '') FROM recipients WHERE campaign_id = ? AND variant = ? LIMIT 1`, r.CampaignID, version).Scan(&offer); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	// A 版的内容在轮次上，收件人自己那两列留空就是用 A 版。
	var subject, body any
	if version == "B" {
		var sb, bb string
		if err := tx.QueryRow(`SELECT COALESCE(ab_subject_b, ''), COALESCE(ab_body_b, '') FROM campaigns WHERE id = ?`, r.CampaignID).Scan(&sb, &bb); err != nil {
			return 0, false, err
		}
		subject, body = sb, bb
	}
	upd, err := tx.Exec(`UPDATE recipients SET status = 'pending', variant = 'W', subject = ?, html_body = ?, offer_key = ?
		WHERE campaign_id = ? AND sent_at IS NULL AND (status = 'ab_hold' OR (status = 'pending' AND variant IN ('A', 'B')))`,
		subject, body, offer, r.CampaignID)
	if err != nil {
		return 0, false, err
	}
	if moved, err = upd.RowsAffected(); err != nil {
		return 0, false, err
	}
	if r.Status == "ab_testing" {
		// 没有人可发时直接算发完，不去空跑一次。
		if _, err := tx.Exec(`UPDATE campaigns SET status = CASE WHEN ? > 0 THEN 'scheduled' ELSE 'sent' END, schedule_mode = 'uniform', scheduled_at = ? WHERE id = ?`,
			moved, formatDateTimeUTC(time.Now().Add(-time.Minute)), r.CampaignID); err != nil {
			return 0, false, err
		}
	}
	return moved, true, tx.Commit()
}

// ChooseABVersion 是用户自己选用哪一版发给剩下的人。返回换成这一版的人数，和选之前轮次的状态。
func (s *Store) ChooseABVersion(campaignID int64, version string) (moved int64, was string, err error) {
	if version != "A" && version != "B" {
		return 0, "", errors.New("只能选 A 版或 B 版")
	}
	r, err := s.GetABResult(campaignID)
	if err != nil {
		return 0, "", err
	}
	if err := abOpen(r); err != nil {
		return 0, "", err
	}
	if r.Hold+r.TestLeft == 0 {
		return 0, "", ErrABNobody
	}
	if r.Status != "ab_testing" && r.ScheduleMode == models.ScheduleModeSTO {
		return 0, "", ErrABSTO
	}
	note := fmt.Sprintf("手动选了用 %s 版发给剩下的人。选的时候：%s。", version, r.statsText())
	moved, applied, err := s.settleAB(r, version, ABManual, note)
	if err != nil {
		return 0, "", err
	}
	if !applied {
		return 0, "", s.abConflict(campaignID)
	}
	return moved, r.Status, nil
}

// abOpen 检查这一轮现在能不能手动选或改等待时间。
func abOpen(r *ABResult) error {
	switch {
	case r == nil:
		return errors.New("这一轮没有开 A/B 测试")
	case r.Winner != "":
		return ErrABDecided
	case r.Status == "sending":
		return ErrABSending
	case r.Status != "ab_testing" && r.Status != "draft" && r.Status != "scheduled":
		return ErrABNobody
	}
	return nil
}

// abConflict 说明刚才为什么没生效。
func (s *Store) abConflict(campaignID int64) error {
	r, err := s.GetABResult(campaignID)
	if err != nil {
		return err
	}
	if err := abOpen(r); err != nil {
		return err
	}
	return ErrABChanged
}

// ExtendABWait 再等 24 小时：还没到时间就往后加，已经过了就从现在算。
// seen 是用户在页面上看到的等待时间，双击或两个页面同时点时只加一次。
func (s *Store) ExtendABWait(campaignID int64, seen int, now time.Time) (*time.Time, error) {
	r, err := s.GetABResult(campaignID)
	if err != nil {
		return nil, err
	}
	if err := abOpen(r); err != nil {
		return nil, err
	}
	at := r.DecideAt()
	if r.Status != "ab_testing" || at == nil {
		return nil, errors.New("测试组发完才开始计时，现在不用加")
	}
	if r.WaitHours != seen {
		return nil, ErrABChanged
	}
	from := *at
	if now.After(from) {
		from = now
	}
	hours := int(math.Ceil(from.Add(24 * time.Hour).Sub(*r.LastTestSentAt).Hours()))
	if hours > ABMaxWaitHours {
		return nil, ErrABWaitMax
	}
	res, err := s.db.Exec(`UPDATE campaigns SET ab_wait_hours = ?
		WHERE id = ? AND status = 'ab_testing' AND COALESCE(ab_winner, '') = '' AND COALESCE(ab_wait_hours, 48) = ?`, hours, campaignID, seen)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, s.abConflict(campaignID)
	}
	r.WaitHours = hours
	return r.DecideAt(), nil
}

// ProcessABTests 检查所有等结果的 A/B 活动，到时间的定下来并安排补发。返回要写进系统日志的话。
// 一轮出错不影响别的轮次，出错的下次再试。
func (s *Store) ProcessABTests(now time.Time) ([]string, error) {
	ids, err := s.ListABTestingCampaigns()
	if err != nil {
		return nil, err
	}
	var logs []string
	var errs []error
	for _, id := range ids {
		r, err := s.GetABResult(id)
		if err != nil {
			errs = append(errs, fmt.Errorf("活动 #%d：%w", id, err))
			continue
		}
		if r == nil || r.Status != "ab_testing" {
			continue
		}
		winner, outcome, note, ready := DecideABWinner(*r, now)
		if !ready {
			continue
		}
		moved, applied, err := s.settleAB(r, winner, outcome, note)
		if err != nil {
			errs = append(errs, fmt.Errorf("活动 #%d：%w", id, err))
			continue
		}
		if !applied {
			continue // 刚被手动选了，或又加了等待时间
		}
		logs = append(logs, fmt.Sprintf("活动 #%d「%s」A/B 测试到时间了：%s剩下 %d 位接着用 %s 版发。", id, r.Name, note, moved, winner))
	}
	return logs, errors.Join(errs...)
}
