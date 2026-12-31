package services

import (
	"encoding/json"

	"clanreach/internal/models"
)

// ScoreProspectResearch 让 AI 按查好的资料评分。资料和评分分开，AI 太忙要重试时不用再花钱查一遍。
func ScoreProspectResearch(research CustomerResearchInput, ds *DeepSeekClient) (models.ProspectScoreResult, error) {
	payload, err := json.Marshal(research)
	if err != nil {
		return models.ProspectScoreResult{}, err
	}
	return ds.ScoreProspectFit(string(payload))
}

// ScoreCustomer runs enrich + AI scoring for an existing CRM customer (same model as prospects).
func ScoreCustomer(cust models.Customer, opts CustomerResearchOptions, ds *DeepSeekClient) (models.ProspectScoreResult, CustomerResearchInput, error) {
	var empty models.ProspectScoreResult
	research, err := GatherCustomerResearch(cust, opts)
	if err != nil {
		return empty, research, err
	}
	payload, err := json.Marshal(research)
	if err != nil {
		return empty, research, err
	}
	score, err := ds.ScoreProspectFit(string(payload))
	return score, research, err
}
