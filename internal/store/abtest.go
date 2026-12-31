package store

import (
	"database/sql"
	"fmt"
	"math/rand"
	"time"
)

// A/B 测试：收件人随机分成 A、B 两组先各发一小部分，等一段时间看哪个版本回复多，
// 剩下的人（status = 'ab_hold'）再统一用定下来的版本发。怎么定见 ab_decide.go。

// ABTestMinRecipients 少于这个数不做 A/B，样本太小比不出结果。
const ABTestMinRecipients = 20

// ABTestShare 先发出去做测试的比例（A、B 各一半）。
const ABTestShare = 0.3

// SetupABTest 在建好活动、加好收件人之后调用：分组、给 B 组写入 B 版本内容、其余人先挂起。
func (s *Store) SetupABTest(campaignID int64, subjectB, bodyB string, waitHours int) (testA, testB, hold int, err error) {
	if waitHours <= 0 {
		waitHours = 48
	}
	rows, err := s.db.Query(`SELECT id FROM recipients WHERE campaign_id = ? AND status = 'pending' ORDER BY id`, campaignID)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return
		}
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) < ABTestMinRecipients {
		err = fmt.Errorf("A/B 测试至少要 %d 位收件人，现在只有 %d 位", ABTestMinRecipients, len(ids))
		return
	}
	rand.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	half := int(float64(len(ids))*ABTestShare) / 2
	if half < 5 {
		half = 5
	}
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	for i, id := range ids {
		switch {
		case i < half:
			_, err = tx.Exec(`UPDATE recipients SET variant = 'A' WHERE id = ?`, id)
			testA++
		case i < 2*half:
			_, err = tx.Exec(`UPDATE recipients SET variant = 'B', subject = ?, html_body = ? WHERE id = ?`, subjectB, bodyB, id)
			testB++
		default:
			_, err = tx.Exec(`UPDATE recipients SET status = 'ab_hold' WHERE id = ?`, id)
			hold++
		}
		if err != nil {
			return
		}
	}
	if _, err = tx.Exec(`UPDATE campaigns SET ab_enabled = 1, ab_subject_b = ?, ab_body_b = ?, ab_wait_hours = ?, ab_winner = '', ab_note = '' WHERE id = ?`,
		subjectB, bodyB, waitHours, campaignID); err != nil {
		return
	}
	err = tx.Commit()
	return
}

// ABResult 是一个 A/B 活动两组的成绩。
type ABResult struct {
	CampaignID     int64
	Name           string
	WaitHours      int
	Winner         string
	Note           string
	SubjectA       string
	SubjectB       string
	SentA, SentB   int
	OpenA, OpenB   int
	ReplyA, ReplyB int
	Hold           int
	GroupA, GroupB int    // 两组各有多少人，包括没发出的
	TestLeft       int    // 测试组里还没发的
	Status         string // 轮次现在的状态
	ScheduleMode   string
	Outcome        string // 怎么定的，见 ABWon 等；没定或旧规则定的是空
	LastTestSentAt *time.Time
}

func (s *Store) GetABResult(campaignID int64) (*ABResult, error) {
	r := &ABResult{CampaignID: campaignID}
	var enabled int
	err := s.db.QueryRow(`SELECT name, subject, COALESCE(ab_subject_b, ''), COALESCE(ab_enabled, 0), COALESCE(ab_wait_hours, 48),
		COALESCE(ab_winner, ''), COALESCE(ab_note, ''), status, COALESCE(schedule_mode, ''),
		COALESCE((SELECT outcome FROM ab_outcomes WHERE campaign_id = campaigns.id), '') FROM campaigns WHERE id = ?`, campaignID).
		Scan(&r.Name, &r.SubjectA, &r.SubjectB, &enabled, &r.WaitHours, &r.Winner, &r.Note, &r.Status, &r.ScheduleMode, &r.Outcome)
	if err != nil {
		return nil, err
	}
	if enabled == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT COALESCE(variant, ''), status, sent_at, first_read_at FROM recipients WHERE campaign_id = ?`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var variant, status string
		var sentAt, firstRead sql.NullString
		if err := rows.Scan(&variant, &status, &sentAt, &firstRead); err != nil {
			return nil, err
		}
		if status == "ab_hold" {
			r.Hold++
			continue
		}
		switch variant {
		case "A":
			r.GroupA++
		case "B":
			r.GroupB++
		}
		if status == "pending" || status == "sending" {
			r.TestLeft++
		}
		sent := nullStringToTime(sentAt)
		if sent == nil || (variant != "A" && variant != "B") {
			continue
		}
		// 只统计测试组；定下来以后补发的人 variant 是 W，不参与比较。
		if r.LastTestSentAt == nil || sent.After(*r.LastTestSentAt) {
			t := *sent
			r.LastTestSentAt = &t
		}
		opened := firstRead.Valid || status == "read" || status == "replied"
		replied := status == "replied"
		if variant == "A" {
			r.SentA++
			if opened {
				r.OpenA++
			}
			if replied {
				r.ReplyA++
			}
		} else {
			r.SentB++
			if opened {
				r.OpenB++
			}
			if replied {
				r.ReplyB++
			}
		}
	}
	return r, rows.Err()
}

// ListABTestingCampaigns 返回测试组已发完、在等结果的活动。
func (s *Store) ListABTestingCampaigns() ([]int64, error) {
	rows, err := s.db.Query(`SELECT id FROM campaigns WHERE status = 'ab_testing' AND COALESCE(ab_winner, '') = ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SetRecipientOffers 记下每位收件人信里用的报价诱饵，用来统计诱饵的回复率。
func (s *Store) SetRecipientOffers(campaignID int64, offerA, offerB string) error {
	if _, err := s.db.Exec(`UPDATE recipients SET offer_key = ? WHERE campaign_id = ? AND COALESCE(variant, '') IN ('', 'A')`, offerA, campaignID); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE recipients SET offer_key = ? WHERE campaign_id = ? AND variant = 'B'`, offerB, campaignID)
	return err
}

// OfferStat 是一条诱饵的成绩。
type OfferStat struct{ Sent, Replied int }

func (s *Store) OfferStats() (map[string]OfferStat, error) {
	rows, err := s.db.Query(`SELECT offer_key,
		SUM(CASE WHEN status IN ('sent','read','replied') THEN 1 ELSE 0 END),
		SUM(CASE WHEN status = 'replied' THEN 1 ELSE 0 END)
		FROM recipients WHERE COALESCE(offer_key, '') != '' GROUP BY offer_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]OfferStat{}
	for rows.Next() {
		var k string
		var st OfferStat
		if err := rows.Scan(&k, &st.Sent, &st.Replied); err != nil {
			return nil, err
		}
		out[k] = st
	}
	return out, rows.Err()
}
