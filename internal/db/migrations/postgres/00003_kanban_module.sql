-- +goose Up

-- ボード（カンバン）のモジュール kanban を project_modules.name に足す（buropher の拡張）。
ALTER TABLE project_modules DROP CONSTRAINT project_modules_name_check;
ALTER TABLE project_modules ADD CONSTRAINT project_modules_name_check CHECK (name IN ('issue_tracking', 'time_tracking', 'news', 'documents', 'files', 'wiki', 'repository', 'boards', 'calendar', 'gantt', 'kanban'));

-- +goose Down
DELETE FROM project_modules WHERE name = 'kanban';
ALTER TABLE project_modules DROP CONSTRAINT project_modules_name_check;
ALTER TABLE project_modules ADD CONSTRAINT project_modules_name_check CHECK (name IN ('issue_tracking', 'time_tracking', 'news', 'documents', 'files', 'wiki', 'repository', 'boards', 'calendar', 'gantt'));
