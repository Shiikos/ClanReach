-- +goose Up
-- 找新客户的任务：每次搜索一行，存下结果。重启后查过的不用再花钱查，没查成的能看到原因、能重查。
-- 都是新表，不动 discovery_jobs 和 prospect_leads，退回旧版本也不受影响。
-- step 0 是 Google 地图（kind = places），后面是网页搜索（kind = web）。
-- status：todo 还没查，done 查到了还没存成线索，saved 已存成线索，failed 没查成。
CREATE TABLE IF NOT EXISTS discovery_searches (
    job_id INTEGER NOT NULL REFERENCES discovery_jobs(id) ON DELETE CASCADE,
    step INTEGER NOT NULL,
    kind TEXT NOT NULL,
    query TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'todo',
    provider TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    found TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (job_id, step)
);

-- 线索没评成的原因，给用户看。
CREATE TABLE IF NOT EXISTS prospect_lead_errors (
    lead_id INTEGER PRIMARY KEY REFERENCES prospect_leads(id) ON DELETE CASCADE,
    error TEXT NOT NULL
);
