CREATE TABLE IF NOT EXISTS assessments (
  issue_key TEXT PRIMARY KEY,
  epic_key TEXT NOT NULL,
  verdict TEXT NOT NULL,
  reason TEXT NOT NULL,
  missing TEXT NOT NULL,
  assessed_at TEXT NOT NULL,
  issue_updated TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_assessments_epic ON assessments(epic_key);
CREATE TABLE IF NOT EXISTS epic_summaries (
  epic_key TEXT PRIMARY KEY,
  summary TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS drafts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  epic_key TEXT NOT NULL,
  issue_type_id TEXT NOT NULL,
  summary TEXT NOT NULL,
  description_md TEXT NOT NULL,
  priority TEXT NOT NULL,
  size TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS edits (
  issue_key TEXT PRIMARY KEY,
  proposed TEXT NOT NULL,
  base TEXT NOT NULL,
  base_updated TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  folder TEXT NOT NULL,
  selection TEXT NOT NULL,
  session_id TEXT NOT NULL,
  PRIMARY KEY (folder, selection)
);
CREATE TABLE IF NOT EXISTS kv (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS board_folders (
  board_id INTEGER NOT NULL,
  path TEXT NOT NULL,
  added_at TEXT NOT NULL,
  PRIMARY KEY (board_id, path)
);
CREATE TABLE IF NOT EXISTS chat_folders (
  selection TEXT NOT NULL,
  path TEXT NOT NULL,
  added_at TEXT NOT NULL,
  PRIMARY KEY (selection, path)
);
CREATE TABLE IF NOT EXISTS epic_standups(epic_key TEXT PRIMARY KEY, text TEXT NOT NULL, created_at TEXT NOT NULL);
PRAGMA user_version = 1;
