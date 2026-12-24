// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import "testing"

func TestFoldOwn(t *testing.T) {
	figures := func(label string, minimum int64) OwnFigures {
		measure := Measure{Objects: 1, Bytes: 10}
		return OwnFigures{Measure: measure, Classes: []OwnClass{{Label: label, Minimum: minimum, Measure: measure}}}
	}
	for _, test := range []struct {
		name    string
		own     OwnFigures
		classes int
		ok      bool
	}{
		{"the same class", figures("STANDARD", 0), 1, true},
		{"another class", figures("GLACIER", 0), 2, true},
		{"the class at another minimum", figures("STANDARD", 128), 0, false},
	} {
		sum, ok := FoldOwn(figures("STANDARD", 0), test.own)
		if ok != test.ok || len(sum.Classes) != test.classes || ok && sum.Objects != 2 {
			t.Errorf("%s: %+v, %t", test.name, sum, ok)
		}
	}
}
