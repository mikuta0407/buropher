// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("BURO_CONFIG", filepath.Join(home, "none.json")) // サーバーの設定が無くても使える
	t.Setenv("BURO_URL", "")
	t.Setenv("BURO_API_KEY", "")
	path := filepath.Join(home, "skills", "buro", "SKILL.md")
	install := func(args ...string) error {
		return run(t.Context(), append([]string{"skill", "install"}, args...), strings.NewReader(""), new(strings.Builder))
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := install(); err != nil || read(path) != skillText {
			t.Fatalf("install: %v", err)
		}
	}
	// 前の版の buro が書き出したままなら更新する
	write(path, "old version")
	write(filepath.Join(filepath.Dir(path), skillSum), sum("old version")+"\n")
	if err := install(); err != nil || read(path) != skillText {
		t.Fatalf("upgrade: %v", err)
	}
	// 手で直したものは -force がなければ残す
	write(path, "edited")
	if err := install(); err == nil || read(path) != "edited" {
		t.Fatalf("edited file: %v, %q", err, read(path))
	}
	if err := install("-force"); err != nil || read(path) != skillText || read(path+".bak") != "edited" {
		t.Fatalf("force: %v", err)
	}
	dir := filepath.Join(home, "other")
	if err := install("-dir", dir); err != nil || read(filepath.Join(dir, "SKILL.md")) != skillText {
		t.Fatalf("dir: %v", err)
	}
}
