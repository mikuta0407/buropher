// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package handler

import (
	"strings"
	"testing"
)

func TestSplitDescription(t *testing.T) {
	text := "はじめ\r\n- [x] a\r\n\r\n## 受け入れ条件\r\n\r\n- [ ] b\r\n  1. [X] c\r\n- [ ]\r\n- []\r\n```\r\n## not a heading\r\n- [ ] no\r\n```\r\n" +
		"{{collapse\r\n## inside\r\n}}\r\n### 小見出し\r\n# まとめ #\r\n終わり"
	ss := splitDescription(text, true)
	if len(ss) != 3 || ss[0].Title != "" || ss[1].Title != "受け入れ条件" || ss[2].Title != "まとめ" {
		t.Fatalf("sections = %+v", ss)
	}
	if joinSections(ss) != text {
		t.Error("the sections do not add up to the text")
	}
	if len(ss[0].tasks) != 1 || ss[0].done != 1 || len(ss[1].tasks) != 3 || ss[1].done != 1 {
		t.Errorf("tasks = %v %v", ss[0], ss[1])
	}
	got, err := setDescTask(ss, 1, 0, true)
	if err != nil || got != strings.Replace(text, "- [ ] b", "- [x] b", 1) {
		t.Errorf("toggle = %q %v", got, err)
	}
	if _, err := setDescTask(ss, 1, 9, true); err == nil {
		t.Error("toggled a missing task")
	}
	if got, _ := setDescSection(splitDescription(text, true), 1, "## 条件\n- [ ] z\n\n\n"); !strings.Contains(got, "\r\n\r\n## 条件\r\n- [ ] z\r\n\r\n# まとめ #") {
		t.Errorf("replace = %q", got)
	}
	if got, _ := setDescSection(splitDescription("a\n", true), 1, "## 計画\nb"); got != "a\n\n## 計画\nb" {
		t.Errorf("append = %q", got)
	}
	if got, _ := setDescSection(splitDescription("", true), 0, "x\n"); got != "x" {
		t.Errorf("first = %q", got)
	}

	// 分けない場合
	for _, s := range []string{"[a][x]\n\n## b\n\n[x]: http://example.com", "## a\n\n注[^1]\n\n[^1]: b"} {
		if n := len(splitDescription(s, true)); n != 1 {
			t.Errorf("%q: %d sections", s, n)
		}
	}
	if n := len(splitDescription("## a\n## b", false)); n != 1 {
		t.Errorf("not markdown: %d sections", n)
	}
	// 先頭の空行は最初の欄に含める
	if ss := splitDescription("\n\n## a\n- [ ] b", true); len(ss) != 1 || ss[0].Text[ss[0].tasks[0]] != ' ' {
		t.Errorf("leading blank lines: %+v", ss)
	}
}
