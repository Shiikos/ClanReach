package store

import (
	"database/sql"
	"strings"

	"clanreach/internal/models"
)

func (s *Store) CreateDiscoveryJob(country, region string, maxResults, minFit, minWorth int) (int64, error) {
	if maxResults <= 0 {
		maxResults = 20
	}
	if minFit <= 0 {
		minFit = 7
	}
	if minWorth <= 0 {
		minWorth = 7
	}
	res, err := s.db.Exec(`
		INSERT INTO discovery_jobs (country, region, max_results, min_fit_score, min_worth_score, status, owner_user_id)
		VALUES (?, ?, ?, ?, ?, 'pending', ?)
	`, country, region, maxResults, minFit, minWorth, s.ownerArg())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// 几家找到、待确认、已批准都现数，运行中也准。表里存的旧数字不再用。
const discoveryJobCols = `id, country, region, max_results, min_fit_score, min_worth_score, status,
	(SELECT COUNT(*) FROM prospect_leads p WHERE p.job_id = discovery_jobs.id),
	(SELECT COUNT(*) FROM prospect_leads p WHERE p.job_id = discovery_jobs.id AND p.status = 'pending_review'),
	(SELECT COUNT(*) FROM prospect_leads p WHERE p.job_id = discovery_jobs.id AND p.status = 'imported'),
	error_message, created_at, finished_at`

func (s *Store) GetDiscoveryJob(id int64) (models.DiscoveryJob, error) {
	var j models.DiscoveryJob
	var createdAt string
	var finishedAt sql.NullString
	var errMsg sql.NullString
	err := s.db.QueryRow(`SELECT `+discoveryJobCols+`
		FROM discovery_jobs WHERE id = ?
	`, id).Scan(
		&j.ID, &j.Country, &j.Region, &j.MaxResults, &j.MinFitScore, &j.MinWorthScore, &j.Status,
		&j.FoundCount, &j.QueuedCount, &j.ApprovedCount, &errMsg, &createdAt, &finishedAt,
	)
	if err != nil {
		return j, err
	}
	j.ErrorMessage = errMsg.String
	if t, ok := parseDateTime(createdAt); ok {
		j.CreatedAt = t
	}
	if finishedAt.Valid {
		if t, ok := parseDateTime(finishedAt.String); ok {
			j.FinishedAt = &t
		}
	}
	return j, nil
}

func (s *Store) ListDiscoveryJobs(limit int) ([]models.DiscoveryJob, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT `+discoveryJobCols+`
		FROM discovery_jobs ORDER BY id DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.DiscoveryJob
	for rows.Next() {
		var j models.DiscoveryJob
		var createdAt string
		var finishedAt sql.NullString
		var errMsg sql.NullString
		if err := rows.Scan(
			&j.ID, &j.Country, &j.Region, &j.MaxResults, &j.MinFitScore, &j.MinWorthScore, &j.Status,
			&j.FoundCount, &j.QueuedCount, &j.ApprovedCount, &errMsg, &createdAt, &finishedAt,
		); err != nil {
			return nil, err
		}
		j.ErrorMessage = errMsg.String
		if t, ok := parseDateTime(createdAt); ok {
			j.CreatedAt = t
		}
		if finishedAt.Valid {
			if t, ok := parseDateTime(finishedAt.String); ok {
				j.FinishedAt = &t
			}
		}
		list = append(list, j)
	}
	return list, rows.Err()
}

func scanProspectLead(row interface {
	Scan(dest ...interface{}) error
}) (models.ProspectLead, error) {
	var p models.ProspectLead
	var createdAt string
	var reviewedAt sql.NullString
	var contactID sql.NullInt64
	var storeName, website, domain, phone, email, address, state, zip, country sql.NullString
	var aiSummary, aiRaw, source, status sql.NullString
	err := row.Scan(
		&p.ID, &p.JobID, &storeName, &website, &domain, &phone, &email, &address, &state, &zip, &country,
		&p.FitScore, &p.WorthScore, &p.CompositeScore, &aiSummary, &aiRaw, &source, &status,
		&contactID, &reviewedAt, &createdAt,
	)
	if err != nil {
		return p, err
	}
	p.StoreName = storeName.String
	p.Website = website.String
	p.Domain = domain.String
	p.Phone = phone.String
	p.Email = email.String
	p.Address = address.String
	p.State = state.String
	p.ZipCode = zip.String
	p.Country = country.String
	p.AISummary = aiSummary.String
	p.AIRawJSON = aiRaw.String
	p.DiscoverySource = source.String
	p.Status = status.String
	if contactID.Valid {
		p.ContactID = &contactID.Int64
	}
	if reviewedAt.Valid {
		if t, ok := parseDateTime(reviewedAt.String); ok {
			p.ReviewedAt = &t
		}
	}
	if t, ok := parseDateTime(createdAt); ok {
		p.CreatedAt = t
	}
	return p, nil
}

const prospectLeadCols = `id, job_id, store_name, website, domain, phone, email, address, state, zip_code, country,
	fit_score, worth_score, composite_score, ai_summary, ai_raw_json, discovery_source, status, contact_id, reviewed_at, created_at`

func (s *Store) CreateProspectLead(p *models.ProspectLead) (int64, error) {
	return insertProspectLead(s.db, p)
}

func insertProspectLead(x interface {
	Exec(query string, args ...any) (sql.Result, error)
}, p *models.ProspectLead) (int64, error) {
	res, err := x.Exec(`
		INSERT INTO prospect_leads (job_id, store_name, website, domain, phone, email, address, state, zip_code, country, discovery_source, status)
		VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, 'analyzing')
	`, p.JobID, p.StoreName, p.Website, p.Domain, p.Phone, p.Email, p.Address, p.State, p.ZipCode, p.Country, p.DiscoverySource)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) GetProspectLead(id int64) (models.ProspectLead, error) {
	row := s.db.QueryRow(`SELECT `+prospectLeadCols+` FROM prospect_leads WHERE id = ?`, id)
	return scanProspectLead(row)
}

func (s *Store) ListProspectLeads(status string, jobID int64) ([]models.ProspectLead, error) {
	query := `SELECT ` + prospectLeadCols + ` FROM prospect_leads WHERE 1=1`
	var args []interface{}
	if status != "" {
		query += ` AND status = ?`
		args = append(args, status)
	}
	if jobID > 0 {
		query += ` AND job_id = ?`
		args = append(args, jobID)
	}
	query += ` ORDER BY composite_score DESC, id DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.ProspectLead
	for rows.Next() {
		p, err := scanProspectLead(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) ListProspectLeadsByIDs(ids []int64) ([]models.ProspectLead, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ph := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	query := `SELECT ` + prospectLeadCols + ` FROM prospect_leads WHERE id IN (` + strings.Join(ph, ",") + `)`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.ProspectLead
	for rows.Next() {
		p, err := scanProspectLead(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) UpdateProspectLeadScores(id int64, fit, worth int, composite float64, summary, rawJSON, status string) error {
	_, err := s.db.Exec(`
		UPDATE prospect_leads SET fit_score = ?, worth_score = ?, composite_score = ?,
			ai_summary = ?, ai_raw_json = ?, status = ? WHERE id = ?
	`, fit, worth, composite, summary, rawJSON, status, id)
	return err
}

func (s *Store) UpdateProspectLeadStatus(id int64, status string, contactID *int64) error {
	if contactID != nil {
		_, err := s.db.Exec(`
			UPDATE prospect_leads SET status = ?, contact_id = ?, reviewed_at = CURRENT_TIMESTAMP WHERE id = ?
		`, status, *contactID, id)
		return err
	}
	_, err := s.db.Exec(`
		UPDATE prospect_leads SET status = ?, reviewed_at = CURRENT_TIMESTAMP WHERE id = ?
	`, status, id)
	return err
}

func (s *Store) AccountDomainExists(domain string) (bool, error) {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return false, nil
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM accounts WHERE domain = ?`, domain).Scan(&n)
	return n > 0, err
}

func (s *Store) CountProspectLeadsByJobAndStatus(jobID int64, status string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM prospect_leads WHERE job_id = ? AND status = ?`, jobID, status).Scan(&n)
	return n, err
}
