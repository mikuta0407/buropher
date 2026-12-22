// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

type wikiPage struct {
	Title   string `json:"title"`
	Text    string `json:"text"`
	Version int    `json:"version"`
}

func (a *app) wikiPath(title string) string {
	return "/projects/" + url.PathEscape(a.o.project) + "/wiki/" + url.PathEscape(title) + ".json"
}

func (a *app) wikiGet(ctx context.Context, title string) (*wikiPage, error) {
	var r struct {
		Page wikiPage `json:"wiki_page"`
	}
	if err := a.c.do(ctx, http.MethodGet, a.wikiPath(title), nil, nil, &r); err != nil {
		return nil, fmt.Errorf("wiki page %q: %w", title, err)
	}
	r.Page.Text = strings.ReplaceAll(r.Page.Text, "\r\n", "\n")
	return &r.Page, nil
}

// wikiPut は保存して読み直す。version は読んだときの版（0 なら新規）で、その後に変わっていればサーバーが 409 を返す。
func (a *app) wikiPut(ctx context.Context, title, text string, version int) error {
	page := map[string]any{"text": text, "comments": a.o.note}
	if version > 0 {
		page["version"] = version
	}
	if a.o.parent != "" {
		page["parent"] = map[string]any{"title": a.o.parent}
	}
	if err := a.c.do(ctx, http.MethodPut, a.wikiPath(title), nil, map[string]any{"wiki_page": page}, nil); err != nil {
		if errors.Is(err, errConflict) {
			return fmt.Errorf("wiki page %q was changed by someone else; read it again", title)
		}
		return err
	}
	saved, err := a.wikiGet(ctx, title)
	if err != nil {
		return fmt.Errorf("saved, but reading it back failed: %w", err)
	}
	if normalize(saved.Text) != normalize(text) {
		return fmt.Errorf("wiki page %q: the stored text differs from what was sent", title)
	}
	fmt.Fprintf(a.out, "saved %s version %d\n", saved.Title, saved.Version)
	return nil
}

func (a *app) wikiTitles(ctx context.Context) ([]string, error) {
	var r struct {
		Pages []wikiPage `json:"wiki_pages"`
	}
	if err := a.c.do(ctx, http.MethodGet, "/projects/"+url.PathEscape(a.o.project)+"/wiki/index.json", nil, nil, &r); err != nil {
		return nil, err
	}
	var titles []string
	for _, p := range r.Pages {
		titles = append(titles, p.Title)
	}
	slices.Sort(titles)
	return titles, nil
}

// section は見出しと、同じか上の階層の次の見出しまでの行の範囲。
type section struct {
	start, end, level int
	name              string
}

var (
	headingRe = regexp.MustCompile(`^(#{1,6})\s+(.*)`)
	fenceRe   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)")
)

// sections は Markdown の見出しを返す。コードブロックの中の # は見出しではない。
func sections(lines []string) []section {
	var out []section
	fence := ""
	for i, line := range lines {
		if m := fenceRe.FindStringSubmatch(line); m != nil {
			switch {
			case fence == "":
				fence = m[1]
			case m[1][0] == fence[0] && len(m[1]) >= len(fence) && strings.TrimSpace(m[2]) == "":
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		if m := headingRe.FindStringSubmatch(line); m != nil {
			out = append(out, section{start: i, end: len(lines), level: len(m[1]), name: strings.TrimSpace(m[2])})
		}
	}
	for i := range out {
		for _, next := range out[i+1:] {
			if next.level <= out[i].level {
				out[i].end = next.start
				break
			}
		}
	}
	return out
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// wiki は "wiki" のサブコマンド。
func (a *app) wiki(ctx context.Context, cmd string, args []string) error {
	if err := a.needProject(); err != nil {
		return err
	}
	switch cmd {
	case "list":
		titles, err := a.wikiTitles(ctx)
		if err != nil {
			return err
		}
		for _, t := range titles {
			fmt.Fprintln(a.out, t)
		}
		return nil
	case "search":
		return a.wikiSearch(ctx, args)
	case "put":
		return a.wikiReplace(ctx, args[0])
	}
	page, err := a.wikiGet(ctx, args[0])
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(page.Text, "\n"), "\n")
	secs := sections(lines)
	want := strings.Join(args[1:], " ")
	switch cmd {
	case "toc":
		fmt.Fprintf(a.out, "%s version %d, %d characters\n", page.Title, page.Version, utf8.RuneCountInString(page.Text))
		for _, s := range secs {
			fmt.Fprintf(a.out, "%s%s (%d)\n", strings.Repeat("  ", s.level-1), s.name,
				utf8.RuneCountInString(strings.Join(lines[s.start:s.end], "\n")))
		}
		return nil
	case "show":
		if want == "" {
			fmt.Fprintln(a.out, strings.Join(lines, "\n"))
			return nil
		}
		last := -1
		for _, s := range secs {
			if s.start >= last && containsFold(s.name, want) { // 出した節の中の節は繰り返さない
				fmt.Fprintf(a.out, "%s\n\n", strings.TrimRight(strings.Join(lines[s.start:s.end], "\n"), "\n"))
				last = s.end
			}
		}
		if last < 0 {
			return fmt.Errorf("no section of %q matches %q (see: buro wiki toc)", page.Title, want)
		}
		return nil
	}
	// append
	end := len(lines)
	if want != "" {
		i := slices.IndexFunc(secs, func(s section) bool { return containsFold(s.name, want) })
		if i < 0 {
			return fmt.Errorf("no section of %q matches %q (see: buro wiki toc)", page.Title, want)
		}
		end = secs[i].end
	}
	text, err := a.text("-")
	if err != nil {
		return err
	}
	body := strings.TrimRight(strings.Join(lines[:end], "\n"), "\n") + "\n\n" + strings.Trim(text, "\n") + "\n"
	if end < len(lines) {
		body += "\n" + strings.Join(lines[end:], "\n") + "\n"
	}
	return a.wikiPut(ctx, page.Title, body, page.Version)
}

func (a *app) wikiReplace(ctx context.Context, title string) error {
	page, err := a.wikiGet(ctx, title)
	switch {
	case errors.Is(err, errNotFound):
		if a.set["base"] {
			return err
		}
		page = &wikiPage{Title: title}
	case err != nil:
		return err
	case a.o.base != page.Version:
		return fmt.Errorf("wiki page %q exists at version %d; read it, then pass -base %d to replace it", page.Title, page.Version, page.Version)
	}
	text, err := a.text("-")
	if err != nil {
		return err
	}
	return a.wikiPut(ctx, page.Title, strings.Trim(text, "\n")+"\n", page.Version)
}

// wikiSearch は全ページから、すべての語を含む行を探す。
func (a *app) wikiSearch(ctx context.Context, words []string) error {
	titles, err := a.wikiTitles(ctx)
	if err != nil {
		return err
	}
	pages, errs := make([]*wikiPage, len(titles)), make([]error, len(titles))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, t := range titles {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			pages[i], errs[i] = a.wikiGet(ctx, t)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	found := false
	for _, p := range pages {
		lines := strings.Split(p.Text, "\n")
		secs, head := sections(lines), ""
		for i, line := range lines {
			if len(secs) > 0 && secs[0].start == i {
				head, secs = secs[0].name, secs[1:]
			}
			if slices.ContainsFunc(words, func(w string) bool { return !containsFold(line, w) }) {
				continue
			}
			found = true
			fmt.Fprintf(a.out, "%s [%s]: %s\n", p.Title, cut(head, 50), cut(strings.TrimSpace(line), 200))
		}
	}
	if !found {
		fmt.Fprintln(a.out, "no matches")
	}
	return nil
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
