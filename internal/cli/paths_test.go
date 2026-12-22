// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestPathsUnreadEntriesNote notes the largest count of entries that
// could not be read of two registered paths, in either order; of two
// equal counts, the general form when either takes it.
func TestPathsUnreadEntriesNote(t *testing.T) {
	work := filesystemFixture("/mnt/work", new("work"))
	unread := func(path string, count int64, source apiv1.Source) apiv1.Path {
		folder := observedWorkFolder(path, apiv1.SubtreeFacts{
			FileCount: 0, SizeBytes: new(int64(0)), AllocatedBytes: new(int64(12288)),
		})
		folder.Observation.Coverage = apiv1.CoverageTruncated
		folder.Observation.UnreadEntriesOnly = new(count)
		folder.Observation.Source = source
		return folder
	}

	for _, test := range []struct {
		first, second apiv1.Path
		want          string
	}{
		{unread("parent/child", 36, apiv1.SourceLive), unread("parent/other", 2, apiv1.SourceLive), "note: 36 entries could not be read\n"},
		{unread("parent/child", 2, apiv1.SourceInventory), unread("parent/other", 2, apiv1.SourceInventory), "note: 2 entries could not be read in this inventory\n"},
		{unread("parent/child", 2, apiv1.SourceInventory), unread("parent/other", 2, apiv1.SourceLive), "note: 2 entries could not be read\n"},
	} {
		for _, items := range [][]apiv1.Path{{test.first, test.second}, {test.second, test.first}} {
			routes := filesystemRoutes(t, work)
			routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, work)}
			routes["GET /api/v1/storage/"+work.ID+"/paths"] = []standInAnswer{
				fixtureAnswer(t, http.StatusOK, apiv1.PathPage{Items: items, Total: 2}),
			}
			server, _ := serveRoutes(t, routes)

			got := runAgainst(t, server, "paths", "work:parent", "--nearest")
			if got.exit != exitDone || got.stderr != test.want {
				t.Errorf("%s (%s) first: exit %d, stderr %q, want %q", items[0].Path, items[0].Observation.Source, got.exit, got.stderr, test.want)
			}
		}
	}
}

// TestFindUnreadEntriesNote checks the diagnostic that accompanies bare figures.
func TestFindUnreadEntriesNote(t *testing.T) {
	work := filesystemFixture("/mnt/work", new("work"))
	child := observedWorkFolder("parent/child", apiv1.SubtreeFacts{
		SizeBytes: new(int64(0)), AllocatedBytes: new(int64(12288)),
	})
	child.Observation.Coverage = apiv1.CoverageTruncated
	child.Observation.UnreadEntriesOnly = new(int64(36))

	routes := filesystemRoutes(t, work)
	routes["POST /api/v1/paths/query"] = []standInAnswer{
		fixtureAnswer(t, http.StatusOK, apiv1.PathQueryResult{
			Items: []apiv1.PathQueryItem{{
				Path: child.Path, StorageID: child.StorageID, RegisteredAt: child.RegisteredAt, Observation: child.Observation,
			}},
			Total: 1, Groups: map[string]apiv1.PathGroup{},
		}),
	}
	server, _ := serveRoutes(t, routes)

	got := runAgainst(t, server, "find")
	const want = "note: 36 entries could not be read\n"
	if got.exit != exitDone || got.stderr != want {
		t.Fatalf("exit %d, stderr %q, want %q", got.exit, got.stderr, want)
	}
	if !strings.Contains(got.stdout, "12.0 KiB") || strings.Contains(got.stdout, "≥") {
		t.Errorf("stdout %q, want bare 12.0 KiB", got.stdout)
	}
}
