// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

// TestUsageModifiedAtTakesAnInstant sends modified_at_gte and
// modified_at_lt to both usage routes as the contract spells a
// TimestampInput: an RFC 3339 instant with Z, and one with a numeric
// offset, which names the same instant in UTC. Each keeps the file it
// names and not the other. A bare date or an empty value is not an
// instant, and is refused, as is either parameter given twice, with a
// message that names no Go type or decoder.
func TestUsageModifiedAtTakesAnInstant(t *testing.T) {
	serve := openRefreshHandler(t)
	root := t.TempDir()
	for name, modified := range map[string]time.Time{
		"old.txt": time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
		"new.txt": time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
	} {
		file := filepath.Join(root, name)
		if err := os.WriteFile(file, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	addRefreshFilesystem(t, serve, "work", root, false)
	refreshAndWaitInUse(t, serve, "work")

	for _, route := range []string{"/api/v1/storage/work/usage", "/api/v1/machines/-/usage"} {
		for _, tc := range []struct {
			query string
			want  int64
		}{
			{"modified_at_gte=2026-03-01T00:00:00Z", 1},
			{"modified_at_lt=2026-03-01T00:00:00Z", 1},
			{"modified_at_gte=2026-03-01T02:00:00%2B02:00", 1},
			{"modified_at_lt=2026-03-01T02:00:00%2B02:00", 1},
			{"modified_at_gte=2026-01-01T00:00:00Z&modified_at_lt=2026-03-01T00:00:00.000000001Z", 2},
		} {
			t.Run(route+"?"+tc.query, func(t *testing.T) {
				var usage struct {
					Subtree apiv1.Measure `json:"subtree"`
				}
				refreshRequestJSON(t, serve, http.MethodGet, route+"?"+tc.query, "", http.StatusOK, &usage)
				if usage.Subtree.FileCount == nil || *usage.Subtree.FileCount != tc.want {
					t.Errorf("counted %v files, want %d", usage.Subtree.FileCount, tc.want)
				}
			})
		}

		for _, query := range []string{"modified_at_gte=2026-03-01", "modified_at_lt=2026-03-01", "modified_at_gte=", "modified_at_lt=2026-03-01T00:00:00Z&modified_at_lt=2026-03-02T00:00:00Z"} {
			t.Run(route+"?"+query, func(t *testing.T) {
				var failure apiv1.Error
				refreshRequestJSON(t, serve, http.MethodGet, route+"?"+query, "", http.StatusBadRequest, &failure)
				field, _, _ := strings.Cut(query, "=")
				if failure.Error.Code != apiv1.ErrorCodeINVALIDREQUEST || failure.Error.Details["field"] != field {
					t.Errorf("answered %q %v, want INVALID_REQUEST for its field", failure.Error.Code, failure.Error.Details)
				}
				if strings.Contains(failure.Error.Message, "wire.Time") || strings.Contains(failure.Error.Message, "json:") {
					t.Errorf("answered %q, which names a Go type or decoder", failure.Error.Message)
				}
			})
		}
	}
}
