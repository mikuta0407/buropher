-- +goose Up

-- ボード（カンバン）のモジュール kanban を project_modules.name に足す（buropher の拡張）。
-- SQLite は CHECK を変更できないため、表を作り直す（id はニュースモジュールのウォッチャ参照のため保持）。
CREATE TABLE project_modules_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL CHECK (name IN ('issue_tracking', 'time_tracking', 'news', 'documents', 'files', 'wiki', 'repository', 'boards', 'calendar', 'gantt', 'kanban'))
);
INSERT INTO project_modules_new (id, project_id, name) SELECT id, project_id, name FROM project_modules ORDER BY id;
UPDATE sqlite_sequence SET seq = (SELECT seq FROM sqlite_sequence WHERE name = 'project_modules') WHERE name = 'project_modules_new';
DROP TABLE project_modules;
ALTER TABLE project_modules_new RENAME TO project_modules;
CREATE UNIQUE INDEX project_modules_project_name ON project_modules (project_id, name);

-- +goose Down
DELETE FROM project_modules WHERE name = 'kanban';
CREATE TABLE project_modules_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL CHECK (name IN ('issue_tracking', 'time_tracking', 'news', 'documents', 'files', 'wiki', 'repository', 'boards', 'calendar', 'gantt'))
);
INSERT INTO project_modules_new (id, project_id, name) SELECT id, project_id, name FROM project_modules ORDER BY id;
UPDATE sqlite_sequence SET seq = (SELECT seq FROM sqlite_sequence WHERE name = 'project_modules') WHERE name = 'project_modules_new';
DROP TABLE project_modules;
ALTER TABLE project_modules_new RENAME TO project_modules;
CREATE UNIQUE INDEX project_modules_project_name ON project_modules (project_id, name);
