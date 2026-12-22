// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// client は REST API（Redmine 互換）のクライアント。
type client struct {
	base string
	key  string
	http *http.Client
}

func newClient(cfg *config) (*client, error) {
	u, err := url.Parse(strings.TrimRight(cfg.URL, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid server URL %q", cfg.URL)
	}
	// API キーを平文で流さない
	if u.Scheme != "https" && (u.Scheme != "http" || !isLoopback(u.Hostname())) {
		return nil, fmt.Errorf("server URL must be https (http is allowed only for localhost): %q", cfg.URL)
	}
	return &client{base: u.String(), key: cfg.APIKey, http: &http.Client{
		Timeout: 30 * time.Second,
		// 独自ヘッダーの API キーはリダイレクト先の別ホストにも送られてしまうため、追わない
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// errNotFound は 404。
var errNotFound = errors.New("not found (or not visible to this user)")

// errConflict は 409（Wiki のページが、読んだ後に変更された）。
var errConflict = errors.New("409 conflict")

func (c *client) do(ctx context.Context, method, path string, q url.Values, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body) //nolint:gosec // 接続先は利用者自身の設定
	if err != nil {
		return err
	}
	req.Header.Set("X-Redmine-API-Key", c.key)
	req.Header.Set("User-Agent", "buro")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req) //nolint:gosec // 同上
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		if out == nil || len(b) == 0 {
			return nil
		}
		if err := json.Unmarshal(b, out); err != nil {
			return fmt.Errorf("%s %s: unexpected response: %w", method, path, err)
		}
		return nil
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return fmt.Errorf("%s %s: redirected to %s; set the final URL as the server URL", method, path, res.Header.Get("Location"))
	case res.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("%s %s: 401 unauthorized: check the API key", method, path)
	case res.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%s %s: %w", method, path, errNotFound)
	case res.StatusCode == http.StatusConflict:
		return fmt.Errorf("%s %s: %w", method, path, errConflict)
	}
	var e struct {
		Errors []string `json:"errors"`
	}
	if json.Unmarshal(b, &e) == nil && len(e.Errors) > 0 {
		return fmt.Errorf("%s %s: %s", method, path, strings.Join(e.Errors, "; "))
	}
	return fmt.Errorf("%s %s: HTTP %d", method, path, res.StatusCode)
}

type ref struct {
	ID       int64  `json:"id"`
	Name     string `json:"name,omitempty"`
	IsClosed bool   `json:"is_closed,omitempty"`
}

type customValue struct {
	ID    int64  `json:"id"`
	Name  string `json:"name,omitempty"`
	Value any    `json:"value"`
}

type journalDetail struct {
	Property string `json:"property"`
	Name     string `json:"name"`
	OldValue any    `json:"old_value"`
	NewValue any    `json:"new_value"`
}

type journal struct {
	ID        int64           `json:"id"`
	User      ref             `json:"user"`
	Notes     string          `json:"notes"`
	CreatedOn time.Time       `json:"created_on"`
	Details   []journalDetail `json:"details"`
}

type issueRelation struct {
	IssueID   int64  `json:"issue_id"`
	IssueToID int64  `json:"issue_to_id"`
	Type      string `json:"relation_type"`
}

type childIssue struct {
	ID      int64  `json:"id"`
	Subject string `json:"subject"`
}

type issue struct {
	ID           int64           `json:"id"`
	Project      ref             `json:"project"`
	Tracker      ref             `json:"tracker"`
	Status       ref             `json:"status"`
	Priority     ref             `json:"priority"`
	AssignedTo   *ref            `json:"assigned_to,omitempty"`
	Parent       *ref            `json:"parent,omitempty"`
	Subject      string          `json:"subject"`
	Description  string          `json:"description"`
	CustomFields []customValue   `json:"custom_fields,omitempty"`
	UpdatedOn    time.Time       `json:"updated_on"`
	CreatedOn    time.Time       `json:"created_on"`
	Journals     []journal       `json:"journals,omitempty"`
	Children     []childIssue    `json:"children,omitempty"`
	Relations    []issueRelation `json:"relations,omitempty"`
}

func (i *issue) field(name string) string {
	for _, f := range i.CustomFields {
		if strings.EqualFold(f.Name, name) {
			if s, ok := f.Value.(string); ok {
				return s
			}
		}
	}
	return ""
}

func (c *client) issue(ctx context.Context, id int64) (*issue, error) {
	var r struct {
		Issue issue `json:"issue"`
	}
	q := url.Values{"include": {"journals,children,relations"}}
	if err := c.do(ctx, http.MethodGet, "/issues/"+strconv.FormatInt(id, 10)+".json", q, nil, &r); err != nil {
		return nil, err
	}
	return &r.Issue, nil
}

func (c *client) statuses(ctx context.Context) ([]ref, error) {
	var r struct {
		V []ref `json:"issue_statuses"`
	}
	err := c.do(ctx, http.MethodGet, "/issue_statuses.json", nil, nil, &r)
	return r.V, err
}

func (c *client) priorities(ctx context.Context) ([]ref, error) {
	var r struct {
		V []ref `json:"issue_priorities"`
	}
	err := c.do(ctx, http.MethodGet, "/enumerations/issue_priorities.json", nil, nil, &r)
	return r.V, err
}

type project struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Identifier   string `json:"identifier"`
	Trackers     []ref  `json:"trackers"`
	CustomFields []ref  `json:"issue_custom_fields"`
}

func (c *client) project(ctx context.Context, id string) (*project, error) {
	var r struct {
		Project project `json:"project"`
	}
	q := url.Values{"include": {"trackers,issue_custom_fields"}}
	if err := c.do(ctx, http.MethodGet, "/projects/"+url.PathEscape(id)+".json", q, nil, &r); err != nil {
		return nil, fmt.Errorf("project %q: %w", id, err)
	}
	return &r.Project, nil
}

func (c *client) projects(ctx context.Context) ([]project, error) {
	var r struct {
		V []project `json:"projects"`
	}
	err := c.do(ctx, http.MethodGet, "/projects.json", url.Values{"limit": {"100"}}, nil, &r)
	return r.V, err
}

// find は名前（完全一致 → 一意な前方一致）か ID で選ぶ。見つからなければ候補を示す。
func find(kind string, list []ref, s string) (ref, error) {
	var names []string
	var prefix []ref
	for _, r := range list {
		if strings.EqualFold(r.Name, s) || strconv.FormatInt(r.ID, 10) == s {
			return r, nil
		}
		if s != "" && strings.HasPrefix(strings.ToLower(r.Name), strings.ToLower(s)) {
			prefix = append(prefix, r)
		}
		names = append(names, r.Name)
	}
	if len(prefix) == 1 {
		return prefix[0], nil
	}
	return ref{}, fmt.Errorf("unknown %s %q (available: %s)", kind, s, strings.Join(names, ", "))
}
