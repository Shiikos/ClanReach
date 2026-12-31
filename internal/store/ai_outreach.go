package store

import (
	"fmt"

	"clanreach/internal/models"
)

func (s *Store) ListAIOutreachCampaigns(limit int) ([]models.AIOutreachRow, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`
		SELECT id, name, subject, status, COALESCE(source, 'manual'), created_at
		FROM campaigns
		WHERE source = 'ai_outreach'
		ORDER BY id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query ai outreach campaigns: %w", err)
	}

	type campaignRow struct {
		id        int64
		name      string
		subject   string
		status    string
		source    string
		createdAt string
	}
	var campaigns []campaignRow
	for rows.Next() {
		var c campaignRow
		if err := rows.Scan(&c.id, &c.name, &c.subject, &c.status, &c.source, &c.createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		campaigns = append(campaigns, c)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var list []models.AIOutreachRow
	for _, c := range campaigns {
		var row models.AIOutreachRow
		row.CampaignID = c.id
		row.Name = c.name
		row.Subject = c.subject
		row.Status = c.status
		row.Source = c.source
		if t, ok := parseDateTime(c.createdAt); ok {
			row.CreatedAt = t
		}

		recipients, err := s.ListRecipients(row.CampaignID)
		if err != nil {
			return nil, fmt.Errorf("list recipients for campaign %d: %w", row.CampaignID, err)
		}
		if len(recipients) > 0 {
			row.Email = recipients[0].Email
			if recipients[0].Name != "" {
				row.StoreName = recipients[0].Name
			}
		}

		if row.Email != "" {
			if cust, err := s.GetCustomerByEmail(row.Email); err == nil {
				row.CustomerID = cust.ID
				if cust.StoreName != "" {
					row.StoreName = cust.StoreName
				}
			}
		}

		stats, err := s.GetCampaignStats(row.CampaignID)
		if err != nil {
			return nil, err
		}
		row.Stats = stats
		list = append(list, row)
	}
	return list, nil
}
