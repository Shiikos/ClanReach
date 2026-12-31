package models

import "time"

type GlobalAnalytics struct {
	TotalCampaigns int     `json:"total_campaigns"`
	TotalSent      int     `json:"total_sent"`
	TotalRead      int     `json:"total_read"`
	TotalUnread    int     `json:"total_unread"`
	OverallReadRate float64 `json:"overall_read_rate"`
	AvgReadRate    float64 `json:"avg_read_rate"`
}

type CampaignAnalytics struct {
	ID              int64     `json:"id"`
	Name            string    `json:"name"`
	Subject         string    `json:"subject"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	Total           int       `json:"total"`
	Sent            int       `json:"sent"`
	Read            int       `json:"read"`
	ReadRate        float64   `json:"read_rate"`
	AvgOpenCount    float64   `json:"avg_open_count"`
	AvgReadMinutes  *float64  `json:"avg_read_minutes"`
}

type ReadTimelinePoint struct {
	Bucket string `json:"bucket"`
	Count  int    `json:"count"`
}

type OpenDistribution struct {
	Once    int `json:"once"`
	TwoThree int `json:"two_three"`
	More    int `json:"more"`
}

type CampaignDetailAnalytics struct {
	CampaignAnalytics
	OpenDistribution OpenDistribution   `json:"open_distribution"`
	Timeline         []ReadTimelinePoint `json:"timeline"`
}
