// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package handler

// ボード（カンバン）。Redmine には無い buropher の拡張。
//
// 列はステータス、カードはチケット。カードを別の列へ動かすとステータスを変える。変更の可否・検証・履歴・通知は
// チケットの更新と同じ処理（issues.Env）に任せる。モジュール kanban を有効にしたプロジェクトだけに出す。

import (
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mikuta0407/buropher/internal/domain"
	"github.com/mikuta0407/buropher/internal/helper"
	"github.com/mikuta0407/buropher/internal/issues"
	"github.com/mikuta0407/buropher/internal/query"
	"github.com/mikuta0407/buropher/internal/repository"
	"github.com/mikuta0407/buropher/internal/urlroot"
	"github.com/mikuta0407/buropher/internal/view"
	"github.com/mikuta0407/buropher/internal/view/rails"
)

// KanbanController はボードのコントローラ。
var KanbanController = &Controller{Name: "kanban", MainMenu: true,
	MenuItem: func(string) string { return "kanban" }}

// kanbanColumnLimit は 1 つの列に出すカードの上限（残りはチケット一覧へのリンクにする）。
const kanbanColumnLimit = 50

func (a *App) routesKanban(r Router) {
	a.Handle(r, http.MethodGet, "/projects/{project_id}/issues/kanban", KanbanController, "show", a.KanbanShow, FindOptionalProject())
	// カードの操作。チケットが見えることは findIssue で、変更の可否は issues.Env で判定する
	// （子プロジェクトのカードも動かせるように、チケットのプロジェクトのモジュールは見ない）
	a.Handle(r, http.MethodGet, "/issues/{id}/kanban", KanbanController, "transitions", a.KanbanTransitions, Before(a.findIssue))
	a.Handle(r, http.MethodPut, "/issues/{id}/kanban", KanbanController, "move", a.KanbanMove, Before(a.findIssue))
}

type kanbanCard struct {
	ID         int64
	StatusID   int64
	CSS        string
	Subject    string
	Path       string
	Tracker    string
	Project    string // ボードのプロジェクトと違うときだけ
	Priority   string // 既定の優先度のときは空
	PriorityNo int    // 並べる位置を決めるための優先度の順番
	Avatar     template.HTML
	Assignee   string
	DueDate    string
	DoneRatio  int
	Movable    bool
	URL        string // 操作の URL
}

type kanbanColumn struct {
	ID      int64
	Name    string
	Closed  bool
	Count   int64
	Cards   []*kanbanCard
	More    int64
	ListURL string
}

// kanbanQuery はボードのクエリを作る。条件の指定が無ければ全てのステータスを対象にする
// （チケット一覧の初期値「未完了」では、完了の列が空になるため）。
func (a *App) kanbanQuery(c *Req) (*query.Query, *query.Env, error) {
	env, err := query.NewEnv(c.Ctx(), a.DB, c.User, a.Settings)
	if err != nil {
		return nil, nil, err
	}
	env.L = c.Loc
	env.Now = a.now
	p := query.ParseParams(requestValues(c))
	q, _, err := query.Retrieve(c.Ctx(), env, query.KindIssue, c.Project, p, nil, query.RetrieveOptions{})
	if err != nil {
		return nil, nil, err
	}
	if !p.SetFilter && strings.TrimSpace(p.QueryID) == "" {
		q.Filters = query.NewFilters()
		q.Filters.Set("status_id", query.Filter{Operator: "*", Values: []string{""}})
	}
	return q, env, nil
}

// kanbanTrackers はボードで使うトラッカー。プロジェクト（子を含む）、横断ボードなら見えるプロジェクトのもの。
func (a *App) kanbanTrackers(c *Req) ([]*domain.Tracker, error) {
	visible := ""
	if c.Project == nil {
		cond, err := c.Authz().AllowedToCondition(c.Ctx(), "view_issues", issueVisOpts(), nil)
		if err != nil {
			return nil, err
		}
		visible = "(" + cond + ") AND projects.status = " + strconv.Itoa(domain.ProjectStatusActive)
	}
	return repository.RolledUpTrackers(c.Ctx(), a.DB, c.Project, a.Settings.Bool("display_subprojects_issues"), visible)
}

// kanbanStatuses は列にするステータス。プロジェクト（子を含む）のトラッカーのワークフローで使うものと、
// 該当するチケットがあるもの。ステータスのフィルタに合わないものは除く。
func (a *App) kanbanStatuses(c *Req, q *query.Query, l *issueLookup, counts map[int64]int64) ([]*domain.IssueStatus, error) {
	ctx := c.Ctx()
	trackers, err := a.kanbanTrackers(c)
	if err != nil {
		return nil, err
	}
	roles, err := repository.ListRoles(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	var trackerIDs, roleIDs, used []int64
	for _, t := range trackers {
		trackerIDs = append(trackerIDs, t.ID)
		used = append(used, t.DefaultStatusID)
	}
	for _, r := range roles {
		roleIDs = append(roleIDs, r.ID)
	}
	ids, err := repository.WorkflowUsedStatusIDs(ctx, a.DB, trackerIDs, roleIDs)
	if err != nil {
		return nil, err
	}
	used = append(used, ids...)
	op, vals := q.OperatorFor("status_id"), q.ValuesFor("status_id")
	l.loadMasters()
	var out []*domain.IssueStatus
	for _, s := range l.statusOrd {
		if counts[s.ID] == 0 {
			listed := slices.Contains(vals, strconv.FormatInt(s.ID, 10))
			if !slices.Contains(used, s.ID) || (op == "o" && s.IsClosed) || (op == "c" && !s.IsClosed) ||
				(op == "=" && !listed) || (op == "!" && listed) {
				continue
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// kanbanListURL は同じ条件で 1 つのステータスに絞ったチケット一覧の URL。
func kanbanListURL(p *domain.Project, q *query.Query, statusID int64) string {
	v := url.Values{"set_filter": {"1"}, "f[]": {"status_id"}, "op[status_id]": {"="}, "v[status_id][]": {strconv.FormatInt(statusID, 10)}}
	for _, k := range q.Filters.Keys() {
		if k == "status_id" {
			continue
		}
		v.Add("f[]", k)
		v.Set("op["+k+"]", q.OperatorFor(k))
		for _, x := range q.ValuesFor(k) {
			v.Add("v["+k+"][]", x)
		}
	}
	return issuesPath(p) + "?" + v.Encode()
}

// kanbanCards は行をカードにする。board はボードのプロジェクトの id（横断ボードは 0）。
func (a *App) kanbanCards(c *Req, l *issueLookup, rows []*query.IssueRow, board int64) []*kanbanCard {
	var pids []int64
	for _, r := range rows {
		if r.AssignedToID != nil {
			pids = append(pids, *r.AssignedToID)
		}
	}
	l.preloadPrincipals(pids)
	out := make([]*kanbanCard, 0, len(rows))
	for _, r := range rows {
		pr := l.priority(r.PriorityID)
		p := l.project(r.ProjectID)
		id := strconv.FormatInt(r.ID, 10)
		k := &kanbanCard{ID: r.ID, StatusID: r.StatusID, CSS: l.cssClasses(r), PriorityNo: pr.Position,
			Subject: r.Subject, Path: "/issues/" + id,
			Tracker: l.tracker(r.TrackerID).Name, DoneRatio: l.doneRatio(r), URL: urlroot.Path("/issues/" + id + "/kanban")}
		if !pr.IsDefault {
			k.Priority = pr.Name
		}
		if p != nil {
			if p.ID != board {
				k.Project = p.Name
			}
			k.Movable = c.AllowedTo(domain.Perm("edit_issues"), p) ||
				(c.User.Logged() && r.AuthorID == c.User.ID && c.AllowedTo(domain.Perm("edit_own_issues"), p))
		}
		if u := l.principalPtr(r.AssignedToID); u != nil {
			k.Assignee = l.principalName(u)
			k.Avatar = a.Helpers.Avatar(l.page, u, rails.NewHash("size", 16, "title", c.L("field_assigned_to")+": "+k.Assignee))
		}
		if r.DueDate != nil {
			k.DueDate = l.formatDate(*r.DueDate)
		}
		out = append(out, k)
	}
	return out
}

// kanbanColumns はクエリの結果を列に分ける。
func (a *App) kanbanColumns(c *Req, q *query.Query, l *issueLookup) ([]*kanbanColumn, error) {
	ctx := c.Ctx()
	q.GroupBy = "status"
	byStatus, err := q.ResultCountByGroup(ctx)
	if err != nil {
		return nil, err
	}
	q.GroupBy = ""
	counts := map[int64]int64{}
	for k, n := range byStatus {
		if id, err := strconv.ParseInt(k.Value, 10, 64); err == nil {
			counts[id] = n
		}
	}
	statuses, err := a.kanbanStatuses(c, q, l, counts)
	if err != nil {
		return nil, err
	}
	board := int64(0)
	if c.Project != nil {
		board = c.Project.ID
	}
	var out []*kanbanColumn
	for _, s := range statuses {
		col := &kanbanColumn{ID: s.ID, Name: s.Name, Closed: s.IsClosed, Count: counts[s.ID], ListURL: kanbanListURL(c.Project, q, s.ID)}
		if col.Count > 0 {
			// 未完了は優先度の高い順（同じなら更新の新しい順）、完了は終えたのが新しい順
			order := []string{"issue_priorities.position DESC", "issues.updated_at DESC"}
			if s.IsClosed {
				order = []string{"issues.closed_at DESC", "issues.updated_at DESC"}
			}
			rows, err := q.Issues(ctx, query.ListOptions{Order: order, Limit: kanbanColumnLimit,
				Conditions: "issues.status_id = ?", ConditionArgs: []any{s.ID}})
			if err != nil {
				return nil, err
			}
			col.Cards = a.kanbanCards(c, l, rows, board)
			col.More = max(col.Count-int64(len(rows)), 0)
		}
		out = append(out, col)
	}
	return out, l.err
}

// KanbanShow はボード（GET /projects/:project_id/issues/kanban）。
func (a *App) KanbanShow(c *Req) {
	ctx := c.Ctx()
	if !c.AllowedTo(domain.Perm("view_issues"), c.Project) {
		c.DenyAccess()
		return
	}
	q, env, err := a.kanbanQuery(c)
	if err != nil {
		switch {
		case errors.Is(err, query.ErrNotFound):
			c.Render404("")
		case errors.Is(err, query.ErrUnauthorized):
			c.DenyAccess()
		default:
			a.serverError(c, err)
		}
		return
	}
	errMsgs, err := q.Errors(ctx)
	if err != nil {
		a.serverError(c, err)
		return
	}
	var cols []*kanbanColumn
	if len(errMsgs) == 0 {
		if cols, err = a.kanbanColumns(c, q, a.newIssueLookup(c)); err != nil {
			a.serverError(c, err)
			return
		}
	}
	base := "/projects/" + c.Project.Identifier
	sidebar, err := a.renderSidebarIssueQueries(c, q, env, base+"/issues/kanban")
	if err != nil {
		a.serverError(c, err)
		return
	}
	newPath := ""
	if c.AllowedTo(domain.Perm("add_issues"), c.Project) {
		newPath = base + "/issues/new?" + helper.ToQuery(rails.NewHash("back_url", urlroot.Path(base+"/issues/kanban")))
	}
	c.Render("kanban/show", map[string]any{
		"Query":         q,
		"QueryView":     &calendarQueryView{userQueryView: &userQueryView{q: q, env: env, c: c, app: a}},
		"Errors":        errMsgs,
		"Columns":       cols,
		"BoardID":       c.Project.ID,
		"FormAction":    base + "/issues/kanban",
		"FiltersURL":    urlroot.Path("/queries/filter?project_id=" + strconv.FormatInt(c.Project.ID, 10) + "&type=IssueQuery"),
		"NewPath":       newPath,
		"WorkspacePath": base + "/workspace",
		"Sidebar":       sidebar,
	})
}

func (c *Req) writeKanbanJSON(status int, v any) {
	c.halted = true
	b, err := json.Marshal(v)
	if err != nil {
		c.renderInternalError()
		return
	}
	c.W.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.W.Header().Set("Cache-Control", "no-store")
	c.W.WriteHeader(status)
	_, _ = c.W.Write(b)
}

func (c *Req) kanbanError(status int, msgs ...string) {
	c.writeKanbanJSON(status, map[string]any{"errors": msgs})
}

// kanbanAllowed は今のユーザーがチケットを動かせるステータス（今のステータスを除く）。
func (a *App) kanbanAllowed(c *Req, env *issues.Env, iss *issues.Issue) ([]*domain.IssueStatus, error) {
	ok, err := env.SafeAttribute(c.Ctx(), iss, "status_id", c.User)
	if err != nil || !ok {
		return nil, err
	}
	ss, err := env.NewStatusesAllowedTo(c.Ctx(), iss, c.User, false)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ss, func(s *domain.IssueStatus) bool { return s.ID == iss.StatusID }), nil
}

// KanbanTransitions はカードを動かせるステータスを返す（GET /issues/:id/kanban）。
func (a *App) KanbanTransitions(c *Req) {
	env := a.writeIssuesEnv(c, a.DB)
	iss, err := env.Load(c.Ctx(), c.currentIssue().ID)
	if err != nil {
		a.internalError(c, "load issue", err)
		return
	}
	ss, err := a.kanbanAllowed(c, env, iss)
	if err != nil {
		a.internalError(c, "allowed statuses", err)
		return
	}
	type item struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	items := []item{}
	for _, s := range ss {
		items = append(items, item{s.ID, s.Name})
	}
	msg := ""
	if iss.TransitionWarning != "" {
		msg = c.L(iss.TransitionWarning)
	} else if len(items) == 0 {
		msg = c.L("buropher.kanban.text_no_transition")
	}
	c.writeKanbanJSON(http.StatusOK, map[string]any{"statuses": items, "message": msg})
}

// KanbanMove はカードを別の列へ動かす（PUT /issues/:id/kanban）。
//
// from は画面に出ていたステータス。今のステータスと違えば、他の人の変更を上書きしないように 409 を返す。
// （lock_version は子チケットの更新でも進むため、ボードでは使わない）
func (a *App) KanbanMove(c *Req) {
	ctx := c.Ctx()
	env := a.writeIssuesEnv(c, a.DB)
	iss, err := env.Load(ctx, c.currentIssue().ID)
	if err != nil {
		a.internalError(c, "load issue", err)
		return
	}
	from, ok1 := c.Params().IntStrict("from")
	to, ok2 := c.Params().IntStrict("status_id")
	if !ok1 || !ok2 {
		c.kanbanError(http.StatusUnprocessableEntity, c.L("buropher.kanban.error_failed"))
		return
	}
	if iss.StatusID != from {
		c.kanbanError(http.StatusConflict, c.L("buropher.kanban.error_moved"))
		return
	}
	allowed, err := a.kanbanAllowed(c, env, iss)
	if err != nil {
		a.internalError(c, "allowed statuses", err)
		return
	}
	i := slices.IndexFunc(allowed, func(s *domain.IssueStatus) bool { return s.ID == to })
	if i < 0 {
		msg := c.L("buropher.kanban.text_no_transition")
		if iss.TransitionWarning != "" {
			msg = c.L(iss.TransitionWarning)
		} else if s, err := env.Status(ctx, to); err == nil && s != nil && len(allowed) > 0 {
			msg = c.L("buropher.kanban.error_not_allowed", map[string]any{"status": s.Name})
		}
		c.kanbanError(http.StatusUnprocessableEntity, msg)
		return
	}
	target := allowed[i]
	if _, err := env.InitJournal(ctx, iss, c.User, ""); err != nil {
		a.internalError(c, "init journal", err)
		return
	}
	if err := env.SafeAssign(ctx, iss, issues.Params{"status_id": strconv.FormatInt(to, 10)}, c.User); err != nil {
		a.internalError(c, "safe assign", err)
		return
	}
	saved, res, err := a.saveIssueWithChildRecords(c, &issueEditState{env: env, iss: iss}, nil)
	if errors.Is(err, errStaleIssue) {
		c.kanbanError(http.StatusConflict, c.L("buropher.kanban.error_moved"))
		return
	}
	if err != nil {
		a.internalError(c, "move issue", err)
		return
	}
	if !saved {
		c.kanbanError(http.StatusUnprocessableEntity, iss.Errors.FullMessages(c.Loc.L)...)
		return
	}
	a.dispatchIssueNotifications(c, res)

	row, err := repository.ReadIssue(ctx, a.DB, iss.ID)
	if err != nil {
		a.internalError(c, "reload issue", err)
		return
	}
	board, _ := c.Params().IntStrict("board")
	l := a.newIssueLookup(c)
	card := a.kanbanCards(c, l, []*query.IssueRow{issueRowFromRead(row)}, board)[0]
	if l.err != nil {
		a.internalError(c, "card", l.err)
		return
	}
	html, err := a.Views.Render(c.ViewContext(), "kanban/card", card, view.RenderOptions{Layout: view.NoLayout})
	if err != nil {
		a.internalError(c, "render card", err)
		return
	}
	c.writeKanbanJSON(http.StatusOK, map[string]any{"card": string(html),
		"notice": c.L("buropher.kanban.notice_moved", map[string]any{"id": iss.ID, "status": target.Name})})
}
