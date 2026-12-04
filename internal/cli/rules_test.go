// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

func TestFalseSwitchFlagRules(t *testing.T) {
	var sent []string
	server := listingServer(t, noPaths, &sent)
	for _, c := range []struct {
		args    []string
		exit    int
		message string
	}{
		{[]string{"storage", "edit", "work", "--no-inventory=false"}, 2, "varve storage edit needs something to change"},
		{[]string{"ls", "work:", "--limit=1", "--all=false"}, 0, ""},
		{[]string{"ls", "work:", "--reverse=false"}, 0, ""},
		{[]string{"paths", "work:", "--sort", "kind"}, 2, `--sort kind needs --nearest`},
		{[]string{"paths", "work:", "--sort", "issue"}, 2, `--sort needs path, registered, refreshed, size, on-disk, file-size, files, modified, kind or tags, got "issue"`},
		{[]string{"paths", "work:", "--nearest", "--reverse=false"}, 0, ""},
		{[]string{"find", "--sort", "allocated"}, 2, `--sort needs path, registered, refreshed, size, on-disk, file-size, files or modified, got "allocated"`},
		{[]string{"search", "x", "--sort", "allocated"}, 2, `--sort needs path, registered, refreshed, size, on-disk, file-size, files or modified, got "allocated"`},
		{[]string{"paths", "--sort", "allocated"}, 2, `--sort needs path, registered, refreshed, size, on-disk, file-size, files, modified, kind or tags, got "allocated"`},
		{[]string{"paths", "--sort", "name"}, 2, `--sort needs path, registered, refreshed, size, on-disk, file-size, files, modified, kind or tags, got "name"`},
		{[]string{"search", "x", "--max-allocated", "1"}, 2, "unknown flag --max-allocated"},
	} {
		_, stderr, exit := runCommand(t, append(c.args, "--endpoint", server.URL))
		if exit != c.exit || !strings.Contains(stderr, c.message) {
			t.Errorf("%v: exit %d, stderr %q; want exit %d and %q", c.args, exit, stderr, c.exit, c.message)
		}
	}
}
