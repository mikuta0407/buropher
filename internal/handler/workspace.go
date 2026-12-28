// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package handler

// ワークスペース。同じデータを、サイドバー・ボード・横に開く詳細で扱うもう 1 つの画面。Redmine には無い buropher の拡張。
//
// 変更の可否・検証・履歴・通知はチケットの更新と同じ処理（issues.Env）に任せる。ボードの部品（kanban.go）を使うが、
// モジュール kanban の有無は見ない。

import (
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/mikuta0407/buropher/internal/domain"
	"github.com/mikuta0407/buropher/internal/httpx"
	"github.com/mikuta0407/buropher/internal/issues"
	"github.com/mikuta0407/buropher/internal/query"
	"github.com/mikuta0407/buropher/internal/repository"
	"github.com/mikuta0407/buropher/internal/urlroot"
	"github.com/mikuta0407/buropher/internal/view"
	"github.com/mikuta0407/buropher/internal/view/rails"
)

// WorkspaceController はワークスペースのコントローラ。
var WorkspaceController = &Controller{Name: "workspace"}

// 個人設定（user_preferences.extra）のキー。
const (
	prefWorkspaceProject = "workspace_project" // 最後に開いたプロジェクトの id。横断ボードなら workspaceAll
)

// workspaceAll は「すべてのプロジェクト」を表す値。
const workspaceAll = "all"

func (a *App) routesWorkspace(r Router) {
	project := Before(func(c *Req) {
		c.FindProject(c.Params().String("project_id"))
		if !c.halted && !c.AllowedTo(domain.Perm("view_issues"), c.Project) {
			c.DenyAccess()
		}
	})
	a.Handle(r, http.MethodGet, "/workspace", WorkspaceController, "index", a.WorkspaceIndex)
	a.Handle(r, http.MethodGet, "/workspace/all", WorkspaceController, "all", a.WorkspaceBoard)
	a.Handle(r, http.MethodGet, "/workspace/counts", WorkspaceController, "counts", a.WorkspaceCounts)
	a.Handle(r, http.MethodPost, "/workspace/default", WorkspaceController, "default", a.WorkspaceDefault, RequireLogin())
	a.Handle(r, http.MethodGet, "/projects/{project_id}/workspace", WorkspaceController, "board", a.WorkspaceBoard, project)
	a.Handle(r, http.MethodPost, "/projects/{project_id}/workspace", WorkspaceController, "create", a.WorkspaceCreate, project)
	a.routesWorkspaceViews(r, project)
	a.Handle(r, http.MethodGet, "/issues/{id}/workspace", WorkspaceController, "issue", a.WorkspaceIssue, Before(a.findIssue))
	a.Handle(r, http.MethodPut, "/issues/{id}/workspace", WorkspaceController, "update", a.WorkspaceUpdate, Before(a.findIssue))
}

// workspaceProjects は切り替え先のプロジェクト（名前順）。
func (a *App) workspaceProjects(c *Req) ([]*domain.Project, error) {
	cond, err := c.Authz().AllowedToCondition(c.Ctx(), "view_issues", issueVisOpts(), nil)
	if err != nil {
		return nil, err
	}
	ps, err := repository.LoadProjects(c.Ctx(), a.DB, "("+cond+")")
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(ps, func(x, y *domain.Project) int {
		return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	return ps, nil
}

// workspaceProject はサイドバーのプロジェクト 1 つ。
type workspaceProject struct {
	*domain.Project
	Count    int64 // 未完了のチケット（ボードに出るものと同じ範囲）
	Current  bool
	Open     bool // 子を開いて出す
	Children []*workspaceProject
}

// workspaceNav はサイドバーの内容。
type workspaceNav struct {
	All      bool // 横断ボードを開いている
	Count    int64
	Projects []*workspaceProject
	Total    int // プロジェクトの数（多いときだけ、名前で絞る欄を出す）
	Tabs     []workspaceTab
	Suffix   string // プロジェクトを移っても同じ画面を開くための、URL の後ろの部分
	// 検索
	SearchURL, Question string
	// 元の画面へのリンク
	Original       string
	Path           string // プロジェクトの URL。横断ボードなら空
	Wiki, Settings bool
	Home           bool
}

// AllSuffix は「すべてのプロジェクト」の URL の後ろの部分（文書はプロジェクトごとにしか無い）。
func (n *workspaceNav) AllSuffix() string {
	if n.Suffix == "/docs" {
		return ""
	}
	return n.Suffix
}

// newWorkspaceNav はプロジェクトの木と未完了の件数を作る。子プロジェクトのチケットも出す設定なら、親の件数に子の分を含める。
func (a *App) newWorkspaceNav(c *Req, ps []*domain.Project) (*workspaceNav, error) {
	env, err := query.NewEnv(c.Ctx(), a.DB, c.User, a.Settings)
	if err != nil {
		return nil, err
	}
	env.L, env.Now = c.Loc, a.now
	q, err := query.New(c.Ctx(), env, query.KindIssue, nil)
	if err != nil {
		return nil, err
	}
	q.Filters = query.NewFilters()
	q.Filters.Set("status_id", query.Filter{Operator: "o", Values: []string{""}})
	q.GroupBy = "project"
	counts, err := q.ResultCountByGroup(c.Ctx())
	if err != nil {
		return nil, err
	}
	nav := &workspaceNav{All: c.Project == nil, Total: len(ps), Home: c.Pref().WorkspaceHome}
	byID := make(map[int64]*workspaceProject, len(ps))
	for _, p := range ps {
		w := &workspaceProject{Project: p, Count: counts[query.GroupKey{Value: strconv.FormatInt(p.ID, 10)}],
			Current: c.Project != nil && c.Project.ID == p.ID}
		byID[p.ID] = w
		if p.Active() {
			nav.Count += w.Count
		}
	}
	for _, p := range ps {
		w := byID[p.ID]
		if p.ParentID != nil && byID[*p.ParentID] != nil {
			parent := byID[*p.ParentID]
			parent.Children = append(parent.Children, w)
		} else {
			nav.Projects = append(nav.Projects, w)
		}
	}
	rollUp := a.Settings.Bool("display_subprojects_issues")
	var walk func(w *workspaceProject) bool
	walk = func(w *workspaceProject) bool {
		for _, ch := range w.Children {
			if walk(ch) {
				w.Open = true
			}
			if rollUp {
				w.Count += ch.Count
			}
		}
		return w.Open || w.Current
	}
	for _, w := range nav.Projects {
		walk(w)
	}
	if c.Project != nil {
		nav.Path = "/projects/" + c.Project.Identifier
		nav.Wiki = c.AllowedTo(domain.Perm("view_wiki_pages"), c.Project)
		nav.Settings = c.AllowedTo(domain.ControllerAction("projects", "settings"), c.Project)
	}
	return nav, nil
}

// WorkspaceCounts はサイドバーの件数だけを返す（GET /workspace/counts）。チケットを変えた後の表示の更新用。
func (a *App) WorkspaceCounts(c *Req) {
	ps, err := a.workspaceProjects(c)
	if err != nil {
		a.internalError(c, "workspace projects", err)
		return
	}
	nav, err := a.newWorkspaceNav(c, ps)
	if err != nil {
		a.internalError(c, "workspace counts", err)
		return
	}
	out := map[string]int64{workspaceAll: nav.Count}
	var walk func(ws []*workspaceProject)
	walk = func(ws []*workspaceProject) {
		for _, w := range ws {
			out[strconv.FormatInt(w.ID, 10)] = w.Count
			walk(w.Children)
		}
	}
	walk(nav.Projects)
	c.writeKanbanJSON(http.StatusOK, out)
}

// WorkspaceIndex は最後に開いたボードへ移る。まだ無ければ、全てのプロジェクトのボードを開く（GET /workspace）。
func (a *App) WorkspaceIndex(c *Req) {
	ps, err := a.workspaceProjects(c)
	if err != nil {
		a.internalError(c, "workspace projects", err)
		return
	}
	if len(ps) == 0 {
		if !c.User.Logged() {
			a.requireLogin(c)
			return
		}
		c.Redirect("/projects")
		return
	}
	target := "/workspace/all"
	if len(ps) == 1 {
		target = "/projects/" + ps[0].Identifier + "/workspace"
	}
	if c.User.Logged() {
		last, err := repository.UserPrefExtra(c.Ctx(), a.DB, c.User.ID, prefWorkspaceProject)
		if err != nil {
			a.internalError(c, "workspace preference", err)
			return
		}
		for _, p := range ps {
			if rails.ToS(last) == strconv.FormatInt(p.ID, 10) {
				target = "/projects/" + p.Identifier + "/workspace"
			}
		}
	}
	c.Redirect(target)
}

// WorkspaceDefault は「ホームの代わりにこの画面を開く」の設定（POST /workspace/default）。
func (a *App) WorkspaceDefault(c *Req) {
	if err := repository.SetUserPrefExtra(c.Ctx(), a.DB, c.User.ID, repository.PrefWorkspaceHome, c.Params().String("on") == "1"); err != nil {
		a.internalError(c, "workspace preference", err)
		return
	}
	c.RedirectBackOrDefault("/workspace", true)
}

// rememberWorkspaceProject は最後に開いたボードを覚える。
func (a *App) rememberWorkspaceProject(c *Req) error {
	if !c.User.Logged() {
		return nil
	}
	id := workspaceAll
	if c.Project != nil {
		id = strconv.FormatInt(c.Project.ID, 10)
	}
	last, err := repository.UserPrefExtra(c.Ctx(), a.DB, c.User.ID, prefWorkspaceProject)
	if err != nil || rails.ToS(last) == id {
		return err
	}
	return repository.SetUserPrefExtra(c.Ctx(), a.DB, c.User.ID, prefWorkspaceProject, id)
}

// workspaceBlank は新しいチケットの既定値（トラッカーとステータス）。作れないときは nil。
func (a *App) workspaceBlank(c *Req, env *issues.Env) (*issues.Issue, error) {
	ctx := c.Ctx()
	if !c.AllowedTo(domain.Perm("add_issues"), c.Project) {
		return nil, nil
	}
	iss, err := env.NewBlank(ctx)
	if err != nil {
		return nil, err
	}
	if err := env.SetProject(ctx, iss, c.Project, false); err != nil {
		return nil, err
	}
	iss.AuthorID = c.User.ID
	if iss.TrackerID == 0 {
		ts, err := env.AllowedTargetTrackers(ctx, iss, c.User)
		if err != nil || len(ts) == 0 {
			return nil, err
		}
		if err := env.SetTracker(ctx, iss, ts[0]); err != nil {
			return nil, err
		}
	}
	return iss, nil
}

// workspaceOption は絞り込みの選択肢。
type workspaceOption struct {
	Value, Label string
	Selected     bool
}

type workspaceFilter struct {
	Name, Label string
	Default     string // 選んでいないときの表示。空なら「すべて」
	Options     []workspaceOption
}

func workspaceFiltered(fs []*workspaceFilter) bool {
	return slices.ContainsFunc(fs, func(f *workspaceFilter) bool {
		return slices.ContainsFunc(f.Options, func(o workspaceOption) bool { return o.Selected })
	})
}

// workspaceFilters は絞り込みの選択肢を作り、選ばれている値をクエリに入れる。
func (a *App) workspaceFilters(c *Req, q *query.Query, l *issueLookup, blank *issues.Issue) ([]*workspaceFilter, error) {
	ctx := c.Ctx()
	var out []*workspaceFilter
	add := func(param, field, label string, opts []workspaceOption) {
		f := &workspaceFilter{Name: param, Label: label}
		cur := c.Params().String(param)
		for _, o := range opts {
			if o.Selected = o.Value != "" && o.Value == cur; o.Selected {
				if cur == "none" {
					q.Filters.Set(field, query.Filter{Operator: "!*", Values: []string{""}})
				} else {
					q.Filters.Set(field, query.Filter{Operator: "=", Values: []string{cur}})
				}
			}
			f.Options = append(f.Options, o)
		}
		out = append(out, f)
	}
	var assignee []workspaceOption
	if c.User.Logged() {
		assignee = append(assignee, workspaceOption{Value: "me", Label: c.L("buropher.workspace.label_mine")})
	}
	assignee = append(assignee, workspaceOption{Value: "none", Label: c.L("buropher.workspace.label_unassigned")})
	add("assignee", "assigned_to_id", c.L("field_assigned_to"), assignee)

	// 終了したマイルストーンも、選ばれているときは選択肢に出す
	milestones := func(vs []workspaceOption) error {
		cur := c.Params().String("milestone")
		if id, err := strconv.ParseInt(cur, 10, 64); err == nil && !slices.ContainsFunc(vs, func(o workspaceOption) bool { return o.Value == cur }) {
			if v := l.version(&id); v != nil && l.versionVisible(v) {
				vs = append(vs, workspaceOption{Value: cur, Label: v.Name})
			}
		}
		if len(vs) > 0 {
			add("milestone", "fixed_version_id", c.L("buropher.workspace.label_milestone"),
				append([]workspaceOption{{Value: "none", Label: c.L("buropher.workspace.label_no_milestone")}}, vs...))
		}
		return l.err
	}
	trackers, err := a.kanbanTrackers(c)
	if err != nil {
		return nil, err
	}
	if len(trackers) > 1 {
		var opts []workspaceOption
		for _, t := range trackers {
			opts = append(opts, workspaceOption{Value: strconv.FormatInt(t.ID, 10), Label: t.Name})
		}
		add("tracker", "tracker_id", c.L("field_tracker"), opts)
	}
	if c.Project == nil {
		cond, err := c.Authz().AllowedToCondition(ctx, "view_issues", issueVisOpts(), nil)
		if err != nil {
			return nil, err
		}
		vs, err := repository.VersionsWhere(ctx, a.DB, "versions.status = 'open' AND projects.status = "+strconv.Itoa(domain.ProjectStatusActive)+" AND ("+cond+")")
		if err != nil {
			return nil, err
		}
		repository.SortVersions(vs)
		var opts []workspaceOption
		for _, v := range vs {
			opts = append(opts, workspaceOption{Value: strconv.FormatInt(v.ID, 10), Label: v.ProjectName + " - " + v.Name})
		}
		err = milestones(opts)
		return out, err
	}
	if blank == nil {
		if blank, err = l.issuesEnv().NewBlank(ctx); err != nil {
			return nil, err
		}
		if err := l.issuesEnv().SetProject(ctx, blank, c.Project, false); err != nil {
			return nil, err
		}
	}
	versions, err := l.issuesEnv().AssignableVersions(ctx, blank)
	if err != nil {
		return nil, err
	}
	var opts []workspaceOption
	for _, v := range versions {
		opts = append(opts, workspaceOption{Value: strconv.FormatInt(v.ID, 10), Label: v.Name})
	}
	err = milestones(opts)
	return out, err
}

// workspaceAddable は「＋」を出す列と、横断ボードでの追加先のプロジェクト。横断ボードでは、使えるステータスが
// プロジェクトごとに違うため、トラッカーの最初のステータスの列だけに出す。
func (a *App) workspaceAddable(c *Req, env *issues.Env, blank *issues.Issue, ps []*domain.Project) (map[int64]bool, []*domain.Project, error) {
	addable := map[int64]bool{}
	if blank != nil {
		ss, err := env.NewStatusesAllowedTo(c.Ctx(), blank, c.User, false)
		for _, s := range ss {
			addable[s.ID] = true
		}
		return addable, nil, err
	}
	if c.Project != nil {
		return addable, nil, nil
	}
	targets := slices.DeleteFunc(slices.Clone(ps), func(p *domain.Project) bool { return !c.AllowedTo(domain.Perm("add_issues"), p) })
	if len(targets) == 0 {
		return addable, nil, nil
	}
	ts, err := a.kanbanTrackers(c)
	for _, t := range ts {
		addable[t.DefaultStatusID] = true
	}
	return addable, targets, err
}

// WorkspaceBoard はボード（GET /projects/:project_id/workspace）。?issue=<id> なら横に詳細を開いた状態で出す。
// GET /workspace/all なら、見える全てのプロジェクトのチケットを 1 つのボードに出す。
func (a *App) WorkspaceBoard(c *Req) {
	q, err := a.workspaceQuery(c)
	if err != nil {
		a.workspaceQueryFailed(c, err)
		return
	}
	l := a.newIssueLookup(c)
	env := l.issuesEnv()
	var blank *issues.Issue
	if c.Project != nil {
		if blank, err = a.workspaceBlank(c, env); err != nil {
			a.internalError(c, "new issue", err)
			return
		}
	}
	filters, err := a.workspaceFilters(c, q, l, blank)
	if err != nil {
		a.internalError(c, "workspace filters", err)
		return
	}
	cols, err := a.kanbanColumns(c, q, l)
	if err != nil {
		a.internalError(c, "workspace board", err)
		return
	}
	projects, err := a.workspaceProjects(c)
	if err != nil {
		a.internalError(c, "workspace projects", err)
		return
	}
	addable, targets, err := a.workspaceAddable(c, env, blank, projects)
	if err != nil {
		a.internalError(c, "allowed statuses", err)
		return
	}
	board := int64(0)
	if c.Project != nil {
		board = c.Project.ID
	}
	a.renderWorkspace(c, "board", issuesPath(c.Project), projects, map[string]any{
		"BoardID":  board,
		"Targets":  targets,
		"Columns":  cols,
		"Addable":  addable,
		"Filters":  filters,
		"Filtered": workspaceFiltered(filters),
	})
}

// ---------------------------------------------------------------- 詳細

type workspaceSection struct {
	Index       int
	Title       string
	HTML        template.HTML
	Raw         string
	Tasks, Done int
	Checkable   bool // 画面のチェックと本文の "- [ ]" を対応づけられる
}

// workspaceLinkedIssue は関連・子チケットの 1 行。
type workspaceLinkedIssue struct {
	ID      int64
	Label   string
	Subject string
	Status  string
	Closed  bool
}

// workspaceSectionNames は「足す」ボタンを出す決まった欄。画面の言語と違う言語で書かれた見出しも同じ欄とみなす。
var workspaceSectionNames = []struct {
	key   string
	names []string
}{
	{"criteria", []string{"受け入れ条件", "Acceptance criteria"}},
	{"plan", []string{"計画", "実装計画", "Plan", "Implementation plan"}},
	{"summary", []string{"まとめ", "Summary", "Final summary"}},
}

type workspacePanel struct {
	*issueShowView
	F        *issueEditForm
	URL      string
	Sections []*workspaceSection
	Editable bool // 説明を編集できる
	Markdown bool
	Parent   *workspaceLinkedIssue
	Related  []*workspaceLinkedIssue
	Children []*workspaceLinkedIssue
	Done     int // 完了した子チケットの数
	Fields   []workspaceField
	// AssigneeHTML / VersionHTML は選択肢（option 要素）。
	AssigneeHTML, VersionHTML template.HTML
}

type workspaceField struct {
	Label template.HTML
	Value template.HTML
}

func (p *workspacePanel) linked(r *query.IssueRow, label string) *workspaceLinkedIssue {
	s := p.l.status(r.StatusID)
	return &workspaceLinkedIssue{ID: r.ID, Label: label, Subject: r.Subject, Status: s.Name, Closed: s.IsClosed}
}

// Can は項目を編集できるか。
func (p *workspacePanel) Can(attr string) bool { return p.M.SafeAttribute(attr) }

// NewSection は足す欄の番号。
func (p *workspacePanel) NewSection() int { return len(p.Sections) }

// MissingSections は、まだ無い決まった欄の見出し。
func (p *workspacePanel) MissingSections() []string {
	if !p.Markdown {
		return nil
	}
	var out []string
	for _, k := range workspaceSectionNames {
		if !slices.ContainsFunc(p.Sections, func(s *workspaceSection) bool {
			return slices.ContainsFunc(k.names, func(n string) bool { return strings.EqualFold(s.Title, n) })
		}) {
			out = append(out, p.l.L("buropher.workspace.section_"+k.key))
		}
	}
	return out
}

// Project はチケットのプロジェクト。
func (p *workspacePanel) Project() *domain.Project { return p.l.project(p.M.Row.ProjectID) }

// Date は input type=date の値。
func (p *workspacePanel) Date(attr string) string {
	t := p.M.Row.StartDate
	if attr == "due_date" {
		t = p.M.Row.DueDate
	}
	if t == nil {
		return ""
	}
	return t.Format("2006-01-02")
}

// LockVersion は開いたときの版（他の人の変更を上書きしないために送り返す）。
func (p *workspacePanel) LockVersion() int { return p.M.I.LockVersion }

// StatusName / PriorityName などは編集できないときの表示。
func (p *workspacePanel) StatusName() string   { return p.M.Status.Name }
func (p *workspacePanel) PriorityName() string { return p.M.Priority.Name }

// AssigneeName は担当者の名前（いなければ空）。
func (p *workspacePanel) AssigneeName() string {
	if u := p.AssignedTo(); u != nil {
		return p.l.principalName(u)
	}
	return ""
}

// VersionName はマイルストーンの名前。
func (p *workspacePanel) VersionName() string {
	if v := p.l.version(p.M.Row.FixedVersionID); v != nil {
		return v.Name
	}
	return ""
}

// DoneRatio は進捗率。
func (p *workspacePanel) DoneRatio() int { return p.l.doneRatio(p.M.Row) }

// AuthorName は作成者の名前。
func (p *workspacePanel) AuthorName() string { return p.l.principalName(p.Author()) }

// JournalAuthor は注記を書いた人の名前。
func (p *workspacePanel) JournalAuthor(j *journalView) string { return p.l.principalName(j.User) }

// Comments は注記のある履歴。
func (p *workspacePanel) Comments() []*journalView {
	return slices.DeleteFunc(slices.Clone(p.Journals), func(j *journalView) bool { return !j.HasNotes() })
}

// Changes は項目の変更のある履歴。
func (p *workspacePanel) Changes() []*journalView {
	return slices.DeleteFunc(slices.Clone(p.Journals), func(j *journalView) bool { return len(j.VisibleDetails()) == 0 })
}

// newWorkspacePanel は横に開く詳細のデータ。
func (a *App) newWorkspacePanel(c *Req, l *issueLookup) *workspacePanel {
	v := a.newIssueShowView(c, l)
	m := v.M
	id := strconv.FormatInt(m.Row.ID, 10)
	p := &workspacePanel{issueShowView: v, F: a.newIssueEditForm(c, l, v), URL: urlroot.Path("/issues/" + id + "/workspace"),
		Editable: m.SafeAttribute("description"), Markdown: a.Settings.String("text_formatting") == "common_mark"}
	for i, s := range splitDescription(m.Row.Description, p.Markdown) {
		ws := &workspaceSection{Index: i, Title: s.Title, Raw: strings.TrimSpace(s.Text), Tasks: len(s.tasks), Done: s.done}
		if ws.Raw != "" {
			ws.HTML = l.textilizeIssue(m.Row, s.Text)
			ws.Checkable = p.Editable && ws.Tasks > 0 && strings.Count(string(ws.HTML), `"task-list-item-checkbox"`) == ws.Tasks
		}
		p.Sections = append(p.Sections, ws)
	}
	if m.Row.ParentID != nil {
		if r := l.issue(*m.Row.ParentID); l.issueVisible(r) {
			p.Parent = p.linked(r, "")
		}
	}
	for _, d := range m.VisibleDescendants() {
		if d.ParentID == nil || *d.ParentID != m.Row.ID {
			continue
		}
		x := p.linked(d, "")
		if x.Closed {
			p.Done++
		}
		p.Children = append(p.Children, x)
	}
	for _, r := range v.Relations {
		if o := l.issue(otherIssueID(r, m.Row.ID)); o != nil {
			t := myRelationTypes[r.RelationType]
			label := t.name
			if r.IssueFromID != m.Row.ID {
				label = t.symName
			}
			p.Related = append(p.Related, p.linked(o, c.L(label)))
		}
	}
	for _, cv := range m.VisibleCustomFieldValues() {
		if s := v.customFieldValueTag(cv); rails.IsPresent(string(s)) {
			p.Fields = append(p.Fields, workspaceField{Label: customFieldNameTag(cv.CF), Value: s})
		}
	}
	if p.Can("assigned_to_id") {
		p.AssigneeHTML = p.F.AssigneeOptions()
	}
	if p.Can("fixed_version_id") {
		p.VersionHTML = p.F.VersionOptions()
	}
	return p
}

// workspaceRespond は詳細（と、変えたならカード）を JSON で返す。
func (a *App) workspaceRespond(c *Req, status int, extra map[string]any) {
	l := a.newIssueLookup(c)
	p := a.newWorkspacePanel(c, l)
	if l.err != nil {
		a.internalError(c, "workspace issue", l.err)
		return
	}
	render := func(name string, data any) string {
		b, err := a.Views.Render(c.ViewContext(), name, data, view.RenderOptions{Layout: view.NoLayout})
		if err != nil {
			l.fail(err)
		}
		return string(b)
	}
	out := map[string]any{"id": p.M.Row.ID, "title": "#" + strconv.FormatInt(p.M.Row.ID, 10) + " " + p.M.Row.Subject}
	out["panel"] = render("workspace/issue", map[string]any{"P": p, "M": p.M, "F": p.F})
	board, _ := c.Params().IntStrict("board")
	out["card"] = render("kanban/card", a.kanbanCards(c, l, []*query.IssueRow{p.M.Row}, board)[0])
	if l.err != nil {
		a.internalError(c, "render workspace issue", l.err)
		return
	}
	for k, v := range extra {
		out[k] = v
	}
	c.writeKanbanJSON(status, out)
}

// WorkspaceIssue は詳細（GET /issues/:id/workspace）。ブラウザで直接開いたら、詳細を開いたボードへ移る。
func (a *App) WorkspaceIssue(c *Req) {
	if !httpx.IsXHR(c.R) {
		c.Redirect("/projects/" + c.Project.Identifier + "/workspace?issue=" + strconv.FormatInt(c.currentIssue().ID, 10))
		return
	}
	a.workspaceRespond(c, http.StatusOK, nil)
}

// workspaceDescription は section / check の指定から新しい説明を作る。指定が無ければ ok は false。
func (a *App) workspaceDescription(c *Req, iss *issues.Issue) (text string, ok bool, err error) {
	i, has := c.Params().IntStrict("section")
	if !has {
		return "", false, nil
	}
	ss := splitDescription(strPtrValue(iss.Description), a.Settings.String("text_formatting") == "common_mark")
	if n, check := c.Params().IntStrict("check"); check {
		text, err = setDescTask(ss, int(i), int(n), c.Params().String("on") == "1")
	} else {
		text, err = setDescSection(ss, int(i), c.Params().String("text"))
	}
	return text, true, err
}

// WorkspaceUpdate はチケットを変える（PUT /issues/:id/workspace）。
//
// issue[...] はチケットの更新と同じ。説明の欄は section と text、チェックは section と check と on で指定する。
// issue[lock_version] が今の版と違えば、他の人の変更を上書きしないように 409 を返す（コメントだけなら要らない）。
func (a *App) WorkspaceUpdate(c *Req) {
	ctx := c.Ctx()
	env := a.writeIssuesEnv(c, a.DB)
	iss, err := env.Load(ctx, c.currentIssue().ID)
	if err != nil {
		a.internalError(c, "load issue", err)
		return
	}
	stale := func() { c.kanbanError(http.StatusConflict, c.L("buropher.workspace.error_stale")) }
	attrs := issueParamsOf(c.Params().Map("issue"))
	if attrs == nil {
		attrs = issues.Params{}
	}
	if v, ok := attrs["lock_version"]; ok && rails.ToS(v) != strconv.Itoa(iss.LockVersion) {
		stale()
		return
	}
	text, ok, err := a.workspaceDescription(c, iss)
	if err != nil {
		stale()
		return
	}
	if ok {
		if _, locked := attrs["lock_version"]; !locked {
			stale()
			return
		}
		attrs["description"] = text
	}
	for k := range attrs {
		if k == "lock_version" {
			continue
		}
		can, err := env.SafeAttribute(ctx, iss, k, c.User)
		if err != nil {
			a.internalError(c, "safe attribute", err)
			return
		}
		if !can {
			c.kanbanError(http.StatusForbidden, c.L("notice_not_authorized"))
			return
		}
	}
	if _, err := env.InitJournal(ctx, iss, c.User, ""); err != nil {
		a.internalError(c, "init journal", err)
		return
	}
	if err := env.SafeAssign(ctx, iss, attrs, c.User); err != nil {
		a.internalError(c, "safe assign", err)
		return
	}
	saved, res, err := a.saveIssueWithChildRecords(c, &issueEditState{env: env, iss: iss}, nil)
	if errors.Is(err, errStaleIssue) {
		stale()
		return
	}
	if err != nil {
		a.internalError(c, "update issue", err)
		return
	}
	if !saved {
		c.kanbanError(http.StatusUnprocessableEntity, iss.Errors.FullMessages(c.Loc.L)...)
		return
	}
	a.dispatchIssueNotifications(c, res)
	if !a.workspaceReload(c, iss.ID) {
		return
	}
	a.workspaceRespond(c, http.StatusOK, nil)
}

// workspaceReload は表示用のチケットを読み直す。変えた結果もう見えないなら、それだけを返して false。
func (a *App) workspaceReload(c *Req, id int64) bool {
	row, err := issueRowByID(c, a, id)
	if err != nil {
		a.internalError(c, "reload issue", err)
		return false
	}
	c.setLocal(ctxIssue, row)
	if !a.newIssueLookup(c).issueVisible(row) {
		c.writeKanbanJSON(http.StatusOK, map[string]any{"id": id, "gone": true})
		return false
	}
	return true
}

// WorkspaceCreate は題名だけでチケットを作る（POST /projects/:project_id/workspace）。
func (a *App) WorkspaceCreate(c *Req) {
	ctx := c.Ctx()
	env := a.writeIssuesEnv(c, a.DB)
	iss, err := a.workspaceBlank(c, env)
	if err != nil {
		a.internalError(c, "new issue", err)
		return
	}
	if iss == nil {
		c.kanbanError(http.StatusForbidden, c.L("notice_not_authorized"))
		return
	}
	if a.Settings.Bool("default_issue_start_date_to_creation_date") {
		t := a.newIssueLookup(c).userToday()
		iss.SetStartDate(&t)
	}
	if days, ok := a.Settings.DefaultIssueDueDateOffsetInDays(); ok {
		t := a.newIssueLookup(c).userToday().AddDate(0, 0, days)
		iss.SetDueDate(&t)
	}
	if err := env.SafeAssign(ctx, iss, issues.Params{"subject": c.Params().String("subject"), "status_id": c.Params().String("status_id")}, c.User); err != nil {
		a.internalError(c, "safe assign", err)
		return
	}
	// 押した列のステータスで作れないときは、別の列に作らずに断る
	if to, ok := c.Params().IntStrict("status_id"); ok && to != iss.StatusID {
		name := "?"
		if s, err := env.Status(ctx, to); err == nil && s != nil {
			name = s.Name
		}
		c.kanbanError(http.StatusUnprocessableEntity, c.L("buropher.kanban.error_not_allowed", map[string]any{"status": name}))
		return
	}
	saved, res, err := a.saveNewIssue(c, env, iss, nil)
	if err != nil {
		a.internalError(c, "create issue", err)
		return
	}
	if !saved {
		c.kanbanError(http.StatusUnprocessableEntity, iss.Errors.FullMessages(c.Loc.L)...)
		return
	}
	a.dispatchIssueNotifications(c, res)
	if !a.workspaceReload(c, iss.ID) {
		return
	}
	a.workspaceRespond(c, http.StatusCreated, nil)
}
