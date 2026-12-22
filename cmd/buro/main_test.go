// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeServer はチケット 1 件だけの API。ignoreStatus なら、ワークフローで許されない変更と同じく黙って無視する。
type fakeServer struct {
	status       int64
	pr           string
	notes        []string
	ignoreStatus bool
	key          string
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.key = r.Header.Get("X-Redmine-API-Key")
	enc := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	statuses := []ref{{ID: 1, Name: "未着手"}, {ID: 2, Name: "作業中"}, {ID: 5, Name: "完了", IsClosed: true}}
	switch r.Method + " " + r.URL.Path {
	case "GET /issue_statuses.json":
		enc(map[string]any{"issue_statuses": statuses})
	case "GET /projects/1.json":
		enc(map[string]any{"project": project{ID: 1, Identifier: "foo", CustomFields: []ref{{ID: 7, Name: "PR"}}}})
	case "PUT /issues/3.json":
		var in struct {
			Issue struct {
				StatusID     int64         `json:"status_id"`
				Notes        string        `json:"notes"`
				CustomFields []customValue `json:"custom_fields"`
			} `json:"issue"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Issue.StatusID != 0 && !f.ignoreStatus {
			f.status = in.Issue.StatusID
		}
		if in.Issue.Notes != "" {
			f.notes = append(f.notes, in.Issue.Notes)
		}
		for _, c := range in.Issue.CustomFields {
			f.pr, _ = c.Value.(string)
		}
		w.WriteHeader(http.StatusNoContent)
	case "GET /issues/3.json":
		i := issue{ID: 3, Project: ref{ID: 1}, Subject: "s", CustomFields: []customValue{{ID: 7, Name: "PR", Value: f.pr}}}
		for _, s := range statuses {
			if s.ID == f.status {
				i.Status = s
			}
		}
		for _, n := range f.notes {
			i.Journals = append(i.Journals, journal{Notes: n})
		}
		enc(map[string]any{"issue": i})
	case "GET /redirect/issues/3.json":
		http.Redirect(w, r, "/issues/3.json", http.StatusFound)
	default:
		http.NotFound(w, r)
	}
}

func setup(t *testing.T, f *fakeServer) func(stdin string, args ...string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("BURO_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("BURO_URL", srv.URL)
	t.Setenv("BURO_API_KEY", "k")
	t.Setenv("BURO_PROJECT", "")
	return func(stdin string, args ...string) (string, error) {
		var out strings.Builder
		err := run(context.Background(), args, strings.NewReader(stdin), &out)
		return out.String(), err
	}
}

func TestUpdate(t *testing.T) {
	f := &fakeServer{status: 1, pr: "https://x/1"}
	buro := setup(t, f)
	if out, err := buro("", "start", "3"); err != nil || !strings.Contains(out, "#3 [作業中]") {
		t.Fatalf("start: %q, %v", out, err)
	}
	// オプションは ID の前でも後でもよい。PR は追加で、重複しない。
	if _, err := buro("", "update", "-pr", "https://x/2", "#3", "-pr", "https://x/1"); err != nil || f.pr != "https://x/1\nhttps://x/2" {
		t.Fatalf("pr = %q, %v", f.pr, err)
	}
	if _, err := buro("", "done", "3"); err == nil || f.status != 2 {
		t.Fatal("done without a note must fail")
	}
	if _, err := buro("line 1\nline 2\n", "done", "3", "-m", "-"); err != nil || f.status != 5 || f.notes[0] != "line 1\nline 2" {
		t.Fatalf("done: status %d, notes %q, %v", f.status, f.notes, err)
	}
	if _, err := buro("", "note", "3", "-m", "x"); err == nil {
		t.Fatal("options of other commands must be rejected")
	}
	if f.key != "k" {
		t.Errorf("key = %q", f.key)
	}
}

// サーバーが黙って無視した変更は成功扱いにしない。
func TestUpdateReportsIgnoredChanges(t *testing.T) {
	buro := setup(t, &fakeServer{status: 1, ignoreStatus: true})
	if _, err := buro("", "done", "3", "-m", "ok"); err == nil || !strings.Contains(err.Error(), "did not apply: status") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientDoesNotLeakKey(t *testing.T) {
	buro := setup(t, &fakeServer{status: 1})
	t.Setenv("BURO_URL", os.Getenv("BURO_URL")+"/redirect")
	if _, err := buro("", "show", "3"); err == nil || !strings.Contains(err.Error(), "redirected") {
		t.Errorf("redirect: %v", err)
	}
	for _, u := range []string{"http://example.com", "ftp://localhost", "example.com", ""} {
		if _, err := newClient(&config{URL: u, APIKey: "k"}); err == nil {
			t.Errorf("%q must be rejected", u)
		}
	}
}

func TestConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("BURO_CONFIG", p)
	for _, k := range []string{"BURO_URL", "BURO_API_KEY", "BURO_PROJECT"} {
		t.Setenv(k, "")
	}
	body := `{"url":"https://x","api_key":"k","projects":{"/a/b":"b","/a/b/c":"c","~/w":"w"}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil { //nolint:gosec // 緩い権限を拒否することの確認
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("world-readable key accepted: %v", err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", "/home/u")
	for dir, want := range map[string]string{"/a/b": "b", "/a/b/x": "b", "/a/b/c/d": "c", "/a/bc": "", "/": "", "/home/u/w/z": "w"} {
		if got := cfg.projectFor(dir); got != want {
			t.Errorf("projectFor(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestFind(t *testing.T) {
	list := []ref{{ID: 1, Name: "確認待ち"}, {ID: 2, Name: "In progress"}, {ID: 3, Name: "Invalid"}}
	for s, want := range map[string]int64{"確認": 1, "in progress": 2, "3": 3, "inv": 3, "in": 0, "": 0, "x": 0} {
		if r, err := find("status", list, s); r.ID != want || (err == nil) != (want != 0) {
			t.Errorf("find(%q) = %v, %v", s, r, err)
		}
	}
}
