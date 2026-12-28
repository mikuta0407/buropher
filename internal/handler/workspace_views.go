// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package handler

// ワークスペースの、ボード以外の画面（一覧・マイルストーン・文書・概要・検索）。
// 横に開く詳細はどの画面でも同じで、変えた後は workspace.js が画面の中身を読み直す。

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mikuta0407/buropher/internal/activity"
	"github.com/mikuta0407/buropher/internal/domain"
	"github.com/mikuta0407/buropher/internal/helper"
	"github.com/mikuta0407/buropher/internal/pagination"
	"github.com/mikuta0407/buropher/internal/query"
	"github.com/mikuta0407/buropher/internal/repository"
	"github.com/mikuta0407/buropher/internal/search"
)

const (
	workspacePerPage    = 100 // 一覧の 1 ページの件数
	workspaceShortList  = 10  // 概要の一覧とマイルストーンごとの一覧の件数
	workspaceStaleDays  = 14  // 概要で「動いていない」とみなす日数
	workspaceDueDays    = 7   // 概要で「期日が近い」とみなす日数
	workspaceSearchPage = 20
)

func (a *App) routesWorkspaceViews(r Router, project ActionOption) {
	for _, v := range []struct {
		name string
		h    func(*Req)
	}{{"list", a.WorkspaceList}, {"milestones", a.WorkspaceMilestones}, {"overview", a.WorkspaceOverview}, {"search", a.WorkspaceSearch}} {
		a.Handle(r, http.MethodGet, "/workspace/all/"+v.name, WorkspaceController, v.name, v.h)
		a.Handle(r, http.MethodGet, "/projects/{project_id}/workspace/"+v.name, WorkspaceController, v.name, v.h, project)
	}
	a.Handle(r, http.MethodGet, "/projects/{project_id}/workspace/docs", WorkspaceController, "docs", a.WorkspaceDocs, project)
	a.Handle(r, http.MethodGet, "/projects/{project_id}/workspace/docs/{page_title}", WorkspaceController, "docs", a.WorkspaceDocs, project)
}

// workspaceTab は画面を切り替えるタブ。
type workspaceTab struct {
	Label, URL string
	Current    bool
}

// workspaceBase はワークスペースの画面の URL の共通部分。
func workspaceBase(p *domain.Project) string {
	if p == nil {
		return "/workspace/all"
	}
	return "/projects/" + p.Identifier + "/workspace"
}

// renderWorkspace は外枠（サイドバーとタブ）を付けて画面を出す。original は同じ内容の元の画面。
func (a *App) renderWorkspace(c *Req, name, original string, ps []*domain.Project, data map[string]any) {
	var err error
	if ps == nil {
		if ps, err = a.workspaceProjects(c); err != nil {
			a.internalError(c, "workspace projects", err)
			return
		}
	}
	nav, err := a.newWorkspaceNav(c, ps)
	if err != nil {
		a.internalError(c, "workspace projects", err)
		return
	}
	if err := a.rememberWorkspaceProject(c); err != nil {
		a.internalError(c, "workspace preference", err)
		return
	}
	base := workspaceBase(c.Project)
	nav.Original = original
	nav.SearchURL = base + "/search"
	nav.Question, _ = data["Question"].(string)
	if name != "board" && name != "search" {
		nav.Suffix = "/" + name
	}
	for _, t := range []struct{ name, label string }{
		{"board", "project_module_kanban"}, {"list", "buropher.workspace.label_list"}, {"milestones", "buropher.workspace.label_milestones"},
		{"docs", "buropher.workspace.label_docs"}, {"overview", "label_overview"},
	} {
		if t.name == "docs" && !nav.Wiki {
			continue
		}
		u := base
		if t.name != "board" {
			u += "/" + t.name
		}
		nav.Tabs = append(nav.Tabs, workspaceTab{Label: c.L(t.label), URL: u, Current: t.name == name})
		if t.name == name {
			data["ViewLabel"] = c.L(t.label)
		}
	}
	title := c.L("label_project_all")
	if c.Project != nil {
		title = c.Project.Name
	}
	data["Title"], data["Path"], data["Nav"], data["All"] = title, base, nav, c.Project == nil
	c.Render("workspace/"+name, data, RenderOptions{Layout: "workspace"})
}

// workspaceQueryFailed は kanbanQuery のエラーの応答。
func (a *App) workspaceQueryFailed(c *Req, err error) {
	switch {
	case errors.Is(err, query.ErrNotFound):
		c.Render404("")
	case errors.Is(err, query.ErrUnauthorized):
		c.DenyAccess()
	default:
		a.serverError(c, err)
	}
}

// workspaceQuery は画面の対象のチケット（横断なら、終了したプロジェクトを除く全て）のクエリ。
func (a *App) workspaceQuery(c *Req) (*query.Query, error) {
	q, _, err := a.kanbanQuery(c)
	if err == nil && c.Project == nil {
		q.Filters.Set("project.status", query.Filter{Operator: "=", Values: []string{strconv.Itoa(domain.ProjectStatusActive)}})
	}
	return q, err
}

func setStatusFilter(q *query.Query, operator string, values ...string) {
	if len(values) == 0 {
		values = []string{""}
	}
	q.Filters.Set("status_id", query.Filter{Operator: operator, Values: values})
}

// workspaceRow は一覧の 1 行。
type workspaceRow struct {
	ID                                    int64
	CSS, Tracker, Subject, Status, Prio   string
	Closed                                bool
	Project, Assignee, Version, Due, Date string
}

func (a *App) workspaceRows(l *issueLookup, rows []*query.IssueRow) []*workspaceRow {
	var users, versions []int64
	for _, r := range rows {
		if r.AssignedToID != nil {
			users = append(users, *r.AssignedToID)
		}
		if r.FixedVersionID != nil {
			versions = append(versions, *r.FixedVersionID)
		}
	}
	l.preloadPrincipals(users)
	l.preloadVersions(versions)
	out := make([]*workspaceRow, 0, len(rows))
	for _, r := range rows {
		s := l.status(r.StatusID)
		w := &workspaceRow{ID: r.ID, CSS: l.cssClasses(r), Tracker: l.tracker(r.TrackerID).Name, Subject: r.Subject,
			Status: s.Name, Closed: s.IsClosed, Prio: l.priority(r.PriorityID).Name, Date: l.formatDate(l.userDate(r.UpdatedAt))}
		if p := l.project(r.ProjectID); p != nil {
			w.Project = p.Name
		}
		if u := l.principalPtr(r.AssignedToID); u != nil {
			w.Assignee = l.principalName(u)
		}
		if v := l.version(r.FixedVersionID); v != nil {
			w.Version = v.Name
		}
		if r.DueDate != nil {
			w.Due = l.formatDate(*r.DueDate)
		}
		out = append(out, w)
	}
	return out
}

// ---------------------------------------------------------------- 一覧

// workspaceColumns は一覧の列。sort は並べ替えに使うクエリの列。
var workspaceColumns = []struct {
	key, sort, label string
	desc             bool // 最初に押したときは降順
}{
	{"id", "id", "#", true},
	{"subject", "subject", "field_subject", false},
	{"status", "status", "field_status", false},
	{"priority", "priority", "field_priority", true},
	{"assignee", "assigned_to", "field_assigned_to", false},
	{"milestone", "fixed_version", "buropher.workspace.label_milestone", false},
	{"due", "due_date", "field_due_date", false},
	{"updated", "updated_on", "field_updated_on", true},
}

type workspaceColumn struct {
	Label, URL string
	Aria       string // 今の並び（ascending / descending）
}

// workspaceURL は今の条件の一部を変えた URL。
func workspaceURL(c *Req, view string, change map[string]string) string {
	v := url.Values{}
	for _, k := range []string{"q", "status", "assignee", "tracker", "milestone", "order"} {
		if s := c.Params().String(k); s != "" {
			v.Set(k, s)
		}
	}
	for k, s := range change {
		v.Del(k)
		if s != "" {
			v.Set(k, s)
		}
	}
	u := workspaceBase(c.Project) + "/" + view
	if len(v) > 0 {
		u += "?" + v.Encode()
	}
	return u
}

// workspaceStatusFilter は一覧のステータスの絞り込み。初期値は未完了。
func (a *App) workspaceStatusFilter(c *Req, q *query.Query, l *issueLookup) *workspaceFilter {
	cur := c.Params().String("status")
	f := &workspaceFilter{Name: "status", Label: c.L("field_status"), Default: c.L("label_open_issues_plural")}
	setStatusFilter(q, "o")
	add := func(value, label, op string, vals ...string) {
		sel := cur == value
		if sel {
			setStatusFilter(q, op, vals...)
		}
		f.Options = append(f.Options, workspaceOption{Value: value, Label: label, Selected: sel})
	}
	add("all", c.L("label_all"), "*")
	add("closed", c.L("buropher.workspace.label_closed"), "c")
	l.loadMasters()
	for _, s := range l.statusOrd {
		id := strconv.FormatInt(s.ID, 10)
		add(id, s.Name, "=", id)
	}
	return f
}

// WorkspaceList は一覧（GET .../workspace/list）。
func (a *App) WorkspaceList(c *Req) {
	ctx := c.Ctx()
	q, err := a.workspaceQuery(c)
	if err != nil {
		a.workspaceQueryFailed(c, err)
		return
	}
	l := a.newIssueLookup(c)
	filters, err := a.workspaceFilters(c, q, l, nil)
	if err != nil {
		a.internalError(c, "workspace filters", err)
		return
	}
	filters = append([]*workspaceFilter{a.workspaceStatusFilter(c, q, l)}, filters...)
	text := strings.TrimSpace(c.Params().String("q"))
	if text != "" {
		q.Filters.Set("subject", query.Filter{Operator: "~", Values: []string{text}})
	}

	// 既定は優先度の高い順、同じなら更新の新しい順
	order := query.SortCriteria{{"priority", "desc"}, {"updated_on", "desc"}}
	key, dir, _ := strings.Cut(c.Params().String("order"), ":")
	var cols []workspaceColumn
	for _, col := range workspaceColumns {
		label := col.label
		if label != "#" {
			label = c.L(label)
		}
		w := workspaceColumn{Label: label}
		next := "asc"
		if col.desc {
			next = "desc"
		}
		if col.key == key {
			w.Aria, next = "ascending", "desc"
			if dir == "desc" {
				w.Aria, next = "descending", "asc"
			}
			order = query.SortCriteria{{col.sort, strings.TrimSuffix(w.Aria, "ending")}, {"id", "desc"}}
		}
		if key == "" && col.key == "priority" {
			w.Aria, next = "descending", "asc"
		}
		w.URL = workspaceURL(c, "list", map[string]string{"order": col.key + ":" + next})
		cols = append(cols, w)
	}
	q.SetSortCriteria(order)
	n, err := q.Count(ctx)
	if err != nil {
		a.internalError(c, "workspace list", err)
		return
	}
	pages := pagination.New(int(n), workspacePerPage, c.Params().String("page"))
	rows, err := q.Issues(ctx, query.ListOptions{Limit: workspacePerPage, Offset: pages.Offset()})
	if err != nil {
		a.internalError(c, "workspace list", err)
		return
	}
	data := map[string]any{"Filters": filters, "Filtered": text != "" || workspaceFiltered(filters), "Text": text, "Order": c.Params().String("order"),
		"Columns": cols, "Rows": a.workspaceRows(l, rows), "Pages": pages}
	if l.err != nil {
		a.internalError(c, "workspace list", l.err)
		return
	}
	if p := pages.PreviousPage(); p > 0 {
		data["PrevURL"] = workspaceURL(c, "list", map[string]string{"page": strconv.Itoa(p)})
	}
	if p := pages.NextPage(); p > 0 {
		data["NextURL"] = workspaceURL(c, "list", map[string]string{"page": strconv.Itoa(p)})
	}
	a.renderWorkspace(c, "list", issuesPath(c.Project), nil, data)
}

// ---------------------------------------------------------------- マイルストーン

type workspaceMilestone struct {
	ID                               int64
	Name, Project, Description, Date string
	Status                           string // 進行中でないときの状態
	Overdue                          bool
	Total, Closed, Percent           int64
	Rows                             []*workspaceRow // 未完了のチケット
	More                             int64
	URL, ListURL                     string
}

// workspaceMilestones は画面の対象のマイルストーン。件数も画面の対象のチケットだけを数える。
func (a *App) workspaceMilestones(c *Req, l *issueLookup, withRows bool) (open, done []*workspaceMilestone, none int64, err error) {
	ctx := c.Ctx()
	cond, err := c.Authz().AllowedToCondition(ctx, "view_issues", issueVisOpts(), nil)
	if err != nil {
		return nil, nil, 0, err
	}
	scope := "projects.status = " + strconv.Itoa(domain.ProjectStatusActive)
	if c.Project != nil {
		scope = "(" + repository.SharedVersionsCondition(c.Project) + " OR " + repository.RolledUpVersionsCondition(c.Project) + ")"
	}
	vs, err := repository.VersionsWhere(ctx, a.DB, "("+cond+") AND "+scope)
	if err != nil {
		return nil, nil, 0, err
	}
	repository.SortVersions(vs)
	q, err := a.workspaceQuery(c)
	if err != nil {
		return nil, nil, 0, err
	}
	q.GroupBy = "fixed_version"
	total, err := q.ResultCountByGroup(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	setStatusFilter(q, "o")
	left, err := q.ResultCountByGroup(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	q.GroupBy = ""
	rows := map[int64][]*query.IssueRow{}
	if withRows && len(vs) > 0 {
		q.Filters.Set("fixed_version_id", query.Filter{Operator: "*", Values: []string{""}})
		all, err := q.Issues(ctx, query.ListOptions{Order: []string{"issue_priorities.position DESC", "issues.updated_at DESC"}})
		if err != nil {
			return nil, nil, 0, err
		}
		for _, r := range all {
			if id := *r.FixedVersionID; len(rows[id]) < workspaceShortList {
				rows[id] = append(rows[id], r)
			}
		}
	}
	today := l.userToday()
	for _, v := range vs {
		k := query.GroupKey{Value: strconv.FormatInt(v.ID, 10)}
		m := &workspaceMilestone{ID: v.ID, Name: v.Name, Total: total[k], Closed: total[k] - left[k],
			URL: "/versions/" + k.Value, ListURL: workspaceBase(c.Project) + "/list?status=all&milestone=" + k.Value}
		if v.Description != nil {
			m.Description = *v.Description
		}
		if c.Project == nil || v.ProjectID != c.Project.ID {
			m.Project = v.ProjectName
		}
		if m.Total > 0 {
			m.Percent = m.Closed * 100 / m.Total
		}
		if v.EffectiveDate.Valid {
			m.Date = l.formatDate(v.EffectiveDate.Date.Time)
			m.Overdue = v.Status != "closed" && v.EffectiveDate.Date.Before(today) && m.Closed < m.Total
		}
		if v.Status != "open" {
			m.Status = c.L("version_status_" + v.Status)
		}
		m.Rows = a.workspaceRows(l, rows[v.ID])
		m.More = left[k] - int64(len(m.Rows))
		if v.Status == "closed" {
			done = append(done, m)
		} else {
			open = append(open, m)
		}
	}
	slices.Reverse(done) // 新しいものから
	return open, done, left[query.GroupKey{Null: true}], l.err
}

// WorkspaceMilestones はマイルストーン（GET .../workspace/milestones）。
func (a *App) WorkspaceMilestones(c *Req) {
	open, done, none, err := a.workspaceMilestones(c, a.newIssueLookup(c), true)
	if err != nil {
		a.workspaceQueryFailed(c, err)
		return
	}
	data := map[string]any{"Open": open, "Done": done, "None": none, "NoneURL": workspaceURL(c, "list", map[string]string{"milestone": "none"})}
	original := "/projects"
	if c.Project != nil {
		original = "/projects/" + c.Project.Identifier + "/roadmap"
		if c.AllowedTo(domain.Perm("manage_versions"), c.Project) {
			data["NewURL"] = "/projects/" + c.Project.Identifier + "/versions/new"
		}
	}
	a.renderWorkspace(c, "milestones", original, nil, data)
}

// ---------------------------------------------------------------- 概要

type workspaceBar struct {
	Label, URL string
	Count      int64
	Percent    int64 // 一番多いものを 100 とした長さ
}

func scaleBars(bars []*workspaceBar) []*workspaceBar {
	top := int64(1)
	for _, b := range bars {
		top = max(top, b.Count)
	}
	for _, b := range bars {
		b.Percent = b.Count * 100 / top
	}
	return bars
}

// WorkspaceOverview は概要（GET .../workspace/overview）。
func (a *App) WorkspaceOverview(c *Req) {
	ctx := c.Ctx()
	fail := func(err error) { a.workspaceQueryFailed(c, err) }
	q, err := a.workspaceQuery(c)
	if err != nil {
		fail(err)
		return
	}
	l := a.newIssueLookup(c)
	l.loadMasters()
	list := func(status string) string { return workspaceBase(c.Project) + "/list?status=" + status }

	q.GroupBy = "status"
	counts, err := q.ResultCountByGroup(ctx)
	if err != nil {
		fail(err)
		return
	}
	var statuses, priorities []*workspaceBar
	var open, closed int64
	for _, s := range l.statusOrd {
		id := strconv.FormatInt(s.ID, 10)
		n := counts[query.GroupKey{Value: id}]
		if s.IsClosed {
			closed += n
		} else {
			open += n
		}
		if n > 0 {
			statuses = append(statuses, &workspaceBar{Label: s.Name, Count: n, URL: list(id)})
		}
	}
	setStatusFilter(q, "o")
	q.GroupBy = "priority"
	if counts, err = q.ResultCountByGroup(ctx); err != nil {
		fail(err)
		return
	}
	for _, e := range slices.Backward(l.prioOrd) {
		if n := counts[query.GroupKey{Value: strconv.FormatInt(e.ID, 10)}]; n > 0 {
			priorities = append(priorities, &workspaceBar{Label: e.Name, Count: n})
		}
	}
	q.GroupBy = ""

	issues := func(order, cond string, args ...any) []*query.IssueRow {
		if err != nil {
			return nil
		}
		var rows []*query.IssueRow
		rows, err = q.Issues(ctx, query.ListOptions{Order: []string{order, "issues.id DESC"}, Limit: workspaceShortList, Conditions: cond, ConditionArgs: args})
		return rows
	}
	until := l.userToday().AddDate(0, 0, workspaceDueDays).Format("2006-01-02")
	due := issues("issues.due_date", "issues.due_date <= '"+until+"'")
	limit := a.now().Add(-workspaceStaleDays * 24 * time.Hour)
	stale := slices.DeleteFunc(issues("issues.updated_at", ""), func(r *query.IssueRow) bool { return r.UpdatedAt.After(limit) })
	setStatusFilter(q, "*")
	recent := issues("issues.updated_at DESC", "")
	if err != nil {
		fail(err)
		return
	}
	milestones, _, _, err := a.workspaceMilestones(c, l, false)
	if err != nil {
		fail(err)
		return
	}
	if len(milestones) > 5 {
		milestones = milestones[:5]
	}
	data := map[string]any{"Open": open, "Closed": closed, "Statuses": scaleBars(statuses), "Priorities": scaleBars(priorities), "Milestones": milestones,
		"Due": a.workspaceRows(l, due), "Stale": a.workspaceRows(l, stale), "Recent": a.workspaceRows(l, recent)}
	if l.err != nil {
		fail(l.err)
		return
	}
	original := "/projects"
	if c.Project != nil {
		original = "/projects/" + c.Project.Identifier
	}
	a.renderWorkspace(c, "overview", original, nil, data)
}

// ---------------------------------------------------------------- 文書

// workspaceDoc は文書の木の 1 つ。
type workspaceDoc struct {
	Title    string
	URL      string
	Current  bool
	Children []*workspaceDoc
}

func workspaceDocURL(p *domain.Project, title string) string {
	return workspaceBase(p) + "/docs/" + url.PathEscape(title)
}

// workspaceDocTree は Wiki のページの木。親が無い（循環している）ページは根に出す。
func workspaceDocTree(p *domain.Project, pages []*domain.WikiPage, current int64) []*workspaceDoc {
	children := wikiPagesTree(pages)
	seen := map[int64]bool{}
	var build func(ps []*domain.WikiPage) []*workspaceDoc
	build = func(ps []*domain.WikiPage) (out []*workspaceDoc) {
		for _, x := range ps {
			if seen[x.ID] {
				continue
			}
			seen[x.ID] = true
			out = append(out, &workspaceDoc{Title: x.PrettyTitle(), URL: workspaceDocURL(p, x.Title), Current: x.ID == current, Children: build(children[x.ID])})
		}
		return out
	}
	return append(build(children[0]), build(pages)...)
}

// WorkspaceDocs は文書 = Wiki（GET /projects/:id/workspace/docs と /docs/:title）。
func (a *App) WorkspaceDocs(c *Req) {
	ctx := c.Ctx()
	if !c.AllowedTo(domain.Perm("view_wiki_pages"), c.Project) {
		// 別のプロジェクトの文書から移ってきたときなど
		c.Redirect(workspaceBase(c.Project))
		return
	}
	wiki, err := repository.FindWiki(ctx, a.DB, c.Project.ID)
	if errors.Is(err, repository.ErrNotFound) {
		c.Redirect(workspaceBase(c.Project))
		return
	}
	if err != nil {
		a.wikiError(c, err)
		return
	}
	ws := &wikiState{Wiki: wiki}
	c.setValue(wikiCtxKey{}, ws)
	pages, err := a.loadPagesForIndex(c)
	if err != nil {
		a.wikiError(c, err)
		return
	}
	title := c.Params().String("page_title")
	page, redirected, err := a.findPage(c, wiki, title, true)
	if err != nil {
		a.wikiError(c, err)
		return
	}
	if page != nil && redirected {
		c.Redirect(workspaceDocURL(page.Project, page.Title))
		return
	}
	if page == nil && title != "" {
		c.Render404("")
		return
	}
	original := "/projects/" + c.Project.Identifier + "/wiki"
	data := map[string]any{"CanEdit": c.AllowedTo(domain.Perm("edit_wiki_pages"), c.Project), "WikiURL": original}
	var current int64
	if page != nil {
		ws.Page, current = page, page.ID
		original = wikiPagePath(c.Project, page.Title)
		content, err := a.contentForVersion(c, page, "")
		if err != nil {
			a.wikiError(c, err)
			return
		}
		if content != nil {
			if data["Object"], err = a.wikiTextObject(c, page, content, true); err != nil {
				a.wikiError(c, err)
				return
			}
			data["Content"] = content
			if content.Author != nil && c.AllowedTo(domain.Perm("view_wiki_edits"), c.Project) {
				data["Author"] = content.Author
			}
		}
		if data["Attachments"], err = a.wikiAttachments(c, page); err != nil {
			a.wikiError(c, err)
			return
		}
		data["Page"] = page
		data["Editable"] = data["CanEdit"].(bool) && c.wikiEditable(page)
	}
	data["Docs"] = workspaceDocTree(c.Project, pages, current)
	a.renderWorkspace(c, "docs", original, nil, data)
}

// ---------------------------------------------------------------- 検索

type workspaceHit struct {
	Type          string
	Title, Text   any
	URL           string
	Project, Date string
}

// workspaceSearchIcons は種類ごとのアイコン（無い種類は file）。
var workspaceSearchIcons = map[string]string{"issue": "issue", "issue-closed": "issue-closed", "issue-note": "issue-note", "wiki-page": "wiki-page",
	"project": "project", "document": "document", "news": "news", "message": "message", "reply": "comments", "changeset": "changeset"}

// WorkspaceSearch は検索（GET .../workspace/search?q=）。プロジェクトの中では、子プロジェクトも探す。
func (a *App) WorkspaceSearch(c *Req) {
	ctx := c.Ctx()
	question := strings.TrimSpace(c.Params().String("q"))
	// 番号だけなら、そのチケットを開く
	if m := reQuickJump.FindStringSubmatch(question); m != nil && m[0] == question {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		if row, err := issueRowByID(c, a, id); err == nil && a.newIssueLookup(c).issueVisible(row) {
			c.Redirect(workspaceBase(c.Project) + "?issue=" + m[1])
			return
		}
	}
	types := search.AvailableSearchTypes()
	var projects []int64
	if c.Project != nil {
		ps, err := repository.ProjectSelfAndDescendants(ctx, a.DB, c.Project.ID)
		if err != nil {
			a.serverError(c, err)
			return
		}
		projects = []int64{}
		for _, p := range ps {
			projects = append(projects, p.ID)
		}
		types = slices.DeleteFunc(types, func(t string) bool { return t == "projects" })
	}
	data := map[string]any{"Question": question, "ViewLabel": c.L("label_search")}
	f := search.NewFetcher(a.DB, c.Authz(), c.Loc, question, types, projects, search.Options{AllWords: true, Attachments: "0"})
	if len(f.Tokens()) > 0 {
		n, err := f.ResultCount(ctx)
		if err != nil {
			a.serverError(c, err)
			return
		}
		pages := pagination.New(n, workspaceSearchPage, c.Params().String("page"))
		events, err := f.Results(ctx, pages.Offset(), pages.PerPage)
		if err != nil {
			a.serverError(c, err)
			return
		}
		data["Hits"], data["Count"], data["Searched"] = a.workspaceHits(c, events, f.Tokens()), n, true
		if p := pages.PreviousPage(); p > 0 {
			data["PrevURL"] = workspaceURL(c, "search", map[string]string{"page": strconv.Itoa(p)})
		}
		if p := pages.NextPage(); p > 0 {
			data["NextURL"] = workspaceURL(c, "search", map[string]string{"page": strconv.Itoa(p)})
		}
	}
	original := "/search"
	if c.Project != nil {
		original = "/projects/" + c.Project.Identifier + "/search"
	}
	a.renderWorkspace(c, "search", original+"?"+url.Values{"q": {question}}.Encode(), nil, data)
}

func (a *App) workspaceHits(c *Req, events []*activity.Event, tokens []string) []*workspaceHit {
	l := a.newIssueLookup(c)
	out := make([]*workspaceHit, 0, len(events))
	for _, e := range events {
		icon := workspaceSearchIcons[e.Type]
		if icon == "" {
			icon = "file"
		}
		h := &workspaceHit{Type: icon, Title: helper.HighlightTokens(e.Title, tokens), Text: helper.HighlightTokens(e.Description, tokens), URL: e.URL,
			Date: l.formatDate(l.userDate(e.Datetime))}
		if e.Project != nil && (c.Project == nil || e.Project.ID != c.Project.ID) {
			h.Project = e.Project.Name
		}
		out = append(out, h)
	}
	return out
}
