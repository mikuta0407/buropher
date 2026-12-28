// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/mikuta0407/buropher/internal/db"
)

type workspaceResult struct {
	ID     int
	Panel  string
	Card   string
	Gone   bool
	Errors []string
}

func workspaceCall(t *testing.T, cl *http.Client, method, u, token string, v url.Values) (int, workspaceResult) {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), method, u, strings.NewReader(v.Encode()))
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	if v != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-CSRF-Token", token)
	}
	res, err := cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var r workspaceResult
	_ = json.Unmarshal(b, &r)
	return res.StatusCode, r
}

var workspaceLockRe = regexp.MustCompile(`data-lock="(\d+)"`)

func (r workspaceResult) lock(t *testing.T) string {
	t.Helper()
	m := workspaceLockRe.FindStringSubmatch(r.Panel)
	if m == nil {
		t.Fatalf("no lock version: %+v", r)
	}
	return m[1]
}

func issueDescription(t *testing.T, d *db.DB, id int) (s string) {
	t.Helper()
	if err := d.Get(context.Background(), &s, `SELECT description FROM issues WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	return
}

func TestWorkspaceBoard(t *testing.T) {
	ts, d := newFixtureServer(t)
	js := login(t, ts, "jsmith", "jsmith")
	ws := ts.URL + "/projects/ecookbook/workspace"
	// モジュール kanban が無くても使える
	res, body := get(t, js, ws)
	if res.StatusCode != 200 || !strings.Contains(body, `data-id="1" data-status="1"`) || !strings.Contains(body, `class="ws-new"`) || strings.Contains(body, "application.css") {
		t.Fatalf("board: %d", res.StatusCode)
	}
	if _, body := get(t, js, ws+"?tracker=2"); strings.Contains(body, `class="kanban-card tracker-1`) || !strings.Contains(body, `data-id="2"`) {
		t.Error("tracker filter")
	}
	if _, body := get(t, js, ws+"?assignee=none&milestone=2"); strings.Contains(body, `data-id="2"`) {
		t.Error("assignee and milestone filters")
	}
	if res, _ := get(t, js, ws+"?tracker=x&milestone=99999"); res.StatusCode != 200 {
		t.Errorf("unknown filter values: %d", res.StatusCode)
	}

	// 見えないプロジェクト
	anon := newClient(t)
	if res, body := get(t, anon, ts.URL+"/projects/onlinestore/workspace"); strings.Contains(body, "ws-shell") {
		t.Errorf("anonymous opened a private project: %d", res.StatusCode)
	}
	if _, body := get(t, anon, ws); strings.Contains(body, ">OnlineStore<") || strings.Contains(body, "ws-home") {
		t.Error("anonymous sees a private project or the preference")
	}

	// ホームの代わりに開く設定。初期値は今までどおり
	if _, body := get(t, js, ts.URL+"/"); strings.Contains(body, "ws-shell") || strings.Contains(body, `class="workspace"`) {
		t.Error("the home page changed without the preference")
	}
	token := kanbanTokenRe.FindStringSubmatch(body)[1]
	post := func(on string) {
		res, err := js.PostForm(ts.URL+"/workspace/default", url.Values{"on": {on}, "authenticity_token": {token}})
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
	}
	post("1")
	if res, _ := get(t, js, ts.URL+"/"); res.StatusCode != 302 || !strings.HasSuffix(res.Header.Get("Location"), "/workspace") {
		t.Errorf("home does not open the workspace: %d", res.StatusCode)
	}
	if res, _ := get(t, js, ts.URL+"/workspace"); !strings.HasSuffix(res.Header.Get("Location"), "/projects/ecookbook/workspace") {
		t.Errorf("last project: %s", res.Header.Get("Location"))
	}
	if _, body := get(t, js, ws); !strings.Contains(body, `id="ws-home" checked`) {
		t.Error("the preference is not checked")
	}
	if _, body := get(t, js, ts.URL+"/projects"); !strings.Contains(body, `href="/workspace"`) {
		t.Error("no link to the workspace in the top menu")
	}
	post("0")
	if res, _ := get(t, js, ts.URL+"/"); res.StatusCode != 200 {
		t.Error("home still opens the workspace")
	}
	var extra string
	if err := d.Get(context.Background(), &extra, `SELECT extra FROM user_preferences WHERE user_id = 2`); err != nil || !strings.Contains(extra, "workspace_project") {
		t.Errorf("extra = %s %v", extra, err)
	}
}

func TestWorkspaceAll(t *testing.T) {
	ts, d := newFixtureServer(t)
	ctx := context.Background()
	js := login(t, ts, "jsmith", "jsmith")
	all := ts.URL + "/workspace/all"
	count := func(cl *http.Client, key string) (n int) {
		t.Helper()
		_, body := get(t, cl, ts.URL+"/workspace/counts")
		m := map[string]int{}
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			t.Fatal(err)
		}
		n, ok := m[key]
		if !ok {
			return -1
		}
		return n
	}

	// 初めて開いたときは横断ボード
	if res, _ := get(t, js, ts.URL+"/workspace"); !strings.HasSuffix(res.Header.Get("Location"), "/workspace/all") {
		t.Errorf("first visit: %s", res.Header.Get("Location"))
	}
	res, body := get(t, js, all)
	if res.StatusCode != 200 || !strings.Contains(body, `data-id="1" data-status="1"`) || !strings.Contains(body, `data-id="4"`) {
		t.Fatalf("board: %d", res.StatusCode)
	}
	if !strings.Contains(body, `<div class="kanban-card-project">OnlineStore</div>`) || !strings.Contains(body, `<option value="/projects/ecookbook/workspace">`) {
		t.Error("project names or targets for a new issue")
	}
	if !strings.Contains(body, `class="current" aria-current="page" href="/workspace/all"`) {
		t.Error("the sidebar does not mark the board of all projects")
	}
	if _, body := get(t, js, all+"?assignee=none&tracker=1&milestone=2"); strings.Contains(body, `data-id="2"`) || strings.Contains(body, `data-id="4"`) {
		t.Error("filters")
	}
	get(t, js, ts.URL+"/projects/ecookbook/workspace")
	get(t, js, all)
	if res, _ := get(t, js, ts.URL+"/workspace"); !strings.HasSuffix(res.Header.Get("Location"), "/workspace/all") {
		t.Error("the board of all projects is not remembered")
	}

	// 見えないプロジェクトは、カードにも件数にも出ない
	anon := newClient(t)
	if _, body := get(t, anon, all); strings.Contains(body, "OnlineStore") || strings.Contains(body, `data-id="4"`) {
		t.Error("anonymous sees a private project")
	}
	if n := count(anon, "2"); n != -1 {
		t.Errorf("anonymous got the count of a private project: %d", n)
	}

	// 件数は、ボードに出る未完了のチケットの数（子プロジェクトを含む）と同じで、変えると変わる
	var want int
	if err := d.Get(ctx, &want, `SELECT COUNT(*) FROM issues JOIN issue_statuses s ON s.id = status_id WHERE project_id = 2 AND NOT s.is_closed`); err != nil {
		t.Fatal(err)
	}
	if n := count(js, "2"); n != want {
		t.Errorf("count: %d, want %d", n, want)
	}
	before, total := count(js, "1"), count(js, "all")
	token := kanbanTokenRe.FindStringSubmatch(body)[1]
	code, r := workspaceCall(t, js, "POST", ts.URL+"/projects/ecookbook/workspace", token, url.Values{"subject": {"from all"}, "status_id": {"1"}, "board": {"0"}})
	if code != 201 || !strings.Contains(r.Card, `<div class="kanban-card-project">eCookbook</div>`) {
		t.Fatalf("create: %d %+v", code, r)
	}
	if a, b := count(js, "1"), count(js, "all"); a != before+1 || b != total+1 {
		t.Errorf("counts after adding: %d %d, were %d %d", a, b, before, total)
	}

	// 終了したプロジェクトのチケットは横断ボードに出さない
	if _, err := d.Exec(ctx, `UPDATE projects SET status = 5 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, js, all); strings.Contains(body, `data-id="4"`) || !strings.Contains(body, `<li class="closed" data-name="OnlineStore">`) {
		t.Error("closed project")
	}
}

func TestWorkspaceViews(t *testing.T) {
	ts, d := newFixtureServer(t)
	ctx := context.Background()
	js, anon := login(t, ts, "jsmith", "jsmith"), newClient(t)
	all, one := ts.URL+"/workspace/all", ts.URL+"/projects/ecookbook/workspace"
	page := func(cl *http.Client, u string, want ...string) string {
		t.Helper()
		res, body := get(t, cl, u)
		if res.StatusCode != 200 || !strings.Contains(body, `id="ws-view"`) && !strings.Contains(body, `class="ws-view`) {
			t.Fatalf("%s: %d", u, res.StatusCode)
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: no %q", u, w)
			}
		}
		return body
	}
	row := func(id string) string { return ` data-id="` + id + `">` }

	// 一覧: 初期値は未完了。絞り込みと並べ替え
	if b := page(js, all+"/list", row("1"), row("4"), "OnlineStore", `aria-sort="descending"`); strings.Contains(b, row("8")) {
		t.Error("the list shows closed issues by default")
	}
	if b := page(js, one+"/list?status=closed", row("8")); strings.Contains(b, row("1")) || strings.Contains(b, row("4")) {
		t.Error("closed issues of the project")
	}
	if b := page(js, one+"/list?q=recipe&status=all", row("1"), `value="recipe"`); strings.Contains(b, row("2")) {
		t.Error("narrowing by subject")
	}
	if b := page(js, one+"/list?order=id:asc"); strings.Index(b, row("1")) > strings.Index(b, row("7")) {
		t.Error("ascending order")
	}
	if b := page(js, one+"/list?order=id:desc"); strings.Index(b, row("1")) < strings.Index(b, row("7")) {
		t.Error("descending order")
	}
	page(js, one+"/list?order=x:y&status=x&milestone=99999&page=99")
	// 終了したマイルストーンでも絞れる
	if b := page(js, one+"/list?status=all&milestone=1", `<option value="1" selected>`); strings.Contains(b, row("1")) {
		t.Error("closed milestone")
	}

	// マイルストーンの件数は、同じ条件の一覧と同じ
	var total, closed int
	if err := d.Get(ctx, &total, `SELECT COUNT(*) FROM issues WHERE fixed_version_id = 2`); err != nil {
		t.Fatal(err)
	}
	if err := d.Get(ctx, &closed, `SELECT COUNT(*) FROM issues JOIN issue_statuses s ON s.id = status_id WHERE fixed_version_id = 2 AND s.is_closed`); err != nil {
		t.Fatal(err)
	}
	page(js, one+"/milestones", fmt.Sprintf(`milestone=2">%d / %d</a>`, closed, total), row("2"), `href="/projects/ecookbook/versions/new"`)
	page(js, all+"/milestones", "OnlineStore")

	page(js, all+"/overview", row("1"), "/workspace/all/list?status=1")
	page(js, one+"/overview", row("1"))

	// 文書: Wiki の木と本文。リンクは変えず、画面の側で文書へ移る
	page(js, one+"/docs", "CookBook documentation", `href="/projects/ecookbook/workspace/docs/Another_page"`, `class="current" aria-current="page"`)
	page(js, one+"/docs/Another_page", "/projects/ecookbook/wiki/Another_page/edit")
	if res, _ := get(t, js, one+"/docs/No_such_page"); res.StatusCode != 404 {
		t.Errorf("missing document: %d", res.StatusCode)
	}

	// 検索: 番号はチケットを開く。子プロジェクトも探す
	page(js, all+"/search?q=recipe", "/issues/1", `class="highlight`)
	page(js, one+"/search")
	if res, _ := get(t, js, one+"/search?q=%231"); !strings.HasSuffix(res.Header.Get("Location"), "/projects/ecookbook/workspace?issue=1") {
		t.Errorf("number: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// 見えないものは、どの画面にも出ない
	for _, v := range []string{"/list?status=all", "/milestones", "/overview", "/search?q=project"} {
		if b := page(anon, all+v); strings.Contains(b, "OnlineStore") && v != "/milestones" || strings.Contains(b, row("4")) || strings.Contains(b, `href="/issues/4"`) {
			t.Errorf("%s: anonymous sees a private project", v)
		}
	}
	if res, _ := get(t, anon, all+"/search?q=4"); res.StatusCode != 200 {
		t.Errorf("number of an invisible issue: %d", res.StatusCode)
	}
	for _, v := range []string{"/list", "/milestones", "/overview", "/search", "/docs"} {
		if _, b := get(t, anon, ts.URL+"/projects/onlinestore/workspace"+v); strings.Contains(b, "ws-shell") {
			t.Errorf("%s: anonymous opened a private project", v)
		}
	}
	if _, err := d.Exec(ctx, `DELETE FROM role_permissions WHERE permission = 'view_wiki_pages'`); err != nil {
		t.Fatal(err)
	}
	if res, _ := get(t, js, one+"/docs/Another_page"); res.StatusCode != 302 || !strings.HasSuffix(res.Header.Get("Location"), "/ecookbook/workspace") {
		t.Errorf("documents without the permission: %d", res.StatusCode)
	}
	if b := page(js, one+"/list"); strings.Contains(b, "/workspace/docs") {
		t.Error("the tab of documents without the permission")
	}
}

func TestWorkspaceUpdate(t *testing.T) {
	ts, d := newFixtureServer(t)
	ctx := context.Background()
	const desc = "intro\r\n\r\n## Plan\r\n\r\n- [ ] one\r\n- [x] two\r\n\r\n## Other\r\n\r\nend"
	if _, err := d.Exec(ctx, `UPDATE issues SET description = ? WHERE id = 1`, desc); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `DELETE FROM settings WHERE name = 'text_formatting'`); err != nil {
		t.Fatal(err)
	}
	js := login(t, ts, "jsmith", "jsmith")
	_, body := get(t, js, ts.URL+"/projects/ecookbook/workspace")
	token := kanbanTokenRe.FindStringSubmatch(body)[1]
	u := ts.URL + "/issues/1/workspace"
	put := func(v url.Values) (int, workspaceResult) { t.Helper(); return workspaceCall(t, js, "PUT", u, token, v) }

	code, r := workspaceCall(t, js, "GET", u, "", nil)
	if code != 200 || strings.Count(r.Panel, `class="ws-section"`) != 3 || !strings.Contains(r.Panel, `data-section="1" data-check="1"`) {
		t.Fatalf("panel: %d %s", code, r.Panel)
	}
	if strings.Contains(r.Panel, `data-title="Plan"`) || !strings.Contains(r.Panel, `data-title="Summary"`) {
		t.Error("buttons to add sections")
	}
	first := r.lock(t)

	// チェックは本文の印だけを変え、履歴を残す
	_, j0 := issueStatus(t, d, 1)
	code, r = put(url.Values{"section": {"1"}, "check": {"0"}, "on": {"1"}, "issue[lock_version]": {first}})
	if want := strings.Replace(desc, "[ ] one", "[x] one", 1); code != 200 || issueDescription(t, d, 1) != want {
		t.Fatalf("check: %d %v %q", code, r.Errors, issueDescription(t, d, 1))
	}
	if _, j := issueStatus(t, d, 1); j != j0+1 {
		t.Errorf("journals: %d, was %d", j, j0)
	}
	// 古い版・版なし・無い欄では変わらない
	for _, v := range []url.Values{
		{"section": {"1"}, "check": {"0"}, "on": {"0"}, "issue[lock_version]": {first}},
		{"section": {"1"}, "check": {"0"}, "on": {"0"}},
		{"section": {"9"}, "text": {"x"}, "issue[lock_version]": {r.lock(t)}},
		{"issue[priority_id]": {"6"}, "issue[lock_version]": {first}},
	} {
		if code, r := put(v); code != 409 || len(r.Errors) != 1 {
			t.Errorf("%v: %d %+v", v, code, r)
		}
	}
	// 欄の書き換えと追加
	code, r = put(url.Values{"section": {"2"}, "text": {"## Other\n\nchanged\n"}, "issue[lock_version]": {r.lock(t)}})
	if code != 200 || !strings.HasSuffix(issueDescription(t, d, 1), "two\r\n\r\n## Other\r\n\r\nchanged") {
		t.Fatalf("edit: %d %q", code, issueDescription(t, d, 1))
	}
	code, r = put(url.Values{"section": {"3"}, "text": {"## Summary\n\ndone"}, "issue[lock_version]": {r.lock(t)}})
	if code != 200 || !strings.HasSuffix(issueDescription(t, d, 1), "changed\r\n\r\n## Summary\r\n\r\ndone") {
		t.Fatalf("add: %d %q", code, issueDescription(t, d, 1))
	}
	// 項目
	code, r = put(url.Values{"issue[status_id]": {"2"}, "issue[lock_version]": {r.lock(t)}, "board": {"1"}})
	if code != 200 || !strings.Contains(r.Card, `data-id="1" data-status="2"`) {
		t.Fatalf("status: %d %+v", code, r)
	}
	if code, r := put(url.Values{"issue[subject]": {""}, "issue[lock_version]": {r.lock(t)}}); code != 422 || len(r.Errors) != 1 {
		t.Errorf("empty subject: %d %+v", code, r.Errors)
	}
	if code, r = put(url.Values{"issue[notes]": {"hello **there**"}}); code != 200 || !strings.Contains(r.Panel, "<strong>there</strong>") {
		t.Errorf("comment: %d %v", code, r.Errors)
	}

	// 権限が無い人・CSRF トークンなし
	before := issueDescription(t, d, 1)
	anon := newClient(t)
	_, body = get(t, anon, ts.URL+"/projects/ecookbook/workspace")
	atoken := kanbanTokenRe.FindStringSubmatch(body)[1]
	if code, _ := workspaceCall(t, anon, "PUT", u, atoken, url.Values{"section": {"0"}, "text": {"x"}, "issue[lock_version]": {r.lock(t)}}); code != 403 {
		t.Errorf("anonymous edit: %d", code)
	}
	if code, _ := workspaceCall(t, anon, "GET", ts.URL+"/issues/4/workspace", "", nil); code == 200 {
		t.Error("anonymous opened an invisible issue")
	}
	if code, _ := workspaceCall(t, login(t, ts, "jsmith", "jsmith"), "PUT", u, "", url.Values{"section": {"0"}, "text": {"x"}, "issue[lock_version]": {r.lock(t)}}); code == 200 {
		t.Error("changed without the csrf token")
	}
	if issueDescription(t, d, 1) != before {
		t.Error("the description changed")
	}
}

func TestWorkspaceCreate(t *testing.T) {
	ts, d := newFixtureServer(t)
	js := login(t, ts, "jsmith", "jsmith")
	u := ts.URL + "/projects/ecookbook/workspace"
	_, body := get(t, js, u)
	token := kanbanTokenRe.FindStringSubmatch(body)[1]
	code, r := workspaceCall(t, js, "POST", u, token, url.Values{"subject": {"new one"}, "status_id": {"1"}, "board": {"1"}})
	if code != 201 || r.ID == 0 || !strings.Contains(r.Card, "new one") {
		t.Fatalf("create: %d %+v", code, r)
	}
	var author int
	if err := d.Get(context.Background(), &author, `SELECT author_id FROM issues WHERE id = ?`, r.ID); err != nil || author != 2 {
		t.Errorf("author %d %v", author, err)
	}
	if code, r := workspaceCall(t, js, "POST", u, token, url.Values{"subject": {" "}, "status_id": {"1"}}); code != 422 || len(r.Errors) != 1 {
		t.Errorf("blank subject: %d %+v", code, r)
	}
	// 使えないステータスの列には作らない
	if code, r := workspaceCall(t, js, "POST", u, token, url.Values{"subject": {"x"}, "status_id": {"99"}}); code != 422 || len(r.Errors) != 1 {
		t.Errorf("unusable status: %d %+v", code, r)
	}
	if _, err := d.Exec(context.Background(), `DELETE FROM role_permissions WHERE permission = 'add_issues'`); err != nil {
		t.Fatal(err)
	}
	if code, _ := workspaceCall(t, js, "POST", u, token, url.Values{"subject": {"x"}, "status_id": {"1"}}); code != 403 {
		t.Errorf("without the permission: %d", code)
	}
}
