// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// skillText は Claude Code の skill。
//
//go:embed skill/SKILL.md
var skillText string

const (
	skillFile = "SKILL.md"
	// skillSum は最後に書き出した内容のハッシュ。手で直したファイルを上書きしないために使う。
	skillSum = ".installed.sha256"
)

func skillDir() (string, error) {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "skills", "buro"), nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".claude", "skills", "buro"), err
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// skill は "skill show" と "skill install"。サーバーの設定は要らない。
func skill(cmd, dir string, force bool, out io.Writer) error {
	if cmd == "show" {
		_, err := io.WriteString(out, skillText)
		return err
	}
	if dir == "" {
		var err error
		if dir, err = skillDir(); err != nil {
			return err
		}
	}
	path, sumPath := filepath.Join(dir, skillFile), filepath.Join(dir, skillSum)
	old, err := os.ReadFile(path) //nolint:gosec // 利用者が指定した場所
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case string(old) == skillText:
	default:
		last, err := os.ReadFile(sumPath) //nolint:gosec // 同上
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if strings.TrimSpace(string(last)) == sum(string(old)) {
			break
		}
		if !force {
			return fmt.Errorf("%s was changed by hand; compare it with \"buro skill show\", then use -force to replace it (the old file is kept as %s.bak)", path, skillFile)
		}
		if err := os.WriteFile(path+".bak", old, 0o644); err != nil { //nolint:gosec // 秘密ではない
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // 同上
		return err
	}
	if err := os.WriteFile(path, []byte(skillText), 0o644); err != nil { //nolint:gosec // 同上
		return err
	}
	if err := os.WriteFile(sumPath, []byte(sum(skillText)+"\n"), 0o644); err != nil { //nolint:gosec // 同上
		return err
	}
	fmt.Fprintf(out, "installed %s\n", path)
	return nil
}
