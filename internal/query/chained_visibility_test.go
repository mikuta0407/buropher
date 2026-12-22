// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package query

import (
	"slices"
	"testing"
)

// 見えないカスタムフィールドは、連鎖フィルタ（cf_X.cf_Y）にも合計にも使えない（7.0.4 #44794 相当）。
func TestChainedCustomFieldFilterRespectsVisibility(t *testing.T) {
	forEachDB(t, func(t *testing.T, tdb *testDB) {
		through := genCFC(t, tdb, "issue", "user", 1, true, true, true)
		hidden := genCFC(t, tdb, "user", "string", 2, true, true, false)
		addCVC(tdb, "issue", 1, through, "2")
		addCVC(tdb, "principal", 2, hidden, "secret")
		name := "cf_" + itoa(through) + ".cf_" + itoa(hidden)
		for _, tc := range []struct {
			user int64
			want bool
		}{{1, true}, {2, false}, {0, false}} {
			q := tdb.newQuery(tc.user, KindIssue, 0)
			af, err := q.AvailableFilters(ctxC())
			if err != nil {
				t.Fatal(err)
			}
			if got := af.Get(name) != nil; got != tc.want {
				t.Errorf("user %d: filter available = %v, want %v", tc.user, got, tc.want)
			}
		}
	})
}

// ロール限定のバージョンのフィールドは、そのロールを持つプロジェクトの値だけが連鎖フィルタの対象になる。
func TestChainedVersionFieldFilterIsScopedByProject(t *testing.T) {
	forEachDB(t, func(t *testing.T, tdb *testDB) {
		through := genCFC(t, tdb, "issue", "version", 1, true, true, true)
		limited := genCFC(t, tdb, "version", "string", 2, true, true, false)
		// jsmith はプロジェクト 1 でロール 1、プロジェクト 2 でロール 2。バージョン 2 はプロジェクト 1、5 はプロジェクト 5
		tdb.exec(`INSERT INTO custom_fields_roles (custom_field_id, role_id) VALUES (?, 2)`, limited)
		addCVC(tdb, "issue", 1, through, "2")
		addCVC(tdb, "version", 2, limited, "secret")
		ids := func(user int64) []int64 {
			q := tdb.newQuery(user, KindIssue, 0)
			q.Filters = NewFilters()
			if err := q.AddFilter(ctxC(), "cf_"+itoa(through)+".cf_"+itoa(limited), "=", []string{"secret"}); err != nil {
				t.Fatal(err)
			}
			got, err := q.IDs(ctxC(), ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		if got := ids(1); !slices.Equal(got, []int64{1}) {
			t.Errorf("admin: %v, want [1]", got)
		}
		if got := ids(2); len(got) != 0 {
			t.Errorf("jsmith: %v, want none", got)
		}
		tdb.exec(`UPDATE custom_fields_roles SET role_id = 1 WHERE custom_field_id = ?`, limited)
		if got := ids(2); !slices.Equal(got, []int64{1}) {
			t.Errorf("jsmith with the role: %v, want [1]", got)
		}
	})
}
