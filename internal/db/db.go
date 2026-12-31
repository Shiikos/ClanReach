package db

import (
	"database/sql"
	_ "embed"
	"fmt"
	"strings"

	"clanreach/internal/services"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

func Open(path string) (*sql.DB, error) {
	// busy_timeout：后台任务和网页同时写库时，等最多 5 秒再报「database is locked」。
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", path)
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if err := conn.Ping(); err != nil {
		return nil, err
	}
	if path != ":memory:" {
		if err := backupBeforeUpgrade(conn, path); err != nil {
			return nil, fmt.Errorf("升级前备份失败: %w", err)
		}
	}
	if _, err := conn.Exec(schemaSQL); err != nil {
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	if err := migrateCustomers(conn); err != nil {
		return nil, fmt.Errorf("migrate customers: %w", err)
	}
	if err := migrateAccountsContacts(conn); err != nil {
		return nil, fmt.Errorf("migrate accounts/contacts: %w", err)
	}
	if err := migrateCampaigns(conn); err != nil {
		return nil, fmt.Errorf("migrate campaigns: %w", err)
	}
	if err := migrateSTO(conn); err != nil {
		return nil, fmt.Errorf("migrate sto: %w", err)
	}
	if err := migrateRecipientPersonalized(conn); err != nil {
		return nil, fmt.Errorf("migrate recipient personalized: %w", err)
	}
	if err := migrateContactScores(conn); err != nil {
		return nil, fmt.Errorf("migrate contact scores: %w", err)
	}
	if err := migrateRecipientLastError(conn); err != nil {
		return nil, fmt.Errorf("migrate recipient last_error: %w", err)
	}
	for _, stmt := range []string{
		`ALTER TABLE campaign_followups ADD COLUMN step INTEGER DEFAULT 1`,
		`ALTER TABLE followup_logs ADD COLUMN status TEXT DEFAULT 'sent'`,
		`ALTER TABLE followup_logs ADD COLUMN error TEXT`,
		`ALTER TABLE read_events ADD COLUMN kind TEXT DEFAULT 'human'`,
		`ALTER TABLE recipients ADD COLUMN possible_open_at DATETIME`,
		`ALTER TABLE recipients ADD COLUMN clicked_at DATETIME`,
		`ALTER TABLE recipients ADD COLUMN click_count INTEGER DEFAULT 0`,
		`ALTER TABLE recipients ADD COLUMN message_id TEXT`,
	} {
		if _, err := conn.Exec(stmt); err != nil && !isDuplicateColumn(err) {
			return nil, fmt.Errorf("migrate followups: %w", err)
		}
	}
	// 老库里这一列叫 spark_id，改成和读信方式无关的名字。
	if err := renameColumn(conn, "inbound_replies", "spark_id", "source_id"); err != nil {
		return nil, fmt.Errorf("migrate inbound_replies: %w", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS inbound_replies (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			source_id INTEGER NOT NULL UNIQUE,
			recipient_id INTEGER NOT NULL,
			campaign_id INTEGER NOT NULL,
			contact_email TEXT NOT NULL,
			from_name TEXT,
			subject TEXT,
			body TEXT,
			received_at DATETIME,
			is_read INTEGER NOT NULL DEFAULT 0,
			answered_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_inbound_replies_received ON inbound_replies(received_at)`,
		`CREATE TABLE IF NOT EXISTS do_not_contact (
			email TEXT PRIMARY KEY,
			reason TEXT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS inbound_answers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			inbound_reply_id INTEGER NOT NULL REFERENCES inbound_replies(id) ON DELETE CASCADE,
			body TEXT NOT NULL,
			message_id TEXT,
			sent_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			return nil, fmt.Errorf("migrate inbound replies: %w", err)
		}
	}
	for _, stmt := range []string{
		`ALTER TABLE inbound_replies ADD COLUMN category TEXT DEFAULT ''`,
		`ALTER TABLE recipients ADD COLUMN followup_not_before DATETIME`,
		`ALTER TABLE recipients ADD COLUMN variant TEXT DEFAULT ''`,
		`ALTER TABLE recipients ADD COLUMN offer_key TEXT DEFAULT ''`,
		`ALTER TABLE campaigns ADD COLUMN ab_enabled INTEGER DEFAULT 0`,
		`ALTER TABLE campaigns ADD COLUMN ab_subject_b TEXT DEFAULT ''`,
		`ALTER TABLE campaigns ADD COLUMN ab_body_b TEXT DEFAULT ''`,
		`ALTER TABLE campaigns ADD COLUMN ab_wait_hours INTEGER DEFAULT 48`,
		`ALTER TABLE campaigns ADD COLUMN ab_winner TEXT DEFAULT ''`,
		`ALTER TABLE campaigns ADD COLUMN ab_note TEXT DEFAULT ''`,
		`ALTER TABLE inbound_replies ADD COLUMN forwarded_at DATETIME`,
		`ALTER TABLE inbound_replies ADD COLUMN forwarded_to TEXT DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN notes TEXT DEFAULT ''`,
		`ALTER TABLE campaigns ADD COLUMN purpose TEXT DEFAULT ''`,
		`ALTER TABLE campaigns ADD COLUMN audience TEXT DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN is_dealer INTEGER DEFAULT 0`,
		`ALTER TABLE accounts ADD COLUMN store_type TEXT DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN instagram TEXT DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN enriched_at TEXT DEFAULT ''`,
		// 用店名、地址搜过的时间。以前只看邮箱域名、没找到官网的店这里是空的，可以再点一次「补全」。
		`ALTER TABLE accounts ADD COLUMN searched_at TEXT DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN research_report TEXT DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN research_at TEXT DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN grade TEXT DEFAULT ''`,
		// AI 给的评级，和 grade 一样才算 AI 评的；空或对不上 = 手动评级，AI 不会自动改。
		`ALTER TABLE accounts ADD COLUMN grade_ai TEXT DEFAULT ''`,
		// AI 评级任务，每家店一行。旧版本不认识这张表，退回去也不受影响。
		`CREATE TABLE IF NOT EXISTS grade_jobs (
			account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
			kind TEXT NOT NULL,
			status TEXT NOT NULL,
			run INTEGER NOT NULL DEFAULT 0,
			batch INTEGER NOT NULL DEFAULT 0,
			auto_tries INTEGER NOT NULL DEFAULT 0,
			auto_day TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '',
			queued_at TEXT NOT NULL DEFAULT '',
			ended_at TEXT NOT NULL DEFAULT ''
		)`,
		// 「补全」按钮：fill = 0 不用查资料，1 要先查资料，2 查过并补上了，3 查过没找到；graded = 这次评好了级。
		`ALTER TABLE grade_jobs ADD COLUMN fill INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE grade_jobs ADD COLUMN graded INTEGER NOT NULL DEFAULT 0`,
		// 因为太快、超时放回队列几次了；最早什么时候再试。
		`ALTER TABLE grade_jobs ADD COLUMN tries INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE grade_jobs ADD COLUMN not_before TEXT NOT NULL DEFAULT ''`,
		// 评出来了，但哪个搜索服务没用上。
		`ALTER TABLE grade_jobs ADD COLUMN note TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE recipients ADD COLUMN sent_subject TEXT DEFAULT ''`,
		`ALTER TABLE recipients ADD COLUMN sent_html TEXT DEFAULT ''`,
		`ALTER TABLE campaigns ADD COLUMN archived INTEGER DEFAULT 0`,
		// 抄送：联系人在店里的角色（primary = TO，cc = 抄送，空 = 不参与群发），cc_off = 关掉抄送。
		`ALTER TABLE contacts ADD COLUMN role TEXT DEFAULT ''`,
		`ALTER TABLE contacts ADD COLUMN cc_off INTEGER DEFAULT 0`,
		// 每个联系人自己的 WhatsApp 号码（空 = 用他自己的电话）。
		`ALTER TABLE contacts ADD COLUMN whatsapp TEXT DEFAULT ''`,
		// 收件人实际发给的 TO（换了 TO 时才有）和抄送名单（逗号分隔）。
		`ALTER TABLE recipients ADD COLUMN to_addr TEXT DEFAULT ''`,
		`ALTER TABLE recipients ADD COLUMN cc TEXT DEFAULT ''`,
		// 联系人以前用过的邮箱（小写），改邮箱后还能找到以前的往来。旧版本不认识这张表，退回去也不受影响。
		`CREATE TABLE IF NOT EXISTS contact_old_emails (
			email TEXT PRIMARY KEY,
			contact_id INTEGER NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
			changed_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
	} {
		if _, err := conn.Exec(stmt); err != nil && !isDuplicateColumn(err) {
			return nil, fmt.Errorf("migrate reply categories: %w", err)
		}
	}
	if _, err := conn.Exec(`CREATE TABLE IF NOT EXISTS click_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		recipient_id INTEGER NOT NULL REFERENCES recipients(id) ON DELETE CASCADE,
		url TEXT NOT NULL,
		ip TEXT,
		user_agent TEXT,
		kind TEXT NOT NULL DEFAULT 'human',
		clicked_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		return nil, fmt.Errorf("migrate click_events: %w", err)
	}
	if _, err := conn.Exec(`CREATE INDEX IF NOT EXISTS idx_click_events_recipient ON click_events(recipient_id)`); err != nil {
		return nil, fmt.Errorf("migrate click_events index: %w", err)
	}
	if _, err := conn.Exec(`CREATE TABLE IF NOT EXISTS ai_personalized_jobs (
		campaign_id INTEGER PRIMARY KEY REFERENCES campaigns(id) ON DELETE CASCADE,
		campaign_brief TEXT NOT NULL DEFAULT '',
		email_length TEXT NOT NULL DEFAULT '',
		email_style TEXT NOT NULL DEFAULT '',
		product_context TEXT NOT NULL DEFAULT '',
		brand_profile TEXT NOT NULL DEFAULT '',
		sender_name TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		return nil, fmt.Errorf("migrate ai_personalized_jobs: %w", err)
	}
	if err := upgrade(conn); err != nil {
		return nil, fmt.Errorf("升级数据库失败: %w", err)
	}
	if err := fillMissedUnsubscribeLinks(conn); err != nil {
		return nil, fmt.Errorf("补填退订链接失败: %w", err)
	}
	return conn, nil
}

func migrateContactScores(conn *sql.DB) error {
	for _, stmt := range []string{
		`ALTER TABLE contacts ADD COLUMN fit_score INTEGER DEFAULT 0`,
		`ALTER TABLE contacts ADD COLUMN worth_score INTEGER DEFAULT 0`,
		`ALTER TABLE contacts ADD COLUMN ai_summary TEXT`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			if !isDuplicateColumn(err) {
				return err
			}
		}
	}
	return nil
}

func migrateRecipientPersonalized(conn *sql.DB) error {
	for _, stmt := range []string{
		`ALTER TABLE recipients ADD COLUMN website TEXT`,
		`ALTER TABLE recipients ADD COLUMN html_body TEXT`,
		`ALTER TABLE recipients ADD COLUMN gen_status TEXT DEFAULT ''`,
		`ALTER TABLE recipients ADD COLUMN subject TEXT`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			if !isDuplicateColumn(err) {
				return err
			}
		}
	}
	return nil
}

func migrateCampaigns(conn *sql.DB) error {
	if _, err := conn.Exec(`ALTER TABLE campaigns ADD COLUMN auto_followup BOOLEAN DEFAULT 0`); err != nil {
		if !isDuplicateColumn(err) {
			return err
		}
	}
	if _, err := conn.Exec(`ALTER TABLE campaigns ADD COLUMN source TEXT DEFAULT 'manual'`); err != nil {
		if !isDuplicateColumn(err) {
			return err
		}
	}
	if _, err := conn.Exec(`ALTER TABLE campaigns ADD COLUMN scheduled_at DATETIME`); err != nil {
		if !isDuplicateColumn(err) {
			return err
		}
	}
	_, err := conn.Exec(`UPDATE campaigns SET source = 'ai_outreach' WHERE name LIKE 'AI 开发 -%' AND (source IS NULL OR source = 'manual')`)
	return err
}

func migrateSTO(conn *sql.DB) error {
	for _, stmt := range []string{
		`ALTER TABLE campaigns ADD COLUMN schedule_mode TEXT DEFAULT 'uniform'`,
		`ALTER TABLE campaigns ADD COLUMN sto_start_at DATETIME`,
		`ALTER TABLE recipients ADD COLUMN scheduled_at DATETIME`,
		`ALTER TABLE contacts ADD COLUMN sto_hour INTEGER`,
		`ALTER TABLE contacts ADD COLUMN sto_computed_at DATETIME`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			if !isDuplicateColumn(err) {
				return err
			}
		}
	}
	_, err := conn.Exec(`CREATE INDEX IF NOT EXISTS idx_recipients_scheduled ON recipients(scheduled_at)`)
	return err
}

func migrateCustomers(conn *sql.DB) error {
	for _, stmt := range []string{
		`ALTER TABLE customers ADD COLUMN phone TEXT`,
		`ALTER TABLE customers ADD COLUMN state TEXT`,
		`ALTER TABLE customers ADD COLUMN country TEXT`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			if !isDuplicateColumn(err) {
				return err
			}
		}
	}
	return nil
}

func migrateAccountsContacts(conn *sql.DB) error {
	var contactCount int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM contacts`).Scan(&contactCount); err != nil {
		return err
	}
	if contactCount > 0 {
		return nil
	}

	var customerCount int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM customers`).Scan(&customerCount); err != nil {
		return err
	}
	if customerCount == 0 {
		return nil
	}

	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`
		SELECT email, store_name, website, phone, manager_name, address, state, zip_code, country, score, created_at, updated_at
		FROM customers ORDER BY id
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var email, storeName, website, phone, managerName, address, state, zipCode, country sql.NullString
		var score int
		var createdAt, updatedAt string
		if err := rows.Scan(&email, &storeName, &website, &phone, &managerName, &address, &state, &zipCode, &country, &score, &createdAt, &updatedAt); err != nil {
			return err
		}

		displayName := strings.TrimSpace(storeName.String)
		if displayName == "" {
			local := email.String
			if at := strings.Index(local, "@"); at > 0 {
				displayName = local[:at]
			} else {
				displayName = "未命名店铺"
			}
		}

		domain := services.StoreDomain(website.String)
		matchStatus := "orphan"
		if domain != "" {
			matchStatus = "complete"
			var existingDomain int
			_ = tx.QueryRow(`SELECT COUNT(*) FROM accounts WHERE domain = ?`, domain).Scan(&existingDomain)
			if existingDomain > 0 {
				domain = ""
				if matchStatus == "complete" {
					matchStatus = "partial"
				}
			}
		} else if strings.TrimSpace(storeName.String) != "" || strings.TrimSpace(phone.String) != "" {
			matchStatus = "partial"
		}

		accPhone := strings.TrimSpace(phone.String)
		res, err := tx.Exec(`
			INSERT INTO accounts (display_name, website, domain, phone, address, state, zip_code, country, match_status, created_at, updated_at)
			VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?)
		`, displayName, website.String, domain, accPhone, address.String, state.String, zipCode.String, country.String, matchStatus, createdAt, updatedAt)
		if err != nil {
			return err
		}
		accountID, err := res.LastInsertId()
		if err != nil {
			return err
		}

		_, err = tx.Exec(`
			INSERT INTO contacts (account_id, email, manager_name, phone, score, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, accountID, email.String, managerName.String, phone.String, score, createdAt, updatedAt)
		if err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

func isDuplicateColumn(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "duplicate column") || strings.Contains(msg, "already exists")
}

// migrateRecipientLastError 增加收件人投递失败原因，配合 failed 状态使用。
func migrateRecipientLastError(conn *sql.DB) error {
	if _, err := conn.Exec(`ALTER TABLE recipients ADD COLUMN last_error TEXT`); err != nil {
		if !isDuplicateColumn(err) {
			return err
		}
	}
	return nil
}

// renameColumn 把旧列名改成新列名；表不存在或已经改过就什么都不做。
func renameColumn(conn *sql.DB, table, from, to string) error {
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, from).Scan(&n); err != nil || n == 0 {
		return err
	}
	_, err := conn.Exec(`ALTER TABLE ` + table + ` RENAME COLUMN ` + from + ` TO ` + to)
	return err
}
