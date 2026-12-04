// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// TestCountsAreGroupedInText checks that a count printed for people has
// its thousands grouped wherever it is written: in a line, a write, an
// error, a note and a warning.
func TestCountsAreGroupedInText(t *testing.T) {
	if got := plural(1204, "registered path"); got != "1,204 registered paths" {
		t.Errorf("plural = %q", got)
	}
	if got := inventories(1204); got != "1,204 inventories" {
		t.Errorf("inventories = %q", got)
	}
	if got := machineFields(apiv1.Machine{FilesystemCount: 1204}); !slices.Contains(got, field{"Filesystems", "1,204"}) {
		t.Errorf("machine lines = %v, want Filesystems 1,204", got)
	}
	if got := cloudAccountFields(apiv1.CloudAccount{BucketCount: 1204}); !slices.Contains(got, field{"Buckets", "1,204"}) {
		t.Errorf("cloud account lines = %v, want Buckets 1,204", got)
	}
	inUse := apierr.New(apierr.CodeCloudAccountInUse, "in use", map[string]any{"bucket_count": 1204.0})
	if got := describedText(t, &session{}, inUse); !strings.HasPrefix(got, "error: 1,204 Buckets belong to") {
		t.Errorf("in use = %q", got)
	}

	page := `{"items": [{"display_name": "a", "kind": "file"}], "next_cursor": "c2", "total": 2310, "listing": {"source": "live", "coverage": "full", "observed_at": "2026-11-20T10:00:00.000000000Z", "inventory_id": null}, "warnings": [{"code": "unreadable", "count": 1204}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/storage/work" {
			_, _ = io.WriteString(w, standInStorage)
			return
		}
		_, _ = io.WriteString(w, page)
	}))
	t.Cleanup(server.Close)

	_, stderr, exit := runCommand(t, []string{"ls", "--endpoint", server.URL, "work:"})
	for _, want := range []string{"note: 1 of 2,310 shown; --all for every row\n", "warning: unreadable: 1,204\n"} {
		if exit != exitDone || !strings.Contains(stderr, want) {
			t.Errorf("ls: exit %d, stderr %q; want %d and %q", exit, stderr, exitDone, want)
		}
	}
}
