-- 来自历史提交 afe900ac 的 NavigationStore 建表结构；已有项目归档，仍使用 schema 1。
PRAGMA journal_mode=WAL;
PRAGMA foreign_keys=ON;
CREATE TABLE IF NOT EXISTS metadata (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS projects (id TEXT PRIMARY KEY, project_key TEXT NOT NULL UNIQUE, name TEXT NOT NULL, created_at TEXT NOT NULL, archived_at TEXT);
CREATE TABLE IF NOT EXISTS tasks (id TEXT PRIMARY KEY, task_key TEXT NOT NULL UNIQUE, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, name TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS archived_tasks (id TEXT PRIMARY KEY, task_key TEXT NOT NULL UNIQUE, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, name TEXT NOT NULL, created_at TEXT NOT NULL, archived_at TEXT NOT NULL, archived_by_project INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS tasks_project_idx ON tasks(project_id, created_at, id);
CREATE INDEX IF NOT EXISTS archived_tasks_created_idx ON archived_tasks(archived_at DESC, id);
INSERT INTO metadata(key,value) VALUES('schema_version','1') ON CONFLICT(key) DO UPDATE SET value=excluded.value;
