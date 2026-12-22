// SPDX-License-Identifier: GPL-2.0-or-later
// Copyright (C) 2026 mikuta0407 and Buropher contributors

package textile

import "testing"

func TestSanitizeStylesValues(t *testing.T) {
	for in, want := range map[string]string{
		"width:1.5rem":                   "width:1.5rem",
		"margin:10pt 2em 0 5%":           "margin:10pt 2em 0 5%",
		"color:#fff;position:absolute":   "color:#fff",
		"color:red blue":                 "color:red blue",
		"width:10px#fff":                 "",
		"background:url(http://x/)":      "",
		"color: red ;font-size: 12px":    "color: red;font-size: 12px",
		"float:left;width:expression(1)": "float:left",
	} {
		if got := sanitizeStyles(in); got != want {
			t.Errorf("sanitizeStyles(%q) = %q, want %q", in, got, want)
		}
	}
}
