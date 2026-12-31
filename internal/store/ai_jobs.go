package store

// AIPersonalizedJob 是千人千面活动的生成参数。保存在数据库里，服务重启后可以接着生成。
type AIPersonalizedJob struct {
	CampaignID     int64
	CampaignBrief  string
	EmailLength    string
	EmailStyle     string
	ProductContext string
	BrandProfile   string
	SenderName     string
}

func (s *Store) SaveAIPersonalizedJob(j AIPersonalizedJob) error {
	_, err := s.db.Exec(`
		INSERT INTO ai_personalized_jobs (campaign_id, campaign_brief, email_length, email_style, product_context, brand_profile, sender_name)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(campaign_id) DO UPDATE SET
			campaign_brief = excluded.campaign_brief, email_length = excluded.email_length,
			email_style = excluded.email_style, product_context = excluded.product_context,
			brand_profile = excluded.brand_profile, sender_name = excluded.sender_name`,
		j.CampaignID, j.CampaignBrief, j.EmailLength, j.EmailStyle, j.ProductContext, j.BrandProfile, j.SenderName)
	return err
}

func (s *Store) DeleteAIPersonalizedJob(campaignID int64) error {
	_, err := s.db.Exec(`DELETE FROM ai_personalized_jobs WHERE campaign_id = ?`, campaignID)
	return err
}

// ListUnfinishedAIPersonalizedJobs 返回还有收件人在等待生成的任务。
func (s *Store) ListUnfinishedAIPersonalizedJobs() ([]AIPersonalizedJob, error) {
	rows, err := s.db.Query(`
		SELECT j.campaign_id, j.campaign_brief, j.email_length, j.email_style, j.product_context, j.brand_profile, j.sender_name
		FROM ai_personalized_jobs j
		WHERE EXISTS (SELECT 1 FROM recipients r WHERE r.campaign_id = j.campaign_id AND r.gen_status = 'pending')
		ORDER BY j.campaign_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AIPersonalizedJob
	for rows.Next() {
		var j AIPersonalizedJob
		if err := rows.Scan(&j.CampaignID, &j.CampaignBrief, &j.EmailLength, &j.EmailStyle, &j.ProductContext, &j.BrandProfile, &j.SenderName); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// FailOrphanedPendingGenerations 处理没有生成参数、却还在「生成中」的收件人（本功能上线前留下的），
// 标为生成失败，避免页面一直显示生成中、活动永远不能发送。返回处理的收件人数。
func (s *Store) FailOrphanedPendingGenerations() (int64, error) {
	res, err := s.db.Exec(`
		UPDATE recipients SET gen_status = 'failed'
		WHERE gen_status = 'pending'
		  AND campaign_id NOT IN (SELECT campaign_id FROM ai_personalized_jobs)`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
