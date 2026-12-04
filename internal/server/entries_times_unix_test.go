// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package server

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

// TestListEntriesSortsByWholeTimes orders files by modification time over
// the whole range a listing admits, and keeps that order across pages: a
// file dated 2300 is newer than one dated 2026. The live lister gives whole
// seconds; fractions are ordered in TestEntriesOrderWholeTimes.
func TestListEntriesSortsByWholeTimes(t *testing.T) {
	record := newTestRecord(t)
	writeTree(t, record.root, map[string]string{"dated/later": "x", "dated/early": "x", "dated/early-too": "x"})
	for name, at := range map[string]time.Time{
		"later":     time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC),
		"early":     time.Date(2026, 11, 20, 9, 12, 45, 0, time.UTC),
		"early-too": time.Date(2026, 11, 20, 9, 12, 44, 0, time.UTC),
	} {
		// os.Chtimes passes a time as nanoseconds since 1970, which cannot
		// hold 2300, so the time goes to the system call whole.
		file := filepath.Join(record.root, "dated", name)
		whole := syscall.Timespec{Sec: at.Unix(), Nsec: int64(at.Nanosecond())}
		if err := syscall.UtimesNano(file, []syscall.Timespec{whole, whole}); err != nil {
			t.Skipf("cannot date a file %s: %v", at, err)
		}
		if info, err := os.Stat(file); err != nil || !info.ModTime().Equal(at) {
			t.Skipf("this filesystem does not keep the time %s", at)
		}
	}
	client := localClient(t, record.backend)

	path, sort, limit := "dated", apiv1.EntrySortLastModifiedAt, 1
	if want := []string{"early-too", "early", "later"}; !slices.Equal(walkEntries(t, client, apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path, Sort: &sort, Limit: &limit}), want) {
		t.Fatalf("by time, want %v", want)
	}
	descending := apiv1.DirectionDesc
	if want := []string{"later", "early", "early-too"}; !slices.Equal(walkEntries(t, client, apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), Path: &path, Sort: &sort, Direction: &descending, Limit: &limit}), want) {
		t.Fatalf("by time, descending, want %v", want)
	}
}
