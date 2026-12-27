// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package handler

// ワークスペースで、チケットの説明（Markdown）を見出しごとの欄に分ける。
// 欄はデータベースには持たず、説明の本文だけを正とする。

import (
	"errors"
	"regexp"
	"strings"
)

// descSection は説明の 1 つの欄。全ての欄の Text をつなぐと元の説明に戻る。
type descSection struct {
	Title string // 見出し（先頭の、見出しより前の部分は空）
	Text  string // 見出しの行を含む元の文字列
	tasks []int  // Text の中の "[ ]" の 2 文字目（印）の位置
	done  int
}

var (
	descHeadingRe = regexp.MustCompile(`^ {0,3}#{1,2}[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$`)
	descFenceRe   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
	descTaskRe    = regexp.MustCompile(`^[ \t]*(?:>[ \t]*)*(?:[-*+]|\d{1,9}[.)])[ \t]+\[([ xX])\][ \t]`)
	// 参照リンクと脚注の定義は、欄をまたいで使われる
	descRefRe = regexp.MustCompile(`(?m)^ {0,3}\[[^\]\r\n]+\]:`)
)

var errDescSection = errors.New("no such section")

// splitDescription は説明をレベル 1〜2 の見出しで分ける。分けると表示が変わる書き方があるときは分けない。
func splitDescription(text string, markdown bool) []*descSection {
	split := markdown && !descRefRe.MatchString(text)
	cur := &descSection{}
	out := []*descSection{cur}
	fence, block := "", ""
	for _, line := range strings.SplitAfter(text, "\n") {
		bare := strings.TrimRight(line, "\r\n")
		m := descFenceRe.FindStringSubmatch(bare)
		switch {
		case !markdown:
		case fence != "":
			if m != nil && strings.HasPrefix(m[1], fence) && strings.TrimSpace(m[2]) == "" {
				fence = ""
			}
		case block != "":
			if strings.Contains(bare, block) {
				block = ""
			}
		case m != nil && (m[1][0] == '~' || !strings.Contains(m[2], "`")):
			fence = m[1]
		case descOpensBlock(bare) != "":
			block = descOpensBlock(bare)
		default:
			if h := descHeadingRe.FindStringSubmatch(bare); h != nil && split {
				cur = &descSection{Title: h[1]}
				out = append(out, cur)
			} else if t := descTaskRe.FindStringSubmatchIndex(bare + " "); t != nil {
				cur.tasks = append(cur.tasks, len(cur.Text)+t[2])
				if bare[t[2]] != ' ' {
					cur.done++
				}
			}
		}
		cur.Text += line
	}
	if len(out) > 1 && strings.TrimSpace(out[0].Text) == "" {
		// 見出しより前が空なら、次の欄に含める
		out[1].Text = out[0].Text + out[1].Text
		for i := range out[1].tasks {
			out[1].tasks[i] += len(out[0].Text)
		}
		out = out[1:]
	}
	return out
}

// descOpensBlock は、行をまたぐブロック（マクロ・HTML）の始まりなら終わりの印を返す。
func descOpensBlock(line string) string {
	for _, p := range [][2]string{{"{{", "}}"}, {"<pre", "</pre>"}, {"<!--", "-->"}} {
		if i := strings.LastIndex(line, p[0]); i >= 0 && !strings.Contains(line[i:], p[1]) {
			return p[1]
		}
	}
	return ""
}

func joinSections(ss []*descSection) string {
	var b strings.Builder
	for _, s := range ss {
		b.WriteString(s.Text)
	}
	return b.String()
}

// setDescTask は i 番目の欄の n 番目のチェックを変える。
func setDescTask(ss []*descSection, i, n int, on bool) (string, error) {
	if i < 0 || i >= len(ss) || n < 0 || n >= len(ss[i].tasks) {
		return "", errDescSection
	}
	mark := " "
	if on {
		mark = "x"
	}
	p := ss[i].tasks[n]
	ss[i].Text = ss[i].Text[:p] + mark + ss[i].Text[p+1:]
	return joinSections(ss), nil
}

// setDescSection は i 番目の欄を text に置き換える。i が欄の数と同じなら末尾に足す。
func setDescSection(ss []*descSection, i int, text string) (string, error) {
	if i < 0 || i > len(ss) {
		return "", errDescSection
	}
	nl := "\n"
	if strings.Contains(joinSections(ss), "\r\n") {
		nl = "\r\n"
	}
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), " \t\n")
	text = strings.ReplaceAll(text, "\n", nl)
	if i == len(ss) {
		if text == "" {
			return joinSections(ss), nil
		}
		before := strings.TrimRight(joinSections(ss), " \t\r\n")
		if before != "" {
			before += nl + nl
		}
		return before + text, nil
	}
	if text != "" && i < len(ss)-1 {
		text += nl + nl
	}
	ss[i].Text = text
	return joinSections(ss), nil
}
