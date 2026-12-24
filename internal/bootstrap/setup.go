// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/mikuta0407/buropher/internal/db"
	"github.com/mikuta0407/buropher/internal/defaultdata"
	"github.com/mikuta0407/buropher/internal/permission"
	"github.com/mikuta0407/buropher/internal/repository"
	"github.com/mikuta0407/buropher/internal/settings"
)

// Setup は `buropher init -setup` のファイル。既定データのうち、書いた部分だけを差し替える。
type Setup struct {
	Settings map[string]any `json:"settings"`
	// Statuses / Trackers は既定のものを置き換える。どちらかを書くと、既定のワークフローの代わりに
	// すべてのロールにすべての遷移を許可する。
	Statuses []SetupStatus  `json:"statuses"`
	Trackers []SetupTracker `json:"trackers"`
	// Roles は既定のロールに追加する。すべての遷移を許可する。
	Roles []SetupRole `json:"roles"`
	// IssueCustomFields はすべてのトラッカーとプロジェクトで使うチケットのカスタムフィールド。
	IssueCustomFields []SetupField `json:"issue_custom_fields"`
}

type SetupStatus struct {
	Name   string `json:"name"`
	Closed bool   `json:"closed"`
}

type SetupTracker struct {
	Name          string `json:"name"`
	DefaultStatus string `json:"default_status"` // 空なら最初のステータス
	Roadmap       bool   `json:"roadmap"`
}

type SetupRole struct {
	Name             string   `json:"name"`
	IssuesVisibility string   `json:"issues_visibility"` // all / default / own。空なら default
	Permissions      []string `json:"permissions"`
}

type SetupField struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Format      string `json:"format"` // string / text / link / int / float / date / bool
	Filter      bool   `json:"filter"`
	Searchable  bool   `json:"searchable"`
}

// ParseSetup は JSON を読んで検証する。
func ParseSetup(b []byte) (*Setup, error) {
	s := &Setup{}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(s); err != nil {
		return nil, fmt.Errorf("setup: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("setup: unexpected data after the JSON object")
	}
	unique := func(what string, n int, name func(int) string) error {
		seen := map[string]bool{}
		for i := range n {
			if name(i) == "" || seen[name(i)] {
				return fmt.Errorf("setup: %s: empty or duplicate name %q", what, name(i))
			}
			seen[name(i)] = true
		}
		return nil
	}
	if err := errors.Join(
		unique("statuses", len(s.Statuses), func(i int) string { return s.Statuses[i].Name }),
		unique("trackers", len(s.Trackers), func(i int) string { return s.Trackers[i].Name }),
		unique("roles", len(s.Roles), func(i int) string { return s.Roles[i].Name }),
		unique("issue_custom_fields", len(s.IssueCustomFields), func(i int) string { return s.IssueCustomFields[i].Name }),
	); err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, p := range permission.All() {
		known[p.Name] = true
	}
	for _, r := range s.Roles {
		for _, p := range r.Permissions {
			if !known[p] {
				return nil, fmt.Errorf("setup: role %q: unknown permission %q", r.Name, p)
			}
		}
		if !slices.Contains([]string{"", "all", "default", "own"}, r.IssuesVisibility) {
			return nil, fmt.Errorf("setup: role %q: invalid issues_visibility %q", r.Name, r.IssuesVisibility)
		}
	}
	for _, f := range s.IssueCustomFields {
		if !slices.Contains([]string{"string", "text", "link", "int", "float", "date", "bool"}, f.Format) {
			return nil, fmt.Errorf("setup: custom field %q: unsupported format %q", f.Name, f.Format)
		}
	}
	for name := range s.Settings {
		if settings.Lookup(name) == nil {
			return nil, fmt.Errorf("setup: unknown setting %q", name)
		}
	}
	return s, nil
}

// apply は既定データの計画を差し替える。
func (s *Setup) apply(p *defaultdata.Plan) error {
	replaced := len(s.Statuses) > 0 || len(s.Trackers) > 0
	if len(s.Statuses) > 0 {
		p.Statuses = nil
		for i, st := range s.Statuses {
			p.Statuses = append(p.Statuses, defaultdata.Status{Name: st.Name, IsClosed: st.Closed, Position: i + 1})
		}
		for i := range p.Trackers {
			p.Trackers[i].DefaultStatus = 0
		}
	}
	if len(s.Trackers) > 0 {
		p.Trackers, p.DefaultProjectsTrackers = nil, nil
		for i, t := range s.Trackers {
			st := 0
			if t.DefaultStatus != "" {
				if st = slices.IndexFunc(p.Statuses, func(s defaultdata.Status) bool { return s.Name == t.DefaultStatus }); st < 0 {
					return fmt.Errorf("setup: tracker %q: unknown default_status %q", t.Name, t.DefaultStatus)
				}
			}
			p.Trackers = append(p.Trackers, defaultdata.Tracker{Name: t.Name, DefaultStatus: st, IsInRoadmap: t.Roadmap, Position: i + 1})
			p.DefaultProjectsTrackers = append(p.DefaultProjectsTrackers, i)
		}
	}
	// 遷移の Role は組込みロールを除いた並びのインデックス
	var normal, builtin []defaultdata.Role
	for _, r := range p.Roles {
		if r.Builtin != 0 {
			builtin = append(builtin, r)
		} else {
			normal = append(normal, r)
		}
	}
	first := len(normal)
	for _, r := range s.Roles {
		if slices.ContainsFunc(normal, func(o defaultdata.Role) bool { return o.Name == r.Name }) {
			return fmt.Errorf("setup: role %q already exists in the default data", r.Name)
		}
		v := r.IssuesVisibility
		if v == "" {
			v = "default"
		}
		normal = append(normal, defaultdata.Role{Name: r.Name, Position: len(normal) + 1, IssuesVisibility: v,
			UsersVisibility: "members_of_visible_projects", Permissions: r.Permissions})
	}
	p.Roles = append(normal, builtin...)
	if replaced {
		p.Transitions, first = nil, 0
	}
	for role := first; role < len(normal); role++ {
		for t := range p.Trackers {
			for from := range p.Statuses {
				for to := range p.Statuses {
					if from != to {
						p.Transitions = append(p.Transitions, defaultdata.Transition{Tracker: t, Role: role, OldStatus: from, NewStatus: to})
					}
				}
			}
		}
	}
	return nil
}

// load は計画に含まれないもの（新規作成時の遷移・カスタムフィールド・設定）を入れる。
func (s *Setup) load(ctx context.Context, tx *db.Tx) error {
	// 新規作成時に既定以外のステータスも選べるようにする
	where, args := ``, []any{}
	if len(s.Statuses) == 0 && len(s.Trackers) == 0 {
		where = ` AND r.name IN (''`
		for _, r := range s.Roles {
			where += `, ?`
			args = append(args, r.Name)
		}
		where += `)`
	}
	if _, err := tx.Exec(ctx, `INSERT INTO workflow_transitions (tracker_id, role_id, old_status_id, new_status_id)
		SELECT t.id, r.id, NULL, s.id FROM trackers t CROSS JOIN roles r CROSS JOIN issue_statuses s WHERE r.builtin = 0`+where, args...); err != nil {
		return fmt.Errorf("workflow: %w", err)
	}
	for i, f := range s.IssueCustomFields {
		id, err := tx.InsertReturningID(ctx, `INSERT INTO custom_fields (owner_kind, name, description, field_format, is_for_all, is_filter, searchable, position) VALUES ('issue', ?, ?, ?, ?, ?, ?, ?)`,
			f.Name, f.Description, f.Format, true, f.Filter, f.Searchable, i+1)
		if err != nil {
			return fmt.Errorf("custom field %s: %w", f.Name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO custom_fields_trackers (custom_field_id, tracker_id) SELECT f.id, t.id FROM custom_fields f CROSS JOIN trackers t WHERE f.id = ?`, id); err != nil {
			return fmt.Errorf("custom field %s: %w", f.Name, err)
		}
	}
	st, err := settings.New(ctx, repository.SettingsStore{DB: tx})
	if err != nil {
		return err
	}
	for name, v := range s.Settings {
		if err := st.Set(ctx, name, v); err != nil {
			return fmt.Errorf("setting %s: %w", name, err)
		}
	}
	return nil
}
