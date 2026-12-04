// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"
)

// TestWindowsNativeTargetGrammar checks native Windows target forms and ambiguous names.
func TestWindowsNativeTargetGrammar(t *testing.T) {
	for _, dir := range []string{`C:\work`, `D:\work`} {
		g := grammar{windows: true, workingDir: func() (string, error) { return dir, nil }}
		for input, want := range map[string]string{
			`D:\data`: `D:\data`,
			`D:/data`: `D:\data`,
			`\data`:   dir[:2] + `\data`,
			`/data`:   dir[:2] + `\data`,
		} {
			got, err := g.read(input)
			if err != nil || got.local != want {
				t.Errorf("read %q in %q = %q, %v, want %q", input, dir, got.local, err, want)
			}
		}
		for suffix, want := range map[string]string{"data": dir + `\data`, "": dir} {
			input := "D:" + suffix
			got, err := g.read(input)
			if dir[0] == 'C' {
				if err == nil {
					t.Errorf("read %q in %q accepted a different drive's relative path", input, dir)
				}
			} else if err != nil || got.local != want {
				t.Errorf("read %q in %q = %q, %v, want %q", input, dir, got.local, err, want)
			}
		}
		for _, input := range []string{
			`\\?\D:\data`, `//./D:/data`, `D:\file:stream`, `D:\NUL.txt`,
			`D:\data.\..\safe`, `D:\work\bad?\..\item`, `D:\data `, `file:///D:/AUX.txt`,
			`file:///D:/work/bad?view=full/../item`,
		} {
			if _, err := g.read(input); err == nil {
				t.Errorf("read %q accepted an ambiguous Windows name", input)
			}
		}
		for _, input := range []string{
			`file:///D:/work/bad?sig=SECRET/../item`,
			`file:///D:/NUL.txt/a?sig=SECRET`,
		} {
			if _, err := g.read(input); err == nil || err.Error() != signatureRefusal {
				t.Errorf("read signed file URI = %v, want %q", err, signatureRefusal)
			}
		}

		const key = `data\NUL.txt:file.`
		got, err := g.read("bucket:" + key)
		if err != nil || got.form != formHeadRest || got.tail != key {
			t.Errorf("read Bucket operand = %+v, %v, want literal key %q", got, err, key)
		}
	}
}
