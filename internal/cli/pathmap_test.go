// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"testing"
)

// TestPathMap checks how VARVE_PATH_MAP makes a TARGET of a path on this
// machine (api/v1/spec/cli/targets-local.md): by the deepest LOCAL that
// holds the path by whole components, with the rest joined to its TARGET
// by "/". On Windows a LOCAL is read as a typed path is, and its volume
// compared without case.
func TestPathMap(t *testing.T) {
	const (
		posixMap   = "/workspaces/proj=mac:/Users/me/proj,/workspaces/proj/data=work:,/srv=archive:runs/"
		windowsMap = `c:\work=archive:base/,\\Server\Share\data=work:`
		// none stands for a path that no entry holds.
		none = ""
	)
	for _, c := range []struct {
		g     grammar
		value string
		typed string
		want  string
	}{
		{unixGrammar(), posixMap, "/workspaces/proj", "mac:/Users/me/proj"},
		{unixGrammar(), posixMap, "/workspaces/proj/runs/42", "mac:/Users/me/proj/runs/42"},
		{unixGrammar(), posixMap, "/workspaces/proj/data/x/y", "work:x/y"},
		{unixGrammar(), posixMap, "/workspaces/proj/data", "work:"},
		{unixGrammar(), posixMap, "/srv/a", "archive:runs/a"},
		{unixGrammar(), posixMap, "/workspaces/proj2", none},
		{unixGrammar(), posixMap, "/elsewhere", none},
		{windowsGrammar(), windowsMap, `C:\work\child\x`, "archive:base/child/x"},
		{windowsGrammar(), windowsMap, `C:\work`, "archive:base/"},
		{windowsGrammar(), windowsMap, `\\server\share\data\a`, "work:a"},
		{windowsGrammar(), windowsMap, `C:\workshop`, none},
	} {
		entries, err := parsePathMap(c.g, c.value)
		if err != nil {
			t.Fatalf("parsePathMap(%q): %v", c.value, err)
		}
		local, err := c.g.read(c.typed)
		if err != nil {
			t.Fatalf("read(%q): %v", c.typed, err)
		}

		got, ok := entries.apply(local.local)
		if c.want == none {
			if ok {
				t.Errorf("apply(%q) = %q, want no entry", local.local, got)
			}
		} else if !ok || got != c.want {
			t.Errorf("apply(%q) = %q, %v; want %q", local.local, got, ok, c.want)
		}
	}
}

// TestPathMapMistakes checks that a VARVE_PATH_MAP that cannot be read is
// a mistake of the command line: an entry with no TARGET, a LOCAL that is
// not absolute or names no TARGET, and a LOCAL given twice, which on
// Windows includes two that differ only in the case of the volume or a
// separator at the end, as containment takes them for one folder.
func TestPathMapMistakes(t *testing.T) {
	for _, c := range []struct {
		g     grammar
		value string
	}{
		{unixGrammar(), "/a"},
		{unixGrammar(), "a=work:"},
		{unixGrammar(), "/a=work:,/a=mac:/x"},
		{unixGrammar(), "/a=nothing"},
		{windowsGrammar(), `\\Server\Share\data=work:,\\server\share\data=archive:`},
		{windowsGrammar(), `C:\work=work:,c:\work\=archive:`},
	} {
		var usage *usageError
		if _, err := parsePathMap(c.g, c.value); !errors.As(err, &usage) {
			t.Errorf("windows=%v parsePathMap(%q) = %v, want a mistake of the command line", c.g.windows, c.value, err)
		}
	}
}
