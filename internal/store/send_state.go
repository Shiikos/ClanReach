package store

import (
	"errors"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

// 收件人发送状态：
//   pending  待发送
//   sending  已被某一批次占用、正在投递
//   sent     已发出（之后可能变成 read / replied）
//   failed   投递失败，last_error 记录原因，可以手动重试
//
// 每封邮件发出前都要先把收件人从 pending 改成 sending，改成功的那一方才能发。
// 这样无论是双击发送、两个页面同时点，还是手动发送碰上定时任务，同一个收件人都只会被投递一次。

// InterruptedSendError 是服务重启时仍处于 sending 的收件人的失败原因。
const InterruptedSendError = "发送过程中服务重启，" + services.DeliveryUnknownNote

// ClaimRecipientForSend 把收件人从 pending 占用为 sending。返回 false 表示已被别的批次占用或不再待发送。
func (s *Store) ClaimRecipientForSend(id int64) (bool, error) {
	// 对方退订过的，直接标成失败并写明原因，不发。
	if _, err := s.db.Exec(`
		UPDATE recipients SET status = 'failed', last_error = '对方已退订，系统不再给这个邮箱发信'
		WHERE id = ? AND status = 'pending'
		  AND LOWER(TRIM(COALESCE(NULLIF(to_addr, ''), email))) IN (SELECT email FROM do_not_contact)`, id); err != nil {
		return false, err
	}
	res, err := s.db.Exec(`UPDATE recipients SET status = 'sending' WHERE id = ? AND status = 'pending'`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// MarkRecipientFailed 记录一次投递失败。失败的收件人不会被定时任务自动重发。
func (s *Store) MarkRecipientFailed(id int64, reason string) error {
	_, err := s.db.Exec(`UPDATE recipients SET status = 'failed', last_error = ? WHERE id = ?`, reason, id)
	return err
}

// ErrCampaignBusy 表示活动正在发送中，不能重试或再次发送。
var ErrCampaignBusy = errors.New("活动正在发送中，请等这一批发完再操作")

// ClaimCampaignForManualSend 把草稿或已排期的活动标为发送中。
// 返回 false 表示活动已在发送中或已发完（比如双击了发送按钮），调用方应拒绝这次发送。
func (s *Store) ClaimCampaignForManualSend(id int64) (bool, error) {
	res, err := s.db.Exec(`
		UPDATE campaigns SET status = 'sending', scheduled_at = NULL
		WHERE id = ? AND status IN ('draft', 'scheduled')`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// SettleCampaignAfterBatch 在一批发送结束后更新活动状态：
// 还有收件人正在被别的批次发送 → 不动，由最后结束的那一批来整理；
// 没有待发送的收件人 → sent；
// 智能发送 (STO) 活动还有排在后面的收件人 → 保持 sending，由定时任务继续发；
// 其他情况（比如 AI 内容还没生成好的收件人）→ 回到 draft，用户可以再次发送。
func (s *Store) SettleCampaignAfterBatch(campaignID int64) error {
	_, err := s.db.Exec(`
		UPDATE campaigns SET status = CASE
			WHEN NOT EXISTS (
				SELECT 1 FROM recipients WHERE campaign_id = campaigns.id AND status = 'pending'
			) AND EXISTS (
				SELECT 1 FROM recipients WHERE campaign_id = campaigns.id AND status = 'ab_hold'
			) THEN 'ab_testing'
			WHEN NOT EXISTS (
				SELECT 1 FROM recipients WHERE campaign_id = campaigns.id AND status = 'pending'
			) THEN 'sent'
			WHEN COALESCE(schedule_mode, 'uniform') = ? THEN status
			ELSE 'draft'
		END
		WHERE id = ? AND status = 'sending'
		  AND NOT EXISTS (
			SELECT 1 FROM recipients WHERE campaign_id = campaigns.id AND status = 'sending'
		  )`, models.ScheduleModeSTO, campaignID)
	return err
}

// RetryFailedRecipients 把失败的收件人重新放回待发送，返回放回的数量。
// 活动随后回到 draft，由用户再点一次发送；发送中的活动不允许重试。
func (s *Store) RetryFailedRecipients(campaignID int64) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var status string
	if err := tx.QueryRow(`SELECT status FROM campaigns WHERE id = ?`, campaignID).Scan(&status); err != nil {
		return 0, err
	}
	if status == "sending" {
		return 0, ErrCampaignBusy
	}

	res, err := tx.Exec(`
		UPDATE recipients SET status = 'pending', last_error = NULL, scheduled_at = NULL
		WHERE campaign_id = ? AND status = 'failed'`, campaignID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n > 0 {
		if _, err := tx.Exec(`
			UPDATE campaigns SET status = 'draft', scheduled_at = NULL, sto_start_at = NULL, schedule_mode = ?
			WHERE id = ?`, models.ScheduleModeUniform, campaignID); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

// RecoverInterruptedSends 在服务启动时调用，处理上次退出时没发完的批次：
// 仍是 sending 的收件人无法确认是否送达，标为失败并说明原因，交给用户决定是否重试；
// 然后按 SettleCampaignAfterBatch 的规则整理所有停在发送中的活动。
func (s *Store) RecoverInterruptedSends() (recipients int64, err error) {
	res, err := s.db.Exec(`UPDATE recipients SET status = 'failed', last_error = ? WHERE status = 'sending'`, InterruptedSendError)
	if err != nil {
		return 0, err
	}
	recipients, err = res.RowsAffected()
	if err != nil {
		return 0, err
	}

	// 分几天发的，接着发剩下的，见 send_limit.go。
	if err := s.resumeLimitedSends(time.Now()); err != nil {
		return recipients, err
	}
	rows, err := s.db.Query(`SELECT id FROM campaigns WHERE status = 'sending'`)
	if err != nil {
		return recipients, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return recipients, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return recipients, err
	}
	for _, id := range ids {
		if err := s.SettleCampaignAfterBatch(id); err != nil {
			return recipients, err
		}
	}
	return recipients, nil
}
