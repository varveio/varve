// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/service"
)

// TestDuNamesEachFilterFlagAnUnrecordedBucketRefuses reads an unrecorded
// Bucket with --tag, --query and both: the read takes no query, and the
// refusal names every flag given.
func TestDuNamesEachFilterFlagAnUnrecordedBucketRefuses(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	home := service.Home(filepath.Join(t.TempDir(), "home"))

	for _, test := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--tag", "owner=ana"}, "--tag needs recorded storage"},
		{[]string{"--query", "ext:bam"}, "--query needs recorded storage"},
		{[]string{"--tag", "owner=ana", "--query", "ext:bam"}, "--tag and --query need recorded storage"},
	} {
		stdout, stderr, status := noteSession(t, home)(append([]string{"du", "s3://example-nowhere/", "--anonymous"}, test.flags...)...)
		if want := "error: " + test.want + "\n  see: varve du --help\n"; stdout != "" || stderr != want || status != 2 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want exit 2 and %q", test.flags, status, stdout, stderr, want)
		}
	}
}
