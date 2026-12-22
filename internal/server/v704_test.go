// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package server_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// パスワード再発行の応答から、アカウントの有無や状態（ロック中・未有効化）が分からない（7.0.4 #44817 相当）。
func TestLostPasswordDoesNotRevealAccountState(t *testing.T) {
	ts, d := newFixtureServer(t)
	exec := func(q string) {
		t.Helper()
		if _, err := d.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE principals SET status = 2 WHERE id = 3`) // dlopper を未有効化にする
	for _, tc := range []struct{ name, mail, action string }{
		{"unknown", "nobody@example.net", ""},
		{"active", "jsmith@somenet.foo", "recovery"},
		{"locked", "dlopper2@somenet.foo", ""},
		{"registered", "dlopper@somenet.foo", ""},
	} {
		exec(`DELETE FROM tokens`)
		c := newClient(t)
		res, _ := post(t, c, ts.URL+"/account/lost_password", contentForm(t, c, ts, "mail", tc.mail))
		if res.StatusCode != http.StatusFound || !strings.HasSuffix(res.Header.Get("Location"), "/login") {
			t.Errorf("%s: status %d location %q", tc.name, res.StatusCode, res.Header.Get("Location"))
		}
		if _, body := get(t, c, ts.URL+"/login"); !strings.Contains(body, "An email with instructions to choose a new password") {
			t.Errorf("%s: notice missing", tc.name)
		}
		if got := queryInt(t, d, `SELECT COUNT(*) FROM tokens WHERE action = 'recovery'`); (got == 1) != (tc.action == "recovery") {
			t.Errorf("%s: recovery tokens = %d", tc.name, got)
		}
	}
}

// 自分のメールアドレスを変えると他のセッションは無効になり、操作中のセッションは続く（7.0.3 #44578）。
func TestMailChangeInvalidatesOtherSessions(t *testing.T) {
	ts, _ := newFixtureServer(t)
	cur, other := login(t, ts, "jsmith", "jsmith"), login(t, ts, "jsmith", "jsmith")
	status := func(c *http.Client) int {
		res, _ := get(t, c, ts.URL+"/my/account")
		return res.StatusCode
	}
	save := func(kv ...string) {
		t.Helper()
		if res, _ := post(t, cur, ts.URL+"/my/account", contentForm(t, cur, ts, append([]string{"_method", "put"}, kv...)...)); res.StatusCode != http.StatusFound {
			t.Fatalf("save: status %d", res.StatusCode)
		}
	}
	save("user[firstname]", "Johnny")
	if status(other) != http.StatusOK {
		t.Fatal("other session should survive a name change")
	}
	save("user[mail]", "jsmith-new@somenet.foo")
	if status(cur) != http.StatusOK {
		t.Error("the current session should stay valid")
	}
	if status(other) == http.StatusOK {
		t.Error("the other session should be invalidated")
	}
}

// プロジェクト横断のニュース作成フォームのプレビュー（7.0.3 #44361）と、POST の右クリックメニュー（7.0.4 #44784）。
func TestNewsPreviewWithoutProjectAndPostedContextMenus(t *testing.T) {
	ts, _ := newFixtureServer(t)
	admin := login(t, ts, "admin", "admin")
	if res, body := post(t, admin, ts.URL+"/news/preview", contentForm(t, admin, ts, "text", "*hello*")); res.StatusCode != http.StatusOK || !strings.Contains(body, "hello") {
		t.Errorf("news preview: status %d %s", res.StatusCode, body)
	}
	for path, want := range map[string]string{
		"/issues/context_menu": "/issues/1/edit", "/time_entries/context_menu": "/time_entries/1/edit",
		"/users/context_menu": "/users/1/edit", "/admin/projects_context_menu": "/projects/",
	} {
		form := contentForm(t, admin, ts)
		form["ids[]"] = []string{"1"}
		res, body := post(t, admin, ts.URL+path, url.Values(form))
		if res.StatusCode != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("POST %s: status %d, want body with %q:\n%.300s", path, res.StatusCode, want, body)
		}
	}
}
