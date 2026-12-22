// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package redmine

import (
	"strings"
	"testing"
	"time"
)

// 7.0.3 #44623: include で取り込んだページの見出しにはセクション編集リンクを付けず、番号も進めない。
func TestSectionEditLinksSkipIncludedHeadings(t *testing.T) {
	e := newTestEnv(t)
	r, st := e.renderer(t, "admin", "ecookbook", "common_mark")
	r.Store = includeTextStore{DBStore: st, text: "## Included\n\nincluded *text*"}
	for name, src := range map[string]string{
		"direct":   "# Wiki\n\n## A\n\n{{include(Another_page)}}\n\n## B\n",
		"collapse": "# Wiki\n\n## A\n\n{{collapse(More)\n{{include(Another_page)}}\n}}\n\n## B\n",
	} {
		got := string(r.Textilizable(src, Options{EditSectionLinks: &EditSectionLinks{ProjectID: "1", ID: "Test"}}))
		if strings.Contains(got, "\x00") {
			t.Errorf("%s: placeholder left in the output: %q", name, got)
		}
		if n := strings.Count(got, "<em>text</em>"); n != 1 {
			t.Errorf("%s: included text rendered %d times", name, n)
		}
		if n := strings.Count(got, "/edit?section="); n != 2 {
			t.Errorf("%s: %d section edit links, want 2:\n%s", name, n, got)
		}
		b := strings.Index(got, `id="section-3"`)
		if b < 0 || b < strings.Index(got, "Included") || b > strings.Index(got, ">B<") {
			t.Errorf("%s: section 3 should be B:\n%s", name, got)
		}
	}
	if r.hiddenMacros != nil {
		t.Error("hiddenMacros left after rendering")
	}
}

// 7.0.4 #44718: 引用符を含む見出しのアンカーに実体参照の断片が残らず、目次の項目はエスケープされる。
func TestHeadingAnchorWithQuotes(t *testing.T) {
	e := newTestEnv(t)
	r, _ := e.renderer(t, "admin", "ecookbook", "common_mark")
	got := string(r.Textilizable("{{toc}}\n\n# It's \"quoted\" & more\n", Options{}))
	for _, want := range []string{`<a name="Its-quoted-amp-more"></a>`, `<a href="#Its-quoted-amp-more">It&#39;s &quot;quoted&quot; &amp; more</a>`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// 引数の分割は長い入力でも線形時間で終わる。
func TestSplitMacroArgsIsLinear(t *testing.T) {
	in := strings.Repeat(`a , "b,`, 200_000)
	start := time.Now()
	splitMacroArgs(in)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("splitMacroArgs took %s", d)
	}
}
