// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// config は設定ファイル（既定 ~/.config/buro/config.json）。環境変数が優先する。
type config struct {
	URL    string `json:"url"`
	APIKey string `json:"api_key"`
	// Projects はディレクトリ → プロジェクト識別子。カレントディレクトリに最も近いものを使う。
	Projects map[string]string `json:"projects"`
	// PRField / AutoCloseField は PR の URL と「マージで完了」を入れるカスタムフィールドの名前。
	PRField        string `json:"pr_field"`
	AutoCloseField string `json:"auto_close_field"`
	// StartStatus / DoneStatus は start / done コマンドで設定するステータスの名前。
	StartStatus string `json:"start_status"`
	DoneStatus  string `json:"done_status"`
}

func configPath() (string, error) {
	if p := os.Getenv("BURO_CONFIG"); p != "" {
		return p, nil
	}
	// macOS でも ~/.config に揃える
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "buro", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "buro", "config.json"), nil
}

func loadConfig() (*config, error) {
	cfg := &config{PRField: "PR", AutoCloseField: "マージで完了", StartStatus: "作業中", DoneStatus: "完了"}
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path) //nolint:gosec // 利用者自身の設定ファイル
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, cfg); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if st, err := os.Stat(path); err == nil && runtime.GOOS != "windows" && cfg.APIKey != "" && st.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("%s contains an API key and must not be readable by others: chmod 600 %s", path, path)
		}
	}
	if v := os.Getenv("BURO_URL"); v != "" {
		cfg.URL = v
	}
	if v := os.Getenv("BURO_API_KEY"); v != "" {
		cfg.APIKey = v
	}
	if cfg.URL == "" || cfg.APIKey == "" {
		return nil, fmt.Errorf("set url and api_key in %s (or BURO_URL and BURO_API_KEY)", path)
	}
	return cfg, nil
}

// projectFor は dir に対応するプロジェクト（BURO_PROJECT、なければ最も長く一致するディレクトリの設定）。
func (c *config) projectFor(dir string) string {
	if v := os.Getenv("BURO_PROJECT"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	best, found := -1, ""
	for d, p := range c.Projects {
		if d == "~" || strings.HasPrefix(d, "~/") {
			d = filepath.Join(home, strings.TrimPrefix(d, "~"))
		}
		d = filepath.Clean(d)
		if dir == d || strings.HasPrefix(dir, strings.TrimSuffix(d, string(filepath.Separator))+string(filepath.Separator)) {
			if len(d) > best {
				best, found = len(d), p
			}
		}
	}
	return found
}
