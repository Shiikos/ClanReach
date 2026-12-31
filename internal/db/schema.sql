CREATE TABLE IF NOT EXISTS campaigns (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL,
    subject     TEXT NOT NULL,
    html_body     TEXT NOT NULL,
    status        TEXT DEFAULT 'draft',
    auto_followup BOOLEAN DEFAULT 0,
    source        TEXT DEFAULT 'manual',
    scheduled_at  DATETIME,
    schedule_mode TEXT DEFAULT 'uniform',
    sto_start_at  DATETIME,
    created_at    DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS recipients (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    campaign_id    INTEGER NOT NULL REFERENCES campaigns(id),
    email          TEXT NOT NULL,
    name           TEXT,
    website        TEXT,
    tracking_token TEXT NOT NULL UNIQUE,
    sent_at        DATETIME,
    first_read_at  DATETIME,
    read_count     INTEGER DEFAULT 0,
    status         TEXT DEFAULT 'pending',
    scheduled_at   DATETIME,
    html_body      TEXT,
    gen_status     TEXT DEFAULT '',
    subject        TEXT
);

CREATE TABLE IF NOT EXISTS read_events (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    recipient_id INTEGER NOT NULL REFERENCES recipients(id),
    ip           TEXT,
    user_agent   TEXT,
    opened_at    DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_recipients_campaign ON recipients(campaign_id);
CREATE INDEX IF NOT EXISTS idx_recipients_token ON recipients(tracking_token);
CREATE INDEX IF NOT EXISTS idx_read_events_recipient ON read_events(recipient_id);
CREATE INDEX IF NOT EXISTS idx_read_events_opened ON read_events(opened_at);
CREATE INDEX IF NOT EXISTS idx_recipients_first_read ON recipients(first_read_at);

CREATE TABLE IF NOT EXISTS app_settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS customers (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    email         TEXT NOT NULL UNIQUE,
    store_name    TEXT,
    website       TEXT,
    phone         TEXT,
    manager_name  TEXT,
    address       TEXT,
    state         TEXT,
    zip_code      TEXT,
    country       TEXT,
    score         INTEGER DEFAULT 50,
    created_at    DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at    DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_customers_email ON customers(email);

CREATE TABLE IF NOT EXISTS accounts (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    display_name  TEXT,
    website       TEXT,
    domain        TEXT UNIQUE,
    phone         TEXT,
    address       TEXT,
    state         TEXT,
    zip_code      TEXT,
    country       TEXT,
    account_key   TEXT,
    match_status  TEXT DEFAULT 'orphan',
    created_at    DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at    DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS contacts (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id    INTEGER NOT NULL REFERENCES accounts(id),
    email         TEXT NOT NULL UNIQUE,
    manager_name  TEXT,
    phone         TEXT,
    score         INTEGER DEFAULT 50,
    fit_score     INTEGER DEFAULT 0,
    worth_score   INTEGER DEFAULT 0,
    ai_summary    TEXT,
    sto_hour      INTEGER,
    sto_computed_at DATETIME,
    created_at    DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at    DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_contacts_email ON contacts(email);
CREATE INDEX IF NOT EXISTS idx_contacts_account ON contacts(account_id);
CREATE INDEX IF NOT EXISTS idx_accounts_domain ON accounts(domain);
CREATE INDEX IF NOT EXISTS idx_accounts_phone ON accounts(phone);
CREATE INDEX IF NOT EXISTS idx_accounts_account_key ON accounts(account_key);

CREATE TABLE IF NOT EXISTS domain_providers (
    domain TEXT PRIMARY KEY,
    provider TEXT NOT NULL,
    last_checked DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS campaign_followups (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    campaign_id    INTEGER NOT NULL REFERENCES campaigns(id),
    delay_days     INTEGER NOT NULL,
    condition      TEXT NOT NULL,
    subject        TEXT NOT NULL,
    html_body      TEXT NOT NULL,
    status         TEXT DEFAULT 'active',
    created_at     DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS followup_logs (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    recipient_id   INTEGER NOT NULL REFERENCES recipients(id),
    followup_id    INTEGER NOT NULL REFERENCES campaign_followups(id),
    sent_at        DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS discovery_jobs (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    country         TEXT NOT NULL,
    region          TEXT NOT NULL,
    max_results     INTEGER DEFAULT 20,
    min_fit_score   INTEGER DEFAULT 7,
    min_worth_score INTEGER DEFAULT 7,
    status          TEXT DEFAULT 'pending',
    found_count     INTEGER DEFAULT 0,
    queued_count    INTEGER DEFAULT 0,
    approved_count  INTEGER DEFAULT 0,
    error_message   TEXT,
    created_at      DATETIME DEFAULT CURRENT_TIMESTAMP,
    finished_at     DATETIME
);

CREATE TABLE IF NOT EXISTS prospect_leads (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    job_id           INTEGER NOT NULL REFERENCES discovery_jobs(id),
    store_name       TEXT,
    website          TEXT,
    domain           TEXT,
    phone            TEXT,
    email            TEXT,
    address          TEXT,
    state            TEXT,
    zip_code         TEXT,
    country          TEXT,
    fit_score        INTEGER DEFAULT 0,
    worth_score      INTEGER DEFAULT 0,
    composite_score  REAL DEFAULT 0,
    ai_summary       TEXT,
    ai_raw_json      TEXT,
    discovery_source TEXT,
    status           TEXT DEFAULT 'analyzing',
    contact_id       INTEGER,
    reviewed_at      DATETIME,
    created_at       DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(job_id, domain)
);

CREATE INDEX IF NOT EXISTS idx_prospect_leads_job ON prospect_leads(job_id);
CREATE INDEX IF NOT EXISTS idx_prospect_leads_status ON prospect_leads(status);
CREATE INDEX IF NOT EXISTS idx_discovery_jobs_status ON discovery_jobs(status);

CREATE TABLE IF NOT EXISTS system_logs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    level       TEXT NOT NULL,
    source      TEXT NOT NULL,
    message     TEXT NOT NULL,
    created_at  DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_system_logs_created ON system_logs(created_at);
