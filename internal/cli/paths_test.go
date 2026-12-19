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
// could not be read of two registered paths, in either order.
func TestPathsUnreadEntriesNote(t *testing.T) {
	work := filesystemFixture("/mnt/work", new("work"))
	unread := func(path string, count int64) apiv1.Path {
		folder := observedWorkFolder(path, apiv1.SubtreeFacts{
			FileCount: 0, SizeBytes: new(int64(0)), AllocatedBytes: new(int64(12288)),
		})
		folder.Observation.Coverage = apiv1.CoverageTruncated
		folder.Observation.UnreadEntriesOnly = new(count)
		return folder
	}
	child, other := unread("parent/child", 36), unread("parent/other", 2)

	for _, items := range [][]apiv1.Path{{child, other}, {other, child}} {
		routes := filesystemRoutes(work)
		routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(http.StatusOK, work)}
		routes["GET /api/v1/storage/"+work.ID+"/paths"] = []standInAnswer{
			fixtureAnswer(http.StatusOK, apiv1.PathPage{Items: items, Total: 2}),
		}
		server, _ := serveRoutes(t, routes)

		got := runAgainst(t, server, "paths", "work:parent", "--nearest")
		const want = "note: 36 entries could not be read\n"
		if got.exit != exitDone || got.stderr != want {
			t.Fatalf("%s first: exit %d, stderr %q, want %q", items[0].Path, got.exit, got.stderr, want)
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

	routes := filesystemRoutes(work)
	routes["POST /api/v1/paths/query"] = []standInAnswer{
		fixtureAnswer(http.StatusOK, apiv1.PathQueryResult{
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
