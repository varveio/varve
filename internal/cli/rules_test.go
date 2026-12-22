// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"
)

// TestFalseSwitchFlagRules checks the rules between flags with a switch
// typed =false, which counts as not given: it is not the change a command
// needs, does not exclude another flag, and needs nothing. Each refusal is
// a mistake of the command line; a command not refused runs.
func TestFalseSwitchFlagRules(t *testing.T) {
	const (
		none  = `{"items": [], "next_cursor": null, "total": 0}`
		sorts = "path, registered, refreshed, size, on_disk, file_size, files, modified, kind or tags"
	)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/work":                            {ok(standInStorage)},
		"GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/paths":   {ok(none)},
		"GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/entries": {ok(none)},
		"POST /api/v1/paths/query":                            {ok(none)},
	})
	for _, tc := range []struct {
		args []string
		// mistake is the refusal printed, where the command is refused.
		mistake string
	}{
		{[]string{"storage", "edit", "work", "--no-inventory=false"}, "error: varve storage edit needs something to change\n  see: varve storage edit --help\n"},
		{[]string{"ls", "work:", "--limit=1", "--all=false"}, ""},
		{[]string{"ls", "work:", "--reverse=false"}, ""},
		{[]string{"paths", "work:", "--sort", "kind"}, "error: --sort kind needs --nearest\n  see: varve paths --help\n"},
		{[]string{"paths", "work:", "--sort", "issue"}, "error: --sort needs " + sorts + `, got "issue"` + "\n  see: varve paths --help\n"},
		{[]string{"paths", "work:", "--nearest", "--reverse=false"}, ""},
		{[]string{"paths", "--sort", "allocated"}, "error: --sort needs " + sorts + `, got "allocated"` + "\n  see: varve paths --help\n"},
		{[]string{"paths", "--sort", "name"}, "error: --sort needs " + sorts + `, got "name"` + "\n  see: varve paths --help\n"},
		{[]string{"search", "x", "--max-allocated", "1"}, "error: unknown flag --max-allocated\n  see: varve search --help\n"},
	} {
		got := runAgainst(t, server, tc.args...)
		if tc.mistake == "" {
			if got.exit != exitDone {
				t.Errorf("%q: exit %d, stderr %q; want it run", tc.args, got.exit, got.stderr)
			}
			continue
		}
		got.check(t, commandRun{stderr: tc.mistake, exit: exitUsage})
	}
}
