package store

import (
	"clanreach/internal/services"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 评级有两种来源：手动（自己点的、表格导进来的）和 AI。
// accounts.grade_ai 记着 AI 给的那一级，和 grade 一样才算 AI 评的；其他途径写进来的评级
// （旧数据、脚本导表、退回旧版本后手动改的）grade_ai 对不上，自然都算手动，会固定住。
const aiGradeSQL = `(COALESCE(grade, '') <> '' AND COALESCE(grade_ai, '') = grade)`

// AI 评级任务的来由。
const (
	GradeJobOne  = "one"  // 点了「AI 评级」：重评并替换，包括手动固定的
	GradeJobBulk = "bulk" // 点了「补全」：缺资料的先补信息，没评级的评级
	GradeJobAuto = "auto" // 系统自动补评
)

// GradeAutoMaxTries 是自动补评每家最多试几次：第一次加最多 2 次重试。
const GradeAutoMaxTries = 3

// gradeAutoRetryAfter 是自动补评失败后隔多久再试。
const gradeAutoRetryAfter = time.Hour

const gradeTimeFmt = "2006-01-02 15:04:05"

// GradeInfo 是一家店的评级。
type GradeInfo struct {
	Grade string
	AI    bool // AI 评的
}

// GradeJob 是一家店的 AI 评级任务。
type GradeJob struct {
	AccountID int64
	Kind      string
	Status    string // queued / running / failed / done / canceled / stopped（额度用完等停下来，还没做）
	Run       int64
	Error     string
	Note      string // 评出来了，但有搜索服务没用上
	Tries     int    // 已经放回队列重试过几次
	Fill      bool   // 要先查资料、补店铺信息
	NoGrade   bool   // 已经有评级，这次只补信息
}

// Busy 为真时界面显示「评级中」。排在一键补评队伍里还没轮到的不算，那时还能自己选。
func (j GradeJob) Busy() bool {
	return !j.NoGrade && (j.Status == "running" || (j.Status == "queued" && j.Kind == GradeJobOne))
}

// noGradeSQL：不是点名重评、店又已经有评级，就只补信息。
const noGradeSQL = `(kind <> 'one' AND EXISTS (SELECT 1 FROM accounts a WHERE a.id = account_id AND COALESCE(a.grade, '') <> ''))`

// GradeBatch 是最近一次「补全」的进度。Failed 是没评出来的，Filled 是补上了信息的，Graded 是评好级的。
type GradeBatch struct {
	Total, Active, Failed, Filled, Graded int
	Stopped                               int    // 停下来还没做的
	StopReason                            string // 为什么停
}

// Done 是已经处理完的家数。
func (b GradeBatch) Done() int { return b.Total - b.Active }

// ValidGrade 把评级规范成 A/B/C/D；空串表示清空。不认识的返回 false。
func ValidGrade(g string) (string, bool) {
	g = strings.ToUpper(strings.TrimSpace(g))
	switch g {
	case "", "A", "B", "C", "D":
		return g, true
	}
	return "", false
}

// GradeFromScores 把 AI 给的合适度、价值（各 1–10）换成评级：平均 >=7 A，>=5 B，>=2 C，其余 D。
func GradeFromScores(fit, worth int) string {
	switch sum := fit + worth; {
	case sum >= 14:
		return "A"
	case sum >= 10:
		return "B"
	case sum >= 4:
		return "C"
	}
	return "D"
}

// SetAccountGrade 设置这家店的手动评级（A/B/C/D，空串清空）。
// 正在进行的 AI 评级一起作废，评完也不会盖掉刚选的。
func (s *Store) SetAccountGrade(accountID int64, grade string) error {
	g, ok := ValidGrade(grade)
	if !ok {
		return fmt.Errorf("评级只能是 A、B、C、D")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE accounts SET grade = ?, grade_ai = '' WHERE id = ?`, g, accountID); err != nil {
		return err
	}
	// 还排着要补信息的留着，轮到时只补信息。
	if _, err := tx.Exec(`UPDATE grade_jobs SET error = '',
		kind = CASE WHEN status = 'queued' AND fill = 1 THEN 'bulk' ELSE kind END,
		status = CASE WHEN status = 'queued' AND fill = 1 THEN 'queued' ELSE 'canceled' END WHERE account_id = ?`, accountID); err != nil {
		return err
	}
	return tx.Commit()
}

// AccountGrade 返回这家店的评级，没评过为空。
func (s *Store) AccountGrade(accountID int64) string { return s.AccountGradeInfo(accountID).Grade }

// AccountGradeInfo 返回这家店的评级和来源。
func (s *Store) AccountGradeInfo(accountID int64) GradeInfo {
	var g GradeInfo
	_ = s.db.QueryRow(`SELECT COALESCE(grade, ''), `+aiGradeSQL+` FROM accounts WHERE id = ?`, accountID).Scan(&g.Grade, &g.AI)
	return g
}

// AccountGrades 返回所有评过级的店。
func (s *Store) AccountGrades() map[int64]GradeInfo {
	out := map[int64]GradeInfo{}
	rows, err := s.db.Query(`SELECT id, grade, ` + aiGradeSQL + ` FROM accounts WHERE COALESCE(grade, '') != ''`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var g GradeInfo
		if rows.Scan(&id, &g.Grade, &g.AI) == nil {
			out[id] = g
		}
	}
	return out
}

// UngradedIDs 返回没评级的店。
func (s *Store) UngradedIDs() (out []int64) {
	rows, err := s.db.Query(`SELECT id FROM accounts WHERE COALESCE(grade, '') = ''`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}

// GradeJob 返回这家店最近一次 AI 评级任务，没有时 Status 为空。
func (s *Store) GradeJob(accountID int64) GradeJob {
	j := GradeJob{AccountID: accountID}
	_ = s.db.QueryRow(`SELECT kind, status, run, error, note, fill = 1, `+noGradeSQL+` FROM grade_jobs WHERE account_id = ?`, accountID).
		Scan(&j.Kind, &j.Status, &j.Run, &j.Error, &j.Note, &j.Fill, &j.NoGrade)
	return j
}

// BusyGradeJobs 返回界面上要显示「评级中」的店。
func (s *Store) BusyGradeJobs() map[int64]bool {
	out := map[int64]bool{}
	rows, err := s.db.Query(`SELECT account_id, kind, status, ` + noGradeSQL + ` FROM grade_jobs WHERE status IN ('queued', 'running')`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var j GradeJob
		if rows.Scan(&j.AccountID, &j.Kind, &j.Status, &j.NoGrade) == nil && j.Busy() {
			out[j.AccountID] = true
		}
	}
	return out
}

// QueueGradeOne 排上「AI 评级」：不管现在有没有评级都重评。已经在排或在评的不会重复跑。
func (s *Store) QueueGradeOne(accountID int64) error {
	_, err := s.db.Exec(`INSERT INTO grade_jobs (account_id, kind, status, queued_at) VALUES (?, ?, 'queued', ?)
		ON CONFLICT(account_id) DO UPDATE SET
			kind = excluded.kind, error = '',
			fill = CASE WHEN status IN ('queued', 'running') THEN fill ELSE 0 END,
			graded = 0, tries = 0, not_before = '',
			batch = CASE WHEN status IN ('queued', 'running') THEN batch ELSE 0 END,
			queued_at = CASE WHEN status IN ('queued', 'running') THEN queued_at ELSE excluded.queued_at END,
			status = CASE WHEN status = 'running' THEN 'running' ELSE 'queued' END`,
		accountID, GradeJobOne, time.Now().UTC().Format(gradeTimeFmt))
	return err
}

// QueueFillAndGrade 是「补全」按钮：缺资料的店排上补信息（canSearch 见 AccountsMissingInfo），没评级的店排上评级（grade 为假时只补信息），
// 两样都缺的只算一家，先补信息再评级。返回这次新排了几家。
// 上一次还没跑完时再点，只补上新出现的店，不会重复跑。
func (s *Store) QueueFillAndGrade(grade, canSearch bool) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var batch, active int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(batch), 0) FROM grade_jobs`).Scan(&batch); err != nil {
		return 0, err
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM grade_jobs WHERE batch = ? AND batch > 0 AND status IN ('queued', 'running')`, batch).Scan(&active); err != nil {
		return 0, err
	}
	if active == 0 {
		batch++
	}
	// 自动补评排着的转成这一批的；在跑的不动。这一批里刚失败的，等这批跑完再点才重试。
	res, err := tx.Exec(`WITH missing AS (`+missingInfoSQL+`)
		INSERT INTO grade_jobs (account_id, kind, status, batch, queued_at, fill)
		SELECT id, ?, 'queued', ?, ?, id IN (SELECT id FROM missing) FROM accounts
			WHERE id IN (SELECT id FROM missing) OR (? AND COALESCE(grade, '') = '')
		ON CONFLICT(account_id) DO UPDATE SET kind = excluded.kind, status = 'queued', batch = excluded.batch, error = '',
			queued_at = excluded.queued_at, fill = excluded.fill, graded = 0, tries = 0, not_before = ''
			WHERE batch <> excluded.batch AND status <> 'running' AND NOT (status = 'queued' AND kind = 'one')`,
		canSearch, canSearch, MissingInfoLimit, GradeJobBulk, batch, time.Now().UTC().Format(gradeTimeFmt), grade)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), tx.Commit()
}

// CurrentGradeBatch 返回最近一次「补全」的进度，从没点过时 Total 为 0。
func (s *Store) CurrentGradeBatch() GradeBatch {
	var b GradeBatch
	_ = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(status = 'failed'), 0), COALESCE(SUM(status IN ('queued', 'running')), 0),
			COALESCE(SUM(fill = 2), 0), COALESCE(SUM(graded), 0),
			COALESCE(SUM(status = 'stopped'), 0), COALESCE(MAX(CASE WHEN status = 'stopped' THEN error END), '')
		FROM grade_jobs WHERE batch > 0 AND batch = (SELECT MAX(batch) FROM grade_jobs)`).
		Scan(&b.Total, &b.Failed, &b.Active, &b.Filled, &b.Graded, &b.Stopped, &b.StopReason)
	return b
}

// QueueGradeAuto 给没评级的店自动排队：每天（按系统时区）最多 perDay 家，每家最多试 GradeAutoMaxTries 次。
func (s *Store) QueueGradeAuto(now time.Time, perDay int) (int, error) {
	day := now.In(services.ScheduleLocation()).Format("2006-01-02")
	var used int
	// 排着还没跑的也算进今天，免得每次检查都再排一批。
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM grade_jobs WHERE auto_day = ? OR (kind = ? AND status = 'queued')`, day, GradeJobAuto).Scan(&used); err != nil {
		return 0, err
	}
	if used >= perDay {
		return 0, nil
	}
	res, err := s.db.Exec(`INSERT INTO grade_jobs (account_id, kind, status, queued_at)
		SELECT a.id, ?, 'queued', ? FROM accounts a LEFT JOIN grade_jobs j ON j.account_id = a.id
		WHERE COALESCE(a.grade, '') = '' AND (j.account_id IS NULL OR (
			j.status NOT IN ('queued', 'running') AND j.auto_tries < ? AND COALESCE(j.ended_at, '') <= ?))
		ORDER BY COALESCE(j.auto_tries, 0), a.id DESC LIMIT ?
		ON CONFLICT(account_id) DO UPDATE SET kind = excluded.kind, status = 'queued', batch = 0, fill = 0, graded = 0, tries = 0, not_before = '', queued_at = excluded.queued_at`,
		GradeJobAuto, now.UTC().Format(gradeTimeFmt), GradeAutoMaxTries, now.Add(-gradeAutoRetryAfter).UTC().Format(gradeTimeFmt), perDay-used)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ClaimGradeJob 取下一家要评的店：手动点的最先，其次「补全」，最后自动补评。没有时 ok 为 false。
func (s *Store) ClaimGradeJob(now time.Time) (j GradeJob, ok bool, err error) {
	// 排队时已经有评级了（自己选了、导了表）、又不用补信息的，就不用跑了；「AI 评级」是点名要重评的，照评。
	if _, err = s.db.Exec(`UPDATE grade_jobs SET status = 'canceled' WHERE status = 'queued' AND fill <> 1 AND kind <> ?
		AND account_id IN (SELECT id FROM accounts WHERE COALESCE(grade, '') <> '')`, GradeJobOne); err != nil {
		return j, false, err
	}
	err = s.db.QueryRow(`UPDATE grade_jobs SET status = 'running', run = run + 1, error = '',
			auto_tries = auto_tries + (kind = 'auto'),
			auto_day = CASE WHEN kind = 'auto' THEN ? ELSE auto_day END
		WHERE account_id = (SELECT account_id FROM grade_jobs WHERE status = 'queued' AND not_before <= ?
			ORDER BY CASE kind WHEN 'one' THEN 0 WHEN 'bulk' THEN 1 ELSE 2 END, queued_at, account_id DESC LIMIT 1)
			AND status = 'queued'
		RETURNING account_id, kind, status, run, fill = 1, tries`, now.In(services.ScheduleLocation()).Format("2006-01-02"), now.UTC().Format(gradeTimeFmt)).Scan(&j.AccountID, &j.Kind, &j.Status, &j.Run, &j.Fill, &j.Tries)
	if errors.Is(err, sql.ErrNoRows) {
		return j, false, nil
	}
	return j, err == nil, err
}

// FinishGrade 写入 AI 评好的级。评的过程中用户自己选了、或店已经有了评级，就不写，返回 false。
func (s *Store) FinishGrade(j GradeJob, grade string) (bool, error) {
	g, ok := ValidGrade(grade)
	if !ok || g == "" {
		return false, fmt.Errorf("AI 给的评级不对：%q", grade)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// 先更新任务，拿到写锁；手动选过的任务已经是 canceled，这里对不上。
	var kind string
	err = tx.QueryRow(`UPDATE grade_jobs SET status = 'done', error = '', note = ?, ended_at = ? WHERE account_id = ? AND run = ? AND status = 'running' RETURNING kind`,
		j.Note, time.Now().UTC().Format(gradeTimeFmt), j.AccountID, j.Run).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// kind 重新读：自动评的过程中点了「AI 评级」，就按「AI 评级」算。
	res, err := tx.Exec(`UPDATE accounts SET grade = ?, grade_ai = ? WHERE id = ? AND (? = 'one' OR COALESCE(grade, '') = '')`, g, g, j.AccountID, kind)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := tx.Exec(`UPDATE grade_jobs SET graded = 1 WHERE account_id = ?`, j.AccountID); err != nil {
			return false, err
		}
	}
	return n > 0, tx.Commit()
}

// FinishFill 记下资料查完了，found 表示补上了信息。
func (s *Store) FinishFill(j GradeJob, found bool) error {
	v := 3
	if found {
		v = 2
	}
	_, err := s.db.Exec(`UPDATE grade_jobs SET fill = ? WHERE account_id = ? AND run = ?`, v, j.AccountID, j.Run)
	return err
}

// FinishWithoutGrade 结束一家只补信息、不用评级的店。
func (s *Store) FinishWithoutGrade(j GradeJob) error {
	_, err := s.db.Exec(`UPDATE grade_jobs SET status = 'done', ended_at = ? WHERE account_id = ? AND run = ? AND status = 'running'`,
		time.Now().UTC().Format(gradeTimeFmt), j.AccountID, j.Run)
	return err
}

// FailGrade 记下没评出来的原因；原来的评级不动。
func (s *Store) FailGrade(j GradeJob, reason string) error {
	_, err := s.db.Exec(`UPDATE grade_jobs SET status = 'failed', error = ?, ended_at = ? WHERE account_id = ? AND run = ? AND status = 'running'`,
		reason, time.Now().UTC().Format(gradeTimeFmt), j.AccountID, j.Run)
	return err
}

// RetryGrade 把因为太快、超时没做成的店放回队伍后面，wait 之后再试。不算自动补评的重试次数。
func (s *Store) RetryGrade(j GradeJob, now time.Time, wait time.Duration) error {
	_, err := s.db.Exec(`UPDATE grade_jobs SET status = 'queued', tries = tries + 1, queued_at = ?, not_before = ?,
		auto_tries = auto_tries - (kind = 'auto') WHERE account_id = ? AND run = ? AND status = 'running'`,
		now.UTC().Format(gradeTimeFmt), now.Add(wait).UTC().Format(gradeTimeFmt), j.AccountID, j.Run)
	return err
}

// ResetGradeTries 在搜索服务修好后，让之前没评出来的店可以重新自动补评。
func (s *Store) ResetGradeTries() error {
	_, err := s.db.Exec(`UPDATE grade_jobs SET auto_tries = 0 WHERE status = 'failed'`)
	return err
}

// StopGrades 在额度用完、秘钥无效时停下来：这一家和还排着的都不做了，留着以后再点。
// 单独点的「AI 评级」算没评出来，好让用户看到原因。
func (s *Store) StopGrades(j GradeJob, reason string, now time.Time) error {
	_, err := s.db.Exec(`UPDATE grade_jobs SET status = CASE WHEN kind = 'one' THEN 'failed' ELSE 'stopped' END, error = ?, ended_at = ?,
		auto_tries = auto_tries - (kind = 'auto' AND status = 'running'), auto_day = ''
		WHERE status = 'queued' OR (account_id = ? AND run = ? AND status = 'running')`,
		reason, now.UTC().Format(gradeTimeFmt), j.AccountID, j.Run)
	return err
}

// RequeueInterruptedGrades 把上次退出时评到一半的重新排上。
func (s *Store) RequeueInterruptedGrades() error {
	_, err := s.db.Exec(`UPDATE grade_jobs SET status = 'queued' WHERE status = 'running'`)
	return err
}

// SaveGradeView 把评级时 AI 写的看法存到联系人上。不动意向分：意向可能是手动改的。
// onlyEmpty 为真时，已经有看法的不改。
func (s *Store) SaveGradeView(contactID int64, fit, worth int, summary string, onlyEmpty bool) error {
	_, err := s.db.Exec(`UPDATE contacts SET fit_score = ?, worth_score = ?, ai_summary = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND (? = 0 OR COALESCE(ai_summary, '') = '')`, fit, worth, summary, contactID, onlyEmpty)
	return err
}
