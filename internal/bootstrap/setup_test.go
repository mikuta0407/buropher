// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package bootstrap

import (
	"context"
	"strings"
	"testing"

	"github.com/mikuta0407/buropher/internal/db"
	"github.com/mikuta0407/buropher/internal/db/dbtest"
)

func countRows(t *testing.T, d *db.DB, want map[string]int) {
	t.Helper()
	for q, w := range want {
		var n int
		if err := d.Get(context.Background(), &n, `SELECT COUNT(*) FROM `+q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if n != w {
			t.Errorf("%s = %d, want %d", q, n, w)
		}
	}
}

func TestInitSetup(t *testing.T) {
	b := []byte(`{
		"settings": {"login_required": "1", "default_projects_modules": ["issue_tracking", "wiki"]},
		"statuses": [{"name": "Open"}, {"name": "Waiting"}, {"name": "Done", "closed": true}],
		"trackers": [{"name": "Task", "default_status": "Waiting", "roadmap": true}, {"name": "Bug"}],
		"issue_custom_fields": [{"name": "Reference", "format": "text", "filter": true}, {"name": "Checked", "format": "bool"}],
		"roles": [{"name": "Guest", "issues_visibility": "all", "permissions": ["view_issues", "add_issues"]}]
	}`)
	dbtest.ForEachDialect(t, func(t *testing.T, d *db.DB) {
		s, err := ParseSetup(b)
		if err != nil {
			t.Fatal(err)
		}
		if err := Init(context.Background(), d, Options{Language: "ja", AdminPassword: "secret123", Setup: s}); err != nil {
			t.Fatal(err)
		}
		// 4 ロール × 2 トラッカー ×（3×2 の遷移 + 新規作成時の 3）
		countRows(t, d, map[string]int{
			"issue_statuses": 3, "trackers": 2, "roles": 6, "workflow_transitions": 4 * 2 * 9,
			"custom_fields WHERE is_for_all": 2, "custom_fields_trackers": 2 * 2, "issue_priorities": 5,
			"issue_statuses WHERE name = 'Done' AND is_closed AND position = 3":                                           1,
			"trackers t JOIN issue_statuses s ON s.id = t.default_status_id WHERE t.name = 'Task' AND s.name = 'Waiting'": 1,
			"settings WHERE name = 'login_required'":                                                                      1,
			"role_permissions p JOIN roles r ON r.id = p.role_id WHERE r.name = 'Guest'":                                  2,
		})
	})
}

func TestInitSetupRolesOnly(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, d *db.DB) {
		s, err := ParseSetup([]byte(`{"roles":[{"name":"Bot","permissions":["view_issues"]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := Init(context.Background(), d, Options{AdminPassword: "secret123", Setup: s}); err != nil {
			t.Fatal(err)
		}
		// 既定のワークフローはそのまま
		countRows(t, d, map[string]int{
			"trackers": 3, "workflow_transitions": 144 + 3*36,
			"workflow_transitions WHERE old_status_id IS NULL": 3 * 6,
		})
	})
}

func TestSetupErrors(t *testing.T) {
	for in, want := range map[string]string{
		`{"status":[]}`: "unknown field",
		`{} {}`:         "unexpected data",
		`{"statuses":[{"name":"a"},{"name":"a"}]}`:            "duplicate",
		`{"roles":[{"name":"a","permissions":["nope"]}]}`:     "unknown permission",
		`{"roles":[{"name":"a","issues_visibility":"none"}]}`: "issues_visibility",
		`{"issue_custom_fields":[{"name":"a","format":"x"}]}`: "unsupported format",
		`{"settings":{"nope":"1"}}`:                           "unknown setting",
	} {
		if _, err := ParseSetup([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
	// 途中で失敗したら何も残さない
	dbtest.ForEachDialect(t, func(t *testing.T, d *db.DB) {
		s, err := ParseSetup([]byte(`{"trackers":[{"name":"a","default_status":"nope"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := Init(context.Background(), d, Options{AdminPassword: "secret123", Setup: s}); err == nil || !strings.Contains(err.Error(), "nope") {
			t.Errorf("err = %v", err)
		}
		countRows(t, d, map[string]int{"principals": 0})
	})
}
