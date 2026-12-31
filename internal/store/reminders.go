package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Reminder 是给一家店设的提醒。Date 和 Time 是系统时区里的哪天几点，Time 可以为空。
type Reminder struct {
	ID          int64
	AccountID   int64
	Store       string
	UserID      int64 // 归谁做；0 是没有人
	UserName    string
	UserOff     bool // 这个人已停用
	CreatedBy   int64
	CreatorName string
	Date        string
	Time        string
	Note        string
	CreatedAt   time.Time
	DoneAt      time.Time // 零值 = 没做完
	DoneByName  string
}

// Due 为真表示到这一刻（系统时区）已经该做了：没写几点的当天就算，写了几点的到点才算。
func (r Reminder) Due(now time.Time) bool {
	day := now.Format("2006-01-02")
	return r.Date < day || (r.Date == day && r.Time <= now.Format("15:04"))
}

// ReminderFilter 是列提醒时的条件，零值不限。
type ReminderFilter struct {
	AccountID    int64
	UserID       int64
	AssignedBy   int64 // 这个人指派给别人的
	DisabledUser bool  // 归已停用的人，或者没有人
	DueBy        string
	WithDone     bool
	Limit        int
}

const reminderSelect = `SELECT m.id, m.account_id, COALESCE(NULLIF(a.display_name, ''), a.domain, ''), COALESCE(m.user_id, 0),
	COALESCE(u.name, ''), COALESCE(u.status, '') = 'disabled', COALESCE(m.created_by, 0), COALESCE(c.name, ''),
	m.due_date, m.due_time, m.note, m.created_at, COALESCE(m.done_at, 0), COALESCE(d.name, '')
	FROM reminders m JOIN accounts a ON a.id = m.account_id
	LEFT JOIN users u ON u.id = m.user_id LEFT JOIN users c ON c.id = m.created_by LEFT JOIN users d ON d.id = m.done_by`

func scanReminder(row interface{ Scan(...any) error }) (Reminder, error) {
	var r Reminder
	var created, done int64
	err := row.Scan(&r.ID, &r.AccountID, &r.Store, &r.UserID, &r.UserName, &r.UserOff, &r.CreatedBy, &r.CreatorName,
		&r.Date, &r.Time, &r.Note, &created, &done, &r.DoneByName)
	r.CreatedAt = time.Unix(created, 0)
	if done > 0 {
		r.DoneAt = time.Unix(done, 0)
	}
	return r, err
}

// ListReminders 按到期先后列出提醒。
func (s *Store) ListReminders(f ReminderFilter) ([]Reminder, error) {
	where, args := f.where()
	q := reminderSelect + where + ` ORDER BY m.due_date, m.due_time, m.id`
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reminder
	for rows.Next() {
		r, err := scanReminder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CountReminders 数符合条件的提醒，不看 Limit。
func (s *Store) CountReminders(f ReminderFilter) (int, error) {
	where, args := f.where()
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM reminders m LEFT JOIN users u ON u.id = m.user_id`+where, args...).Scan(&n)
	return n, err
}

func (f ReminderFilter) where() (string, []any) {
	var cond []string
	var args []any
	add := func(c string, a ...any) { cond, args = append(cond, c), append(args, a...) }
	if !f.WithDone {
		add("m.done_at IS NULL")
	}
	if f.AccountID != 0 {
		add("m.account_id = ?", f.AccountID)
	}
	if f.UserID != 0 {
		add("m.user_id = ?", f.UserID)
	}
	if f.AssignedBy != 0 {
		add("m.created_by = ? AND COALESCE(m.user_id, 0) <> ?", f.AssignedBy, f.AssignedBy)
	}
	if f.DisabledUser {
		add("(u.id IS NULL OR u.status = 'disabled')")
	}
	if f.DueBy != "" {
		add("m.due_date <= ?", f.DueBy)
	}
	if len(cond) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(cond, " AND "), args
}

func (s *Store) GetReminder(id int64) (Reminder, error) {
	return scanReminder(s.db.QueryRow(reminderSelect+` WHERE m.id = ?`, id))
}

// CreateReminder 新建一条提醒，记在当前用户名下（创建人），UserID 是归谁做。
func (s *Store) CreateReminder(r Reminder) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO reminders (account_id, user_id, created_by, due_date, due_time, note, created_at)
		VALUES (?, NULLIF(?, 0), ?, ?, ?, ?, ?)`, r.AccountID, r.UserID, s.ownerArg(), r.Date, r.Time, r.Note, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ErrReminderDone：这条提醒已经做完或删掉了，不能再改。
var ErrReminderDone = errors.New("这条提醒已经做完或删掉了，刷新看看")

func reminderChanged(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrReminderDone
	}
	return nil
}

// UpdateReminder 改日期、内容或归谁做。只改没做完的。
func (s *Store) UpdateReminder(r Reminder) error {
	return reminderChanged(s.db.Exec(`UPDATE reminders SET user_id = NULLIF(?, 0), due_date = ?, due_time = ?, note = ? WHERE id = ? AND done_at IS NULL`,
		r.UserID, r.Date, r.Time, r.Note, r.ID))
}

func (s *Store) FinishReminder(id int64) error {
	return reminderChanged(s.db.Exec(`UPDATE reminders SET done_at = ?, done_by = ? WHERE id = ? AND done_at IS NULL`, time.Now().Unix(), s.ownerArg(), id))
}

func (s *Store) DeleteReminder(id int64) error {
	return reminderChanged(s.db.Exec(`DELETE FROM reminders WHERE id = ? AND done_at IS NULL`, id))
}

// TransferReminders 把一个人没做完的提醒都转给另一个人，返回转了几条。
func (s *Store) TransferReminders(from, to int64) (int64, error) {
	res, err := s.db.Exec(`UPDATE reminders SET user_id = ? WHERE user_id = ? AND done_at IS NULL`, to, from)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// OpenReminderCounts 是每个人没做完的提醒数。
func (s *Store) OpenReminderCounts() (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT user_id, COUNT(*) FROM reminders WHERE done_at IS NULL AND user_id IS NOT NULL GROUP BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// carryAccount 在一家店要并进另一家、自己会被删掉之前调用，把提醒和负责人带过去。
func carryAccount(db execer, from, to int64) error {
	if _, err := db.Exec(`UPDATE reminders SET account_id = ? WHERE account_id = ?`, to, from); err != nil {
		return err
	}
	// 留下的店有负责人就不变，没有才用这一家的。
	_, err := db.Exec(`UPDATE accounts SET owner_user_id = (SELECT owner_user_id FROM accounts WHERE id = ?) WHERE id = ? AND owner_user_id IS NULL`, from, to)
	return err
}

// carryIfEmptied 是单个联系人搬走时用的：原来那家店没有别人了、马上要删，才带过去。
func (s *Store) carryIfEmptied(from, to int64) error {
	n, err := s.CountContactsByAccount(from)
	if err != nil || n > 0 {
		return err
	}
	return carryAccount(s.db, from, to)
}
