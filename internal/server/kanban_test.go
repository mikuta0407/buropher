// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/mikuta0407/buropher/internal/db"
)

func enableKanban(t *testing.T, d *db.DB, projectID int) {
	t.Helper()
	if _, err := d.Exec(context.Background(), `INSERT INTO project_modules (project_id, name) VALUES (?, 'kanban')`, projectID); err != nil {
		t.Fatal(err)
	}
}

var kanbanTokenRe = regexp.MustCompile(`<meta name="csrf-token" content="([^"]+)"`)

type kanbanResult struct {
	Card     string
	Notice   string
	Errors   []string
	Message  string
	Statuses []struct {
		ID   int64
		Name string
	}
}

func kanbanCall(t *testing.T, cl *http.Client, method, u, token string, v url.Values) (int, kanbanResult) {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), method, u, strings.NewReader(v.Encode()))
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	if v != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("X-CSRF-Token", token)
	}
	res, err := cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var r kanbanResult
	_ = json.Unmarshal(b, &r)
	return res.StatusCode, r
}

func issueStatus(t *testing.T, d *db.DB, id int) (status, journals int) {
	t.Helper()
	ctx := context.Background()
	if err := d.Get(ctx, &status, `SELECT status_id FROM issues WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := d.Get(ctx, &journals, `SELECT COUNT(*) FROM issue_journals WHERE issue_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	return
}

func TestKanbanShow(t *testing.T) {
	ts, d := newFixtureServer(t)
	board := ts.URL + "/projects/ecookbook/issues/kanban"
	js := login(t, ts, "jsmith", "jsmith")

	// モジュールが無効なら、タブも画面も出ない
	if res, _ := get(t, js, board); res.StatusCode != 403 {
		t.Errorf("module disabled: %d", res.StatusCode)
	}
	if _, body := get(t, js, ts.URL+"/projects/ecookbook"); strings.Contains(body, "/issues/kanban") {
		t.Error("tab is shown though the module is disabled")
	}
	enableKanban(t, d, 1)
	if _, body := get(t, js, ts.URL+"/projects/ecookbook"); !strings.Contains(body, `<a class="kanban" href="/projects/ecookbook/issues/kanban">Board</a>`) {
		t.Error("tab is not shown")
	}
	res, body := get(t, js, board)
	if res.StatusCode != 200 {
		t.Fatalf("board: %d", res.StatusCode)
	}
	// 完了の列も含む。カードは自分のステータスの列にある
	for _, re := range []string{
		`(?s)data-status="1" aria-label="New".*?data-id="1" data-status="1".*?data-status="2" aria-label="Assigned"`,
		`(?s)data-status="5" aria-label="Closed".*?data-id="8" data-status="5"`,
	} {
		if !regexp.MustCompile(re).MatchString(body) {
			t.Errorf("not found: %s", re)
		}
	}
	// フィルタ: 未完了だけなら完了の列は無い
	if _, body := get(t, js, board+"?set_filter=1&f[]=status_id&op[status_id]=o"); strings.Contains(body, `aria-label="Closed"`) || !strings.Contains(body, `aria-label="New"`) {
		t.Error("status filter")
	}
	if _, body := get(t, js, board+"?set_filter=1&f[]=subject&op[subject]=~&v[subject][]=recipe"); !strings.Contains(body, `data-id="1"`) || strings.Contains(body, `data-id="8"`) {
		t.Error("subject filter")
	}
	if res, _ := get(t, js, board+"?query_id=999"); res.StatusCode != 404 {
		t.Errorf("unknown query: %d", res.StatusCode)
	}
	// 見えない非公開チケットは出ない
	if _, err := d.Exec(context.Background(), `UPDATE issues SET is_private = ? WHERE id = 1`, true); err != nil {
		t.Fatal(err)
	}
	if res, body := get(t, newClient(t), board); res.StatusCode != 200 || strings.Contains(body, `data-id="1"`) || strings.Contains(body, `draggable="true"`) {
		t.Errorf("anonymous: %d (private issue or movable card)", res.StatusCode)
	}
}

func TestKanbanMove(t *testing.T) {
	ts, d := newFixtureServer(t)
	enableKanban(t, d, 1)
	js := login(t, ts, "jsmith", "jsmith")
	_, body := get(t, js, ts.URL+"/projects/ecookbook/issues/kanban")
	m := kanbanTokenRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no csrf token")
	}
	token, u := m[1], ts.URL+"/issues/1/kanban"
	_, j0 := issueStatus(t, d, 1)

	code, r := kanbanCall(t, js, "GET", u, "", nil)
	if code != 200 || len(r.Statuses) == 0 {
		t.Fatalf("transitions: %d %+v", code, r)
	}
	for _, s := range r.Statuses {
		if s.ID == 1 {
			t.Error("transitions contain the current status")
		}
	}
	// CSRF トークンなし・違う from・存在しないステータスでは変わらない
	if code, _ := kanbanCall(t, login(t, ts, "jsmith", "jsmith"), "PUT", u, "", url.Values{"from": {"1"}, "status_id": {"2"}}); code == 200 {
		t.Error("moved without the csrf token")
	}
	if code, r := kanbanCall(t, js, "PUT", u, token, url.Values{"from": {"3"}, "status_id": {"2"}}); code != 409 || len(r.Errors) != 1 {
		t.Errorf("stale: %d %+v", code, r)
	}
	if code, r := kanbanCall(t, js, "PUT", u, token, url.Values{"from": {"1"}, "status_id": {"99"}}); code != 422 || len(r.Errors) != 1 {
		t.Errorf("unknown status: %d %+v", code, r)
	}
	if s, j := issueStatus(t, d, 1); s != 1 || j != j0 {
		t.Fatalf("changed: status %d, journals %d", s, j)
	}
	// 移動すると履歴が残る
	code, r = kanbanCall(t, js, "PUT", u, token, url.Values{"from": {"1"}, "status_id": {"2"}, "board": {"1"}})
	if code != 200 || !strings.Contains(r.Card, `data-id="1" data-status="2"`) || r.Notice != "#1 moved to Assigned" {
		t.Fatalf("move: %d %+v", code, r)
	}
	if strings.Contains(r.Card, "kanban-card-project") {
		t.Error("project name on a card of the board's own project")
	}
	if s, j := issueStatus(t, d, 1); s != 2 || j != j0+1 {
		t.Errorf("status %d, journals %d (was %d)", s, j, j0)
	}
	// 許されない遷移
	if _, err := d.Exec(context.Background(), `DELETE FROM workflow_transitions WHERE old_status_id = 2 AND new_status_id = 3`); err != nil {
		t.Fatal(err)
	}
	if code, r := kanbanCall(t, js, "PUT", u, token, url.Values{"from": {"2"}, "status_id": {"3"}}); code != 422 || len(r.Errors) != 1 || !strings.Contains(r.Errors[0], "Resolved") {
		t.Errorf("disallowed transition: %d %+v", code, r)
	}

	// 編集の権限が無い人
	anon := newClient(t)
	_, body = get(t, anon, ts.URL+"/projects/ecookbook/issues/kanban")
	atoken := ""
	if m := kanbanTokenRe.FindStringSubmatch(body); m != nil {
		atoken = m[1]
	}
	if code, r := kanbanCall(t, anon, "GET", u, "", nil); code != 200 || len(r.Statuses) != 0 {
		t.Errorf("anonymous transitions: %d %+v", code, r)
	}
	if code, _ := kanbanCall(t, anon, "PUT", u, atoken, url.Values{"from": {"2"}, "status_id": {"1"}}); code == 200 {
		t.Error("anonymous moved an issue")
	}
	// 見えないチケット
	if code, _ := kanbanCall(t, anon, "GET", ts.URL+"/issues/4/kanban", "", nil); code == 200 {
		t.Error("transitions of an invisible issue")
	}
	if s, _ := issueStatus(t, d, 1); s != 2 {
		t.Errorf("status %d", s)
	}
}
