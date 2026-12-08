// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

// TestFindSizeBoundsSent checks the terms find writes for --min-size and
// --max-size, and the range [GTE, LT) the server reads them as: exact past 2^53, a
// fraction of a byte rounded inward, and the largest int64 as a maximum
// leaving the upper end open. They bound size, the figure a row shows,
// and --min-file-size and --max-file-size bound file_size.
func TestFindSizeBoundsSent(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		query string
		want  string
	}{
		{[]string{"--min-size", "9007199254740993"}, `size:>=9007199254740993`, `9007199254740993..`},
		{[]string{"--min-size", "9223372036854775807"}, `size:>=9223372036854775807`, `9223372036854775807..`},
		{[]string{"--max-size", "9223372036854775806"}, `size:<=9223372036854775806`, `..9223372036854775807`},
		{[]string{"--max-size", "9223372036854775807"}, `size:<=9223372036854775807`, `0..`},
		{[]string{"--min-size", "5", "--max-size", "9223372036854775807"}, `size:>=5 size:<=9223372036854775807`, `5..`},
		{[]string{"--min-size", "1.1K", "--max-size", "1.1K"}, `size:>=1127 size:<=1126`, `1127..1127`},
		{[]string{"--min-size", "1.5GB", "--max-size", "2TiB"}, `size:>=1500000000 size:<=2199023255552`, `1500000000..2199023255553`},
		{[]string{"--min-size", "5", "--max-size", "1.1K"}, `size:>=5 size:<=1126`, `5..1127`},
		{[]string{"--min-file-size", "5", "--max-file-size", "1.1K"}, `file_size:>=5 file_size:<=1126`, `5..1127`},
	} {
		_, query := sentQuery(t, append([]string{"find", "-o", "json"}, tc.args...)...)
		if query != tc.query {
			t.Errorf("%v: query = %s, want %s", tc.args, query, tc.query)
		}

		read, err := pathquery.Parse(query, time.Now())
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		bounds := read.Size
		if strings.HasSuffix(tc.args[0], "-file-size") {
			bounds = read.FileSize
		}
		if got := rangeText(bounds); got != tc.want {
			t.Errorf("%s reads as %s, want %s", query, got, tc.want)
		}
	}
}

// rangeText is a range given as GTE..LT, an open end empty.
func rangeText(bounds storage.ByteRange) string {
	if !bounds.Given {
		return "not given"
	}
	end := func(bound *int64) string {
		if bound == nil {
			return ""
		}
		return strconv.FormatInt(*bound, 10)
	}

	return end(bounds.GTE) + ".." + end(bounds.LT)
}

// TestFindSizeMistakes checks that a SIZE that is malformed or above the
// largest int64 is a mistake of the command line and sends nothing.
func TestFindSizeMistakes(t *testing.T) {
	for _, value := range []string{"1i", "1Ki", "1P", "1KiBB", "9223372036854775808", "9223372036854775807.5", "8EiB"} {
		server, stand := serveRoutes(t, nil)

		got := runAgainst(t, server, "find", "--min-size", value)
		if got.exit != exitUsage || !strings.HasPrefix(got.stderr, "error: ") || len(stand.sent) != 0 {
			t.Errorf("--min-size %s: exit %d, %d requests, stderr %q", value, got.exit, len(stand.sent), got.stderr)
		}
	}
}

func TestFindSizeWithExplicitRefreshStatus(t *testing.T) {
	for _, tc := range []struct {
		statuses []string
		want     string
	}{
		{[]string{"truncated"}, `refresh:truncated size:>=5`},
		{[]string{"truncated", "full"}, `refresh:truncated,full size:>=5`},
	} {
		args := []string{"find", "-o", "json", "--min-size", "5"}
		for _, status := range tc.statuses {
			args = append(args, "--refresh-status", status)
		}
		if _, query := sentQuery(t, args...); query != tc.want {
			t.Errorf("find with %q: query = %s, want %s", tc.statuses, query, tc.want)
		}
	}
}

func TestFindAndSearchShownSizeBoundsSent(t *testing.T) {
	for _, args := range [][]string{{"find"}, {"search", "atlas"}} {
		t.Run(args[0], func(t *testing.T) {
			body, query := sentQuery(t, append(args, "-o", "json", "--min-size", "1GiB", "--max-size", "2GiB", "--sort", "size")...)
			if !strings.HasSuffix(query, `size:>=1073741824 size:<=2147483648`) || strings.Contains(query, "refresh") {
				t.Errorf("query = %s, want the size bounds alone", query)
			}
			if !strings.Contains(body, `"sort":"size"`) {
				t.Errorf("body = %s, want the sort by size", body)
			}
		})
	}
}
