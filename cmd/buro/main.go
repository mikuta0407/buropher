// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

// Command buro is a small command line client for the issues of a Buropher (or Redmine) server,
// made for coding agents: compact output, names instead of ids, and updates that are verified.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"
)

// version は -ldflags -X main.version で埋め込む。
var version = "dev"

const usage = `buro - issue and wiki client for coding agents (Buropher / Redmine)

usage: buro <command> [options]

  list                 list open issues of the project
      -s STATUS        status name, "open" (default), "closed" or "all"
      -t TRACKER  -q WORDS  -stale DAYS (not updated for DAYS)  -a (all projects)  -limit N
  show ID              show an issue with its last notes (-n N, default 5; 0 = all)
  add SUBJECT          create an issue
      -d TEXT  -t TRACKER  -s STATUS  -priority NAME  -parent ID  -pr URL (repeatable)  -auto-close
  update ID            change an issue
      -s STATUS  -m NOTE  -subject TEXT  -d TEXT  -t TRACKER  -priority NAME  -parent ID (0 = none)
      -pr URL (adds; repeatable)  -auto-close[=false]
  start ID             set the status to "in progress" (-m NOTE)
  done ID -m NOTE      close an issue; say what was done and how it was verified
  note ID TEXT         add a note
  wiki list            list the wiki pages
  wiki toc PAGE        headings of a page with their sizes, and its version
  wiki show PAGE [SECTION]    a page, or only the sections whose heading contains SECTION
  wiki search WORD...         lines of all pages that contain every word
  wiki append PAGE [SECTION]  add standard input to the end of a page or section (-m COMMENT)
  wiki put PAGE        create a page from standard input (-parent PAGE, -m COMMENT)
      -base VERSION    replace the whole page; VERSION is the one you read (see: wiki toc)
  meta                 show the project, trackers, statuses and priorities
  skill install        write the Claude Code skill to ~/.claude/skills/buro (-dir DIR, -force)
  skill show           print it
  version

Common options: -p PROJECT, -json (list and show).
TEXT / NOTE "-" reads standard input (use it for multi-line Markdown).

Configuration (mode 600): ~/.config/buro/config.json
  {"url": "https://...", "api_key": "...", "projects": {"~/projects/foo": "foo"}}
Environment: BURO_URL, BURO_API_KEY, BURO_PROJECT, BURO_CONFIG
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "buro:", err)
		stop()
		os.Exit(1) //nolint:gocritic // stop は直前で呼んでいる
	}
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, " ") }
func (m *multi) Set(s string) error { *m = append(*m, s); return nil }

// options は全コマンドのオプション（コマンドごとに使うものだけを登録する）。
type options struct {
	project, status, tracker, query, desc, note, subject, priority, parent string
	prs                                                                    multi
	autoClose, all, json                                                   bool
	limit, stale, notes, base                                              int
	dir                                                                    string
	force                                                                  bool
}

type app struct {
	cfg *config
	c   *client
	in  io.Reader
	out io.Writer
	o   options
	set map[string]bool // 指定されたオプション
}

// commands はコマンドごとの使えるオプションと位置引数の数（max が負なら上限なし）。
var commands = map[string]struct {
	flags    string
	min, max int
}{
	"list":          {"s t q stale a limit p json", 0, 0},
	"show":          {"n json", 1, 1},
	"add":           {"d t s priority parent pr auto-close p", 1, 1},
	"update":        {"s m subject d t priority parent pr auto-close", 1, 1},
	"start":         {"m", 1, 1},
	"done":          {"m", 1, 1},
	"note":          {"", 2, 2},
	"meta":          {"p", 0, 0},
	"wiki list":     {"p", 0, 0},
	"wiki toc":      {"p", 1, 1},
	"wiki show":     {"p", 1, -1},
	"wiki search":   {"p", 1, -1},
	"wiki append":   {"p m", 1, -1},
	"wiki put":      {"p m parent base", 1, 1},
	"skill show":    {"", 0, 0},
	"skill install": {"dir force", 0, 0},
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(out, usage)
		return nil
	}
	cmd, args := args[0], args[1:]
	if (cmd == "wiki" || cmd == "skill") && len(args) > 0 {
		cmd, args = cmd+" "+args[0], args[1:]
	}
	if cmd == "version" {
		fmt.Fprintln(out, "buro", version)
		return nil
	}
	spec, ok := commands[cmd]
	if !ok {
		return fmt.Errorf("unknown command %q (see: buro help)", cmd)
	}
	a := &app{in: in, out: out, set: map[string]bool{}}
	pos, err := a.parse(cmd, spec.flags, args)
	if err != nil {
		return err
	}
	if len(pos) < spec.min || spec.max >= 0 && len(pos) > spec.max {
		return fmt.Errorf("%s: wrong number of arguments: %d %q (quote texts with spaces; see: buro help)", cmd, len(pos), pos)
	}
	if sub, ok := strings.CutPrefix(cmd, "skill "); ok {
		return skill(sub, a.o.dir, a.o.force, out)
	}
	if a.cfg, err = loadConfig(); err != nil {
		return err
	}
	if a.c, err = newClient(a.cfg); err != nil {
		return err
	}
	if a.o.project == "" {
		if wd, err := os.Getwd(); err == nil {
			a.o.project = a.cfg.projectFor(wd)
		}
	}
	if sub, ok := strings.CutPrefix(cmd, "wiki "); ok {
		return a.wiki(ctx, sub, pos)
	}
	switch cmd {
	case "list":
		return a.list(ctx)
	case "meta":
		return a.meta(ctx)
	case "add":
		return a.add(ctx, pos[0])
	}
	id, err := strconv.ParseInt(strings.TrimLeft(pos[0], "#"), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid issue id %q", pos[0])
	}
	switch cmd {
	case "show":
		return a.show(ctx, id)
	case "start":
		a.o.status, a.set["s"] = a.cfg.StartStatus, true
	case "done":
		if strings.TrimSpace(a.o.note) == "" {
			return errors.New("done needs -m NOTE: what was done and how it was verified")
		}
		a.o.status, a.set["s"] = a.cfg.DoneStatus, true
	case "note":
		a.o.note, a.set["m"] = pos[1], true
	}
	return a.update(ctx, id)
}

// parse はオプションと位置引数を順不同で受け付ける（"--" 以降は位置引数）。
func (a *app) parse(cmd, flags string, args []string) ([]string, error) {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	o := &a.o
	for _, f := range strings.Fields(flags) {
		switch f {
		case "p":
			fs.StringVar(&o.project, f, "", "")
		case "s":
			fs.StringVar(&o.status, f, "", "")
		case "t":
			fs.StringVar(&o.tracker, f, "", "")
		case "q":
			fs.StringVar(&o.query, f, "", "")
		case "d":
			fs.StringVar(&o.desc, f, "", "")
		case "m":
			fs.StringVar(&o.note, f, "", "")
		case "subject":
			fs.StringVar(&o.subject, f, "", "")
		case "priority":
			fs.StringVar(&o.priority, f, "", "")
		case "parent":
			fs.StringVar(&o.parent, f, "", "")
		case "pr":
			fs.Var(&o.prs, f, "")
		case "auto-close":
			fs.BoolVar(&o.autoClose, f, false, "")
		case "a":
			fs.BoolVar(&o.all, f, false, "")
		case "json":
			fs.BoolVar(&o.json, f, false, "")
		case "limit":
			fs.IntVar(&o.limit, f, 50, "")
		case "stale":
			fs.IntVar(&o.stale, f, 0, "")
		case "dir":
			fs.StringVar(&o.dir, f, "", "")
		case "force":
			fs.BoolVar(&o.force, f, false, "")
		case "base":
			fs.IntVar(&o.base, f, 0, "")
		case "n":
			fs.IntVar(&o.notes, f, 5, "")
		}
	}
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(a.out, usage)
				return nil, err
			}
			return nil, fmt.Errorf("%s: %w (see: buro help)", cmd, err)
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		if n := len(args) - len(rest); n > 0 && args[n-1] == "--" {
			pos = append(pos, rest...)
			break
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
	fs.Visit(func(f *flag.Flag) { a.set[f.Name] = true })
	return pos, nil
}

// text は "-" なら標準入力を読む。
func (a *app) text(s string) (string, error) {
	if s != "-" {
		return s, nil
	}
	b, err := io.ReadAll(io.LimitReader(a.in, 4<<20))
	if err != nil {
		return "", err
	}
	if a.in = strings.NewReader(""); strings.TrimSpace(string(b)) == "" {
		return "", errors.New("standard input is empty")
	}
	return strings.TrimRight(string(b), "\n"), nil
}

func (a *app) needProject() error {
	if a.o.project == "" {
		return errors.New(`no project for this directory: use -p PROJECT or add it to "projects" in the config file`)
	}
	return nil
}

func (a *app) list(ctx context.Context) error {
	q := url.Values{"sort": {"priority:desc,updated_on:desc"}}
	if !a.o.all {
		if err := a.needProject(); err != nil {
			return err
		}
		q.Set("project_id", a.o.project)
	}
	switch s := a.o.status; s {
	case "", "open":
		q.Set("status_id", "open")
	case "closed":
		q.Set("status_id", "closed")
	case "all":
		q.Set("status_id", "*")
	default:
		list, err := a.c.statuses(ctx)
		if err != nil {
			return err
		}
		st, err := find("status", list, s)
		if err != nil {
			return err
		}
		q.Set("status_id", strconv.FormatInt(st.ID, 10))
	}
	if a.o.tracker != "" {
		id, err := a.trackerID(ctx, a.o.project)
		if err != nil {
			return err
		}
		q.Set("tracker_id", strconv.FormatInt(id, 10))
	}
	if a.o.query != "" {
		q.Set("any_searchable", "~"+a.o.query)
	}
	if a.o.stale > 0 {
		q.Set("updated_on", "<="+time.Now().AddDate(0, 0, -a.o.stale).UTC().Format(time.RFC3339))
	}
	if a.o.limit <= 0 {
		return errors.New("-limit must be positive")
	}
	var all []issue
	total := 0
	for len(all) < a.o.limit { // API は 1 回に最大 100 件
		var r struct {
			Issues []issue `json:"issues"`
			Total  int     `json:"total_count"`
		}
		q.Set("offset", strconv.Itoa(len(all)))
		q.Set("limit", strconv.Itoa(min(100, a.o.limit-len(all))))
		if err := a.c.do(ctx, http.MethodGet, "/issues.json", q, nil, &r); err != nil {
			return err
		}
		all, total = append(all, r.Issues...), r.Total
		if len(r.Issues) == 0 || len(all) >= total {
			break
		}
	}
	if a.o.json {
		return a.printJSON(map[string]any{"total_count": total, "issues": all})
	}
	for _, i := range all {
		line := fmt.Sprintf("#%d [%s] %s", i.ID, i.Status.Name, i.Subject)
		if a.o.all {
			line = i.Project.Name + " " + line
		}
		var tags []string
		if n := len(strings.Fields(i.field(a.cfg.PRField))); n > 0 {
			tags = append(tags, fmt.Sprintf("PR:%d", n))
		}
		if i.Parent != nil {
			tags = append(tags, fmt.Sprintf("parent:#%d", i.Parent.ID))
		}
		tags = append(tags, i.Tracker.Name, i.Priority.Name, i.UpdatedOn.Local().Format("2006-01-02"))
		fmt.Fprintf(a.out, "%s (%s)\n", line, strings.Join(tags, ", "))
	}
	if total > len(all) {
		fmt.Fprintf(a.out, "... %d of %d shown (-limit N for more)\n", len(all), total)
	} else if total == 0 {
		fmt.Fprintln(a.out, "no issues")
	}
	return nil
}

func (a *app) show(ctx context.Context, id int64) error {
	i, err := a.c.issue(ctx, id)
	if err != nil {
		return err
	}
	if a.o.json {
		return a.printJSON(i)
	}
	fmt.Fprintf(a.out, "#%d %s\n%s/issues/%d\n", i.ID, i.Subject, a.c.base, i.ID)
	fmt.Fprintf(a.out, "project: %s | %s | status: %s | priority: %s\n", i.Project.Name, i.Tracker.Name, i.Status.Name, i.Priority.Name)
	fmt.Fprintf(a.out, "created: %s | updated: %s\n", i.CreatedOn.Local().Format("2006-01-02 15:04"), i.UpdatedOn.Local().Format("2006-01-02 15:04"))
	if i.Parent != nil {
		fmt.Fprintf(a.out, "parent: #%d\n", i.Parent.ID)
	}
	for _, c := range i.Children {
		fmt.Fprintf(a.out, "child: #%d %s\n", c.ID, c.Subject)
	}
	for _, r := range i.Relations {
		fmt.Fprintf(a.out, "relation: #%d %s #%d\n", r.IssueID, r.Type, r.IssueToID)
	}
	for _, u := range strings.Fields(i.field(a.cfg.PRField)) {
		fmt.Fprintf(a.out, "PR: %s\n", u)
	}
	if i.field(a.cfg.AutoCloseField) == "1" {
		fmt.Fprintln(a.out, "auto-close: yes")
	}
	if i.Description != "" {
		fmt.Fprintf(a.out, "\n%s\n", i.Description)
	}
	notes := slices.DeleteFunc(slices.Clone(i.Journals), func(j journal) bool { return j.Notes == "" })
	if n := a.o.notes; n > 0 && len(notes) > n {
		fmt.Fprintf(a.out, "\n(%d earlier notes; -n 0 shows all)\n", len(notes)-n)
		notes = notes[len(notes)-n:]
	}
	for _, j := range notes {
		fmt.Fprintf(a.out, "\n--- %s %s\n%s\n", j.CreatedOn.Local().Format("2006-01-02 15:04"), j.User.Name, j.Notes)
	}
	return nil
}

func (a *app) meta(ctx context.Context) error {
	st, err := a.c.statuses(ctx)
	if err != nil {
		return err
	}
	pr, err := a.c.priorities(ctx)
	if err != nil {
		return err
	}
	if a.o.project != "" {
		p, err := a.c.project(ctx, a.o.project)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "project: %s (%s)\ntrackers: %s\n", p.Identifier, p.Name, names(p.Trackers))
	} else {
		ps, err := a.c.projects(ctx)
		if err != nil {
			return err
		}
		for _, p := range ps {
			fmt.Fprintf(a.out, "project: %s (%s)\n", p.Identifier, p.Name)
		}
	}
	fmt.Fprintf(a.out, "statuses: %s\npriorities: %s\n", names(st), names(pr))
	return nil
}

func names(list []ref) string {
	var s []string
	for _, r := range list {
		if r.IsClosed {
			r.Name += " (closed)"
		}
		s = append(s, r.Name)
	}
	return strings.Join(s, ", ")
}

func (a *app) trackerID(ctx context.Context, projectID string) (int64, error) {
	var list []ref
	if projectID != "" {
		p, err := a.c.project(ctx, projectID)
		if err != nil {
			return 0, err
		}
		list = p.Trackers
	} else {
		var r struct {
			V []ref `json:"trackers"`
		}
		if err := a.c.do(ctx, http.MethodGet, "/trackers.json", nil, nil, &r); err != nil {
			return 0, err
		}
		list = r.V
	}
	t, err := find("tracker", list, a.o.tracker)
	return t.ID, err
}

// attributes は add / update 共通の属性。cur は更新するチケット（作成なら nil）。
func (a *app) attributes(ctx context.Context, projectID string, cur *issue) (map[string]any, error) {
	at := map[string]any{}
	if a.set["d"] {
		d, err := a.text(a.o.desc)
		if err != nil {
			return nil, err
		}
		at["description"] = d
	}
	if a.set["t"] {
		id, err := a.trackerID(ctx, projectID)
		if err != nil {
			return nil, err
		}
		at["tracker_id"] = id
	}
	if a.set["s"] {
		list, err := a.c.statuses(ctx)
		if err != nil {
			return nil, err
		}
		s, err := find("status", list, a.o.status)
		if err != nil {
			return nil, err
		}
		at["status_id"] = s.ID
	}
	if a.set["priority"] {
		list, err := a.c.priorities(ctx)
		if err != nil {
			return nil, err
		}
		p, err := find("priority", list, a.o.priority)
		if err != nil {
			return nil, err
		}
		at["priority_id"] = p.ID
	}
	if a.set["parent"] {
		id, err := strconv.ParseInt(strings.TrimLeft(a.o.parent, "#"), 10, 64)
		if err != nil || id < 0 {
			return nil, fmt.Errorf("invalid parent id %q", a.o.parent)
		}
		at["parent_issue_id"] = ""
		if id > 0 {
			at["parent_issue_id"] = id
		}
	}
	if !a.set["pr"] && !a.set["auto-close"] {
		return at, nil
	}
	p, err := a.c.project(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var cf []customValue
	if a.set["pr"] {
		f, err := find("custom field", p.CustomFields, a.cfg.PRField)
		if err != nil {
			return nil, err
		}
		var urls []string
		if cur != nil {
			urls = strings.Fields(cur.field(a.cfg.PRField))
		}
		for _, s := range a.o.prs {
			if u, err := url.Parse(s); err != nil || u.Scheme != "https" || u.Host == "" || strings.ContainsAny(s, " \t\r\n") {
				return nil, fmt.Errorf("-pr needs the full https URL of the pull request, got %q", s)
			}
			if !slices.Contains(urls, s) {
				urls = append(urls, s)
			}
		}
		cf = append(cf, customValue{ID: f.ID, Value: strings.Join(urls, "\n")})
	}
	if a.set["auto-close"] {
		f, err := find("custom field", p.CustomFields, a.cfg.AutoCloseField)
		if err != nil {
			return nil, err
		}
		v := "0"
		if a.o.autoClose {
			v = "1"
		}
		cf = append(cf, customValue{ID: f.ID, Value: v})
	}
	at["custom_fields"] = cf
	return at, nil
}

func (a *app) add(ctx context.Context, subject string) error {
	if err := a.needProject(); err != nil {
		return err
	}
	at, err := a.attributes(ctx, a.o.project, nil)
	if err != nil {
		return err
	}
	at["project_id"], at["subject"] = a.o.project, subject
	var r struct {
		Issue issue `json:"issue"`
	}
	if err := a.c.do(ctx, http.MethodPost, "/issues.json", nil, map[string]any{"issue": at}, &r); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "created #%d [%s] %s\n%s/issues/%d\n", r.Issue.ID, r.Issue.Status.Name, r.Issue.Subject, a.c.base, r.Issue.ID)
	return a.verify(ctx, r.Issue.ID, at)
}

func (a *app) update(ctx context.Context, id int64) error {
	cur, err := a.c.issue(ctx, id)
	if err != nil {
		return err
	}
	at, err := a.attributes(ctx, strconv.FormatInt(cur.Project.ID, 10), cur)
	if err != nil {
		return err
	}
	if a.set["subject"] {
		at["subject"] = a.o.subject
	}
	if a.set["m"] {
		if at["notes"], err = a.text(a.o.note); err != nil {
			return err
		}
	}
	if len(at) == 0 {
		return errors.New("nothing to change (see: buro help)")
	}
	if err := a.c.do(ctx, http.MethodPut, fmt.Sprintf("/issues/%d.json", id), nil, map[string]any{"issue": at}, nil); err != nil {
		return err
	}
	return a.verify(ctx, id, at)
}

// verify は読み直して、指定した値になったかを確かめる。API は権限やワークフローで許されない変更を
// エラーにせず無視することがある。
func (a *app) verify(ctx context.Context, id int64, at map[string]any) error {
	i, err := a.c.issue(ctx, id)
	if err != nil {
		return fmt.Errorf("saved, but reading it back failed: %w", err)
	}
	var ignored []string
	check := func(key string, got any) {
		if want, ok := at[key]; ok && want != got {
			ignored = append(ignored, strings.TrimSuffix(key, "_id"))
		}
	}
	check("status_id", i.Status.ID)
	check("tracker_id", i.Tracker.ID)
	check("priority_id", i.Priority.ID)
	check("subject", i.Subject)
	if i.Parent != nil {
		check("parent_issue_id", i.Parent.ID)
	} else {
		check("parent_issue_id", "")
	}
	if want, ok := at["description"].(string); ok && normalize(want) != normalize(i.Description) {
		ignored = append(ignored, "description")
	}
	if want, _ := at["notes"].(string); want != "" &&
		!slices.ContainsFunc(i.Journals, func(j journal) bool { return normalize(j.Notes) == normalize(want) }) {
		ignored = append(ignored, "notes")
	}
	if cf, ok := at["custom_fields"].([]customValue); ok {
		for _, w := range cf {
			if !slices.ContainsFunc(i.CustomFields, func(f customValue) bool {
				s, _ := f.Value.(string)
				return f.ID == w.ID && normalize(s) == normalize(w.Value.(string))
			}) {
				ignored = append(ignored, "custom field "+strconv.FormatInt(w.ID, 10))
			}
		}
	}
	if len(ignored) > 0 {
		hint := "not permitted or not allowed by the workflow"
		if slices.Contains(ignored, "status") && (len(i.Children) > 0 || len(i.Relations) > 0) {
			hint += "; an issue with open children or an open blocking issue cannot be closed"
		}
		return fmt.Errorf("#%d: the server did not apply: %s (%s); other changes were saved, status is now %q",
			id, strings.Join(ignored, ", "), hint, i.Status.Name)
	}
	if _, created := at["project_id"]; !created {
		fmt.Fprintf(a.out, "updated #%d [%s] %s\n", i.ID, i.Status.Name, i.Subject)
	}
	return nil
}

func normalize(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

func (a *app) printJSON(v any) error {
	e := json.NewEncoder(a.out)
	e.SetEscapeHTML(false)
	e.SetIndent("", " ")
	return e.Encode(v)
}
