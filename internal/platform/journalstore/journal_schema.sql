CREATE TABLE IF NOT EXISTS activity (
  id TEXT PRIMARY KEY,
  trace_id TEXT NOT NULL,
  actor TEXT NOT NULL,
  actor_type TEXT,
  agent_role TEXT,
  runner_kind TEXT,
  action_type TEXT NOT NULL,
  target TEXT,
  payload TEXT NOT NULL,
  prompt_tokens INTEGER DEFAULT 0,
  completion_tokens INTEGER DEFAULT 0,
  cost_usd REAL DEFAULT 0.0,
  cache_read_tokens INTEGER,
  cache_creation_tokens INTEGER,
  timestamp DATETIME DEFAULT (datetime('now')),
  prev_hash TEXT,
  row_hash TEXT
);
CREATE INDEX IF NOT EXISTS idx_activity_trace ON activity(trace_id);
CREATE INDEX IF NOT EXISTS idx_activity_time ON activity(timestamp);
CREATE INDEX IF NOT EXISTS idx_activity_actor ON activity(actor);
CREATE INDEX IF NOT EXISTS idx_activity_agent_role ON activity(agent_role);
CREATE INDEX IF NOT EXISTS idx_activity_actor_type ON activity(actor_type);
CREATE INDEX IF NOT EXISTS idx_activity_runner_kind ON activity(runner_kind);
