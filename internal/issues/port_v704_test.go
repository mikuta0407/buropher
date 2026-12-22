// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package issues

import "testing"

// 7.0.4 #44768: 一度指定した is_private は、後の代入（トラッカーの変更など）で既定値に戻らない。
func TestV704PrivateByDefaultKeepsSpecifiedValue(t *testing.T) {
	c := setup(t)
	c.exec(`UPDATE trackers SET private_by_default = ? WHERE id IN (1, 2)`, true)
	e, u := c.as(2).env(), c.user(2)
	iss, err := e.NewBlank(c.ctx)
	c.must(err)
	c.must(e.SafeAssign(c.ctx, iss, Params{"project_id": "1", "tracker_id": "1", "is_private": "0"}, u))
	c.must(e.SafeAssign(c.ctx, iss, Params{"tracker_id": "2", "subject": "x"}, u))
	if iss.IsPrivate {
		t.Error("the specified value should be kept")
	}
}

// 7.0.4 #33744: assigned_to_id が null なら担当者を外す。
func TestV704NullAssigneeClearsAssignee(t *testing.T) {
	c := setup(t)
	e, u := c.as(2).env(), c.user(2)
	iss := c.issue(1)
	iss.AssignedToID = ptrInt64(2)
	c.must(e.SafeAssign(c.ctx, iss, Params{"subject": "x"}, u))
	if iss.AssignedToID == nil {
		t.Fatal("assignee cleared without assigned_to_id")
	}
	c.must(e.SafeAssign(c.ctx, iss, Params{"assigned_to_id": nil}, u))
	if iss.AssignedToID != nil {
		t.Errorf("assigned_to_id = %d, want nil", *iss.AssignedToID)
	}
}

// 7.0.3 #44680: 作成時に、自動ウォッチを有効にしている担当者をウォッチャーにする。
func TestV704CreateAddsAssigneeAsWatcher(t *testing.T) {
	for _, tc := range []struct {
		option string
		want   bool
	}{{`["issue_assigned_to_me"]`, true}, {`[]`, false}} {
		c := setup(t)
		c.setAutoWatchOn(1, `[]`)
		c.setAutoWatchOn(2, tc.option)
		e := c.as(1).env()
		iss, err := e.NewBlank(c.ctx)
		c.must(err)
		c.must(e.SafeAssign(c.ctx, iss, Params{"project_id": "1", "tracker_id": "1", "subject": "x", "priority_id": "5", "assigned_to_id": "2"}, c.user(1)))
		iss.AuthorID = 1
		c.saveOK(e, iss)
		if w, err := e.WatchedBy(c.ctx, c.issue(iss.ID), c.user(2)); err != nil || w != tc.want {
			t.Errorf("%s: assignee watching = %v (err=%v), want %v", tc.option, w, err, tc.want)
		}
	}
}
