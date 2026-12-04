// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

func TestFindGroupUnreadableChild(t *testing.T) {
	t.Setenv(runAsVarve, "1")
	home, root := seedHome(t)
	connect := connectTo(t, home, false)
	command := func(args ...string) run {
		t.Helper()
		got := execute(t.Context(), connect, args...)
		if got.status != 0 {
			t.Fatalf("%v: exit %d\n%s\n%s", args, got.status, got.stdout, got.stderr)
		}
		return got
	}

	command("register", "work:lab/atlas", "-t", "sample=coverage")
	check := func(truncated int64, row string) {
		t.Helper()
		got := command("find", "work:lab/atlas", "--group-by", "sample", "-o", "json")
		var result apiv1.PathQueryResult
		if err := json.Unmarshal([]byte(got.stdout), &result); err != nil {
			t.Fatal(err)
		}
		values := result.Groups["sample"].Values
		if len(values) != 1 || values[0].TruncatedCount != truncated {
			t.Errorf("want truncated_count %d, got %s", truncated, got.stdout)
		}
		expect(t, command("find", "work:lab/atlas", "--group-by", "sample"), 0, row, ".*")
	}

	command("refresh", "work:")
	check(0, `sample +coverage +1 +2 +31 B`)
	private := filepath.Join(root, "lab", "atlas", "runs")
	testtemp.Unreadable(t, private)

	command("refresh", "work:")
	check(1, `sample +coverage +1 +≥1 +≥19 B`)
}
