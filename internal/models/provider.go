package models

type ProviderAnalytics struct {
	Provider  string  `json:"provider"`
	TotalSent int     `json:"total_sent"`
	TotalRead int     `json:"total_read"`
	ReadRate  float64 `json:"read_rate"`
}
