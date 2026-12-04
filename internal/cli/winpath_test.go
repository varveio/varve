// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"testing"
)

// windowsGrammar reads targets as Windows does, on any host.
func windowsGrammar() grammar {
	return grammar{windows: true, workingDir: func() (string, error) { return `C:\Users\dana`, nil }}
}

func TestWindowsTargets(t *testing.T) {
	for word, want := range map[string]string{
		`C:\work\child`:      `C:\work\child`,
		`c:/work/./x/../y\\`: `C:\work\y`,
		`child`:              `C:\Users\dana\child`,
		`c:child`:            `C:\Users\dana\child`,
		`\top`:               `C:\top`,
		`\\Server\Share\a`:   `\\Server\Share\a`,
		`//server/share/a/b`: `\\server\share\a\b`,
	} {
		got, err := windowsGrammar().read(word)
		if err != nil || got.form != formLocal || got.local != want {
			t.Errorf("read(%q) = %+v, %v; want the local path %q", word, got, err, want)
		}
	}

	var usage *usageError
	if _, err := windowsGrammar().read(`d:child`); !errors.As(err, &usage) {
		t.Errorf("read(d:child) = %v, want a mistake: the current folder of D: is not known", err)
	}
	for _, word := range []string{`\\server`, `\\server\`, "//server", `\\`} {
		if got, err := windowsGrammar().read(word); !errors.As(err, &usage) {
			t.Errorf("read(%q) = %+v, %v; want a mistake: a network path with no share", word, got, err)
		}
	}
}

func TestFileURINeedsAnAbsolutePath(t *testing.T) {
	var usage *usageError
	if _, err := unixGrammar().read("file://relative/path"); !errors.As(err, &usage) {
		t.Errorf("read(file://relative/path) = %v, want a mistake", err)
	}

	got, err := unixGrammar().read("file:///abs/./path/")
	if err != nil || got.local != "/abs/path" {
		t.Errorf("read(file:///abs/./path/) = %+v, %v; want /abs/path", got, err)
	}
	got, err = windowsGrammar().read("file:///c:/work/x")
	if err != nil || got.local != `C:\work\x` {
		t.Errorf("read(file:///c:/work/x) on Windows = %+v, %v; want C:\\work\\x", got, err)
	}
}

func TestWindowsPathMap(t *testing.T) {
	entries, err := parsePathMap(windowsGrammar(), `c:\work=archive:base/,\\Server\Share\data=work:`)
	if err != nil {
		t.Fatal(err)
	}

	for typed, want := range map[string]string{
		`C:\work\child\x`:       "archive:base/child/x",
		`C:\work`:               "archive:base/",
		`\\server\share\data\a`: "work:a",
	} {
		local, err := windowsGrammar().read(typed)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := entries.apply(local.local); !ok || got != want {
			t.Errorf("apply(%q) = %q, %v; want %q", local.local, got, ok, want)
		}
	}
	if got, ok := entries.apply(`C:\workshop`); ok {
		t.Errorf(`apply(C:\workshop) = %q, want no entry`, got)
	}
}

// TestWindowsPathMapTwice checks that a LOCAL given twice is a mistake
// when the two differ only in the case of the volume, as containment
// takes them for one folder.
func TestWindowsPathMapTwice(t *testing.T) {
	for _, value := range []string{
		`\\Server\Share\data=work:,\\server\share\data=archive:`,
		`C:\work=work:,c:\work\=archive:`,
	} {
		var usage *usageError
		if _, err := parsePathMap(windowsGrammar(), value); !errors.As(err, &usage) {
			t.Errorf("parsePathMap(%q) = %v, want a mistake: one folder given twice", value, err)
		}
	}
}

// TestUnderWindowsMachine checks containment of a machine's paths as
// placing does it, from any host: the path of a target spelled as
// cleanMachinePath leaves it, then compared with a mount as that mount's
// machine spells paths. On Windows the volume is compared without case,
// the rest by whole components, and what follows is joined by "/".
func TestUnderWindowsMachine(t *testing.T) {
	for _, c := range []struct{ base, path, rest string }{
		{`C:\work`, `c:\work\a\b`, "a/b"},
		{`C:\`, `C:\a`, "a"},
		{`\\Server\Share`, `\\server\share\x\y`, "x/y"},
		{`\\Server\Share\`, "//server/share/child", "child"},
		{"/mnt/work", "/mnt/work/a", "a"},
		{"/mnt/work", "//mnt/work/a", "a"},
	} {
		if rest, ok := placeUnder(c.base, cleanMachinePath(c.path)); !ok || rest != c.rest {
			t.Errorf("placeUnder(%q, %q) = %q, %v; want %q", c.base, c.path, rest, ok, c.rest)
		}
	}
	for _, c := range [][2]string{{`C:\work`, `C:\workshop`}, {`C:\work`, `D:\work\a`}, {`\\a\b`, `\\a\c\d`}, {"/mnt", `C:\mnt`}, {"/", `C:\x`}, {`\\a\b`, "//a"}} {
		if rest, ok := placeUnder(c[0], cleanMachinePath(c[1])); ok {
			t.Errorf("placeUnder(%q, %q) = %q, want not under", c[0], c[1], rest)
		}
	}
}

func TestMachineParentStaysOnShare(t *testing.T) {
	path := cleanMachinePath("//server/share/../other/child")
	if rest, ok := placeUnder(`\\Server\Share\`, path); !ok || rest != "other/child" {
		t.Errorf("placement on Share = %q, %v; want other/child", rest, ok)
	}
	if rest, ok := placeUnder(`\\Server\Other\`, path); ok {
		t.Errorf("placed %q on Other", rest)
	}
}
