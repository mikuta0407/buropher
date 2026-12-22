// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// fakeWiki は版の確認をする Wiki の API。race なら、読まれた直後に別の人が保存したことにする。
type fakeWiki struct {
	pages map[string]*wikiPage
	race  bool
}

func (f *fakeWiki) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/projects/foo/wiki/"), ".json")
	p := f.pages[name]
	switch {
	case name == "index":
		var l []wikiPage
		for t := range f.pages {
			l = append(l, wikiPage{Title: t})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"wiki_pages": l})
	case r.Method == http.MethodPut:
		var in struct {
			Page wikiPage `json:"wiki_page"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if p == nil {
			p = &wikiPage{Title: name}
			f.pages[name] = p
		} else if in.Page.Version != p.Version {
			w.WriteHeader(http.StatusConflict)
			return
		}
		p.Text, p.Version = strings.ReplaceAll(in.Page.Text, "\n", "\r\n"), p.Version+1
		w.WriteHeader(http.StatusNoContent)
	case p == nil:
		http.NotFound(w, r)
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"wiki_page": p})
		if f.race {
			p.Version++
		}
	}
}

const page = "# T\n\nintro\n\n## A\n\na1\n\n```sh\n# not a heading\n```\n\n### A sub\n\na2\n\n## B\n\nb1\n"

func TestWiki(t *testing.T) {
	f := &fakeWiki{pages: map[string]*wikiPage{"P": {Title: "P", Text: page, Version: 3}}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	t.Setenv("BURO_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("BURO_URL", srv.URL)
	t.Setenv("BURO_API_KEY", "k")
	t.Setenv("BURO_PROJECT", "foo")
	buro := func(stdin string, args ...string) (string, error) {
		var out strings.Builder
		err := run(t.Context(), append([]string{"wiki"}, args...), strings.NewReader(stdin), &out)
		return out.String(), err
	}
	ok := func(stdin, want string, args ...string) {
		t.Helper()
		if got, err := buro(stdin, args...); err != nil || got != want {
			t.Fatalf("%q = %q, %v\nwant %q", args, got, err, want)
		}
	}
	fails := func(stdin, want string, args ...string) {
		t.Helper()
		if got, err := buro(stdin, args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q = %q, %v; want error %q", args, got, err, want)
		}
	}
	ok("", "P\n", "list")
	ok("", "P version 3, 73 characters\nT (72)\n  A (51)\n    A sub (14)\n  B (8)\n", "toc", "P")
	ok("", "### A sub\n\na2\n\n", "show", "P", "a", "SUB")
	ok("", "P [A]: # not a heading\n", "search", "NOT", "heading")
	ok("", "no matches\n", "search", "a1", "b1")
	fails("", "no section", "show", "P", "zzz")
	fails("", "not found", "show", "Q")
	fails("", "not found", "append", "Q")
	fails("", "standard input is empty", "append", "P")

	ok("a3\n", "saved P version 4\n", "append", "P", "A sub")
	ok("", "### A sub\n\na2\n\na3\n\n", "show", "P", "A sub")
	ok("end\n", "saved P version 5\n", "append", "P", "-m", "why")
	if got := normalize(f.pages["P"].Text); got != strings.Replace(strings.TrimSpace(page), "a2\n", "a2\n\na3\n", 1)+"\n\nend" {
		t.Errorf("text = %q", got)
	}

	fails("x", "-base 5", "put", "P")
	fails("x", "-base 5", "put", "P", "-base", "4")
	ok("x", "saved P version 6\n", "put", "P", "-base", "5")
	ok("# N\n", "saved N version 1\n", "put", "N", "-parent", "P")
	f.race = true
	fails("y", "changed by someone else", "append", "P")
	if f.pages["P"].Text != "x\r\n" {
		t.Errorf("overwritten: %q", f.pages["P"].Text)
	}
}

func TestSectionsFences(t *testing.T) {
	src := "# A\n~~~\n# x\n```\n# y\n~~~\n## B\n````\n```\n# z\n````\n# C"
	var got []string
	for _, s := range sections(strings.Split(src, "\n")) {
		got = append(got, s.name)
	}
	if strings.Join(got, ",") != "A,B,C" {
		t.Errorf("sections = %v", got)
	}
}
