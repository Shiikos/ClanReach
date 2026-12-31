package store

import (
	"database/sql"
	"errors"

	"clanreach/internal/models"
)

// 找新客户任务的状态。
const (
	DiscoveryPending     = "pending"
	DiscoveryRunning     = "running"
	DiscoveryCompleted   = "completed"
	DiscoveryFailed      = "failed"
	DiscoveryCancelled   = "cancelled"
	DiscoveryInterrupted = "interrupted"
)

// 每次搜索的状态，见 00007 升级文件。
const (
	SearchTodo   = "todo"
	SearchDone   = "done"
	SearchSaved  = "saved"
	SearchFailed = "failed"
)

// DiscoverySearch 是任务里的一次搜索。
type DiscoverySearch struct {
	Step     int
	Kind     string // places 或 web
	Query    string
	Status   string
	Provider string
	Error    string
	Found    string // 找到的店，JSON
}

// AddDiscoverySearches 列出这个任务要查的：先 Google 地图，再逐个网页搜索。
func (s *Store) AddDiscoverySearches(jobID int64, webQueries []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const q = `INSERT OR IGNORE INTO discovery_searches (job_id, step, kind, query) VALUES (?, ?, ?, ?)`
	if _, err := tx.Exec(q, jobID, 0, "places", ""); err != nil {
		return err
	}
	for i, query := range webQueries {
		if _, err := tx.Exec(q, jobID, i+1, "web", query); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListDiscoverySearches(jobID int64) ([]DiscoverySearch, error) {
	rows, err := s.db.Query(`SELECT step, kind, query, status, provider, error, found FROM discovery_searches WHERE job_id = ? ORDER BY step`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DiscoverySearch
	for rows.Next() {
		var x DiscoverySearch
		if err := rows.Scan(&x.Step, &x.Kind, &x.Query, &x.Status, &x.Provider, &x.Error, &x.Found); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// SaveDiscoverySearch 记下一次搜索的结果。
func (s *Store) SaveDiscoverySearch(jobID int64, x DiscoverySearch) error {
	_, err := s.db.Exec(`UPDATE discovery_searches SET status = ?, provider = ?, error = ?, found = ? WHERE job_id = ? AND step = ?`,
		x.Status, x.Provider, x.Error, x.Found, jobID, x.Step)
	return err
}

// RequeueFailedSearches 让没查成的搜索重查一次，返回有几次。
func (s *Store) RequeueFailedSearches(jobID int64) (int64, error) {
	res, err := s.db.Exec(`UPDATE discovery_searches SET status = 'todo', error = '' WHERE job_id = ? AND status = 'failed'`, jobID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SaveDiscoveredLeads 把找到的店存成线索，同时把这些搜索记成已存。两件事一起成功或一起不做。
func (s *Store) SaveDiscoveredLeads(jobID int64, leads []models.ProspectLead) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i := range leads {
		p := &leads[i]
		p.JobID = jobID
		if _, err := insertProspectLead(tx, p); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE discovery_searches SET status = 'saved' WHERE job_id = ? AND status = 'done'`, jobID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetDiscoveryStatus 换任务的状态。运行中的没有结束时间，也没有提示。
func (s *Store) SetDiscoveryStatus(id int64, status, message string) error {
	_, err := s.db.Exec(`UPDATE discovery_jobs SET status = ?1, error_message = NULLIF(?2, ''),
		finished_at = CASE WHEN ?1 IN ('pending', 'running') THEN NULL ELSE CURRENT_TIMESTAMP END WHERE id = ?3`, status, message, id)
	return err
}

// UnfinishedDiscoveryJobs 是上次退出时没做完的任务。
func (s *Store) UnfinishedDiscoveryJobs() ([]int64, error) {
	rows, err := s.db.Query(`SELECT id FROM discovery_jobs WHERE status IN ('pending', 'running') ORDER BY id`)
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

// DiscoveryOwner 是谁发起的任务，没记录返回 0。
func (s *Store) DiscoveryOwner(id int64) (int64, error) {
	var owner sql.NullInt64
	err := s.db.QueryRow(`SELECT owner_user_id FROM discovery_jobs WHERE id = ?`, id).Scan(&owner)
	return owner.Int64, err
}

// NextUnscoredLead 取这个任务下一家没评分的店。
func (s *Store) NextUnscoredLead(jobID int64) (models.ProspectLead, bool, error) {
	lead, err := scanProspectLead(s.db.QueryRow(`SELECT `+prospectLeadCols+` FROM prospect_leads WHERE job_id = ? AND status = 'analyzing' ORDER BY id LIMIT 1`, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return lead, false, nil
	}
	return lead, err == nil, err
}

// SaveProspectScore 存下评分和找到的邮箱。只写还没评的，不会盖掉已经处理过的。
func (s *Store) SaveProspectScore(id int64, fit, worth int, composite float64, summary, rawJSON, email, status string) error {
	_, err := s.db.Exec(`UPDATE prospect_leads SET fit_score = ?, worth_score = ?, composite_score = ?, ai_summary = ?, ai_raw_json = ?,
		email = COALESCE(NULLIF(?, ''), email), status = ? WHERE id = ? AND status = 'analyzing'`, fit, worth, composite, summary, rawJSON, email, status, id)
	return err
}

// FailProspectScore 记下这家没评成和原因。
func (s *Store) FailProspectScore(id int64, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE prospect_leads SET status = 'failed' WHERE id = ? AND status = 'analyzing'`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO prospect_lead_errors (lead_id, error) VALUES (?, ?) ON CONFLICT(lead_id) DO UPDATE SET error = excluded.error`, id, reason); err != nil {
		return err
	}
	return tx.Commit()
}

// RetryFailedLeads 让没评成的重新评，返回要重评几家、直接放回待确认几家。
// 以前入库失败的也记成 failed，它们已经有评分，不用再花钱评。
func (s *Store) RetryFailedLeads(jobID int64) (rescore, restored int64, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM prospect_lead_errors WHERE lead_id IN (SELECT id FROM prospect_leads WHERE job_id = ? AND status = 'failed')`, jobID); err != nil {
		return 0, 0, err
	}
	res, err := tx.Exec(`UPDATE prospect_leads SET status = 'pending_review', reviewed_at = NULL WHERE job_id = ? AND status = 'failed' AND composite_score > 0`, jobID)
	if err != nil {
		return 0, 0, err
	}
	if restored, err = res.RowsAffected(); err != nil {
		return 0, 0, err
	}
	if res, err = tx.Exec(`UPDATE prospect_leads SET status = 'analyzing' WHERE job_id = ? AND status = 'failed'`, jobID); err != nil {
		return 0, 0, err
	}
	if rescore, err = res.RowsAffected(); err != nil {
		return 0, 0, err
	}
	return rescore, restored, tx.Commit()
}

// ProspectLeadCounts 是任务里各种状态的线索各有几家。
func (s *Store) ProspectLeadCounts(jobID int64) (map[string]int, error) {
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM prospect_leads WHERE job_id = ? GROUP BY status`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		out[status] = n
	}
	return out, rows.Err()
}

// ProspectLeadIssue 是一家没评成或还没评的店。
type ProspectLeadIssue struct {
	Name   string
	Failed bool
	Error  string
}

func (s *Store) ProspectLeadIssues(jobID int64) ([]ProspectLeadIssue, error) {
	rows, err := s.db.Query(`SELECT COALESCE(NULLIF(p.store_name, ''), NULLIF(p.domain, ''), '没有店名'), p.status = 'failed', COALESCE(e.error, '')
		FROM prospect_leads p LEFT JOIN prospect_lead_errors e ON e.lead_id = p.id
		WHERE p.job_id = ? AND p.status IN ('failed', 'analyzing') ORDER BY p.status DESC, p.id LIMIT 100`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProspectLeadIssue
	for rows.Next() {
		var x ProspectLeadIssue
		if err := rows.Scan(&x.Name, &x.Failed, &x.Error); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
