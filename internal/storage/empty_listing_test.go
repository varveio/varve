// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// wholeStorage is a storage whose read from its top ends in result or err.
type wholeStorage struct {
	result observation.TargetResult
	err    error
	reads  int
}

func (whole *wholeStorage) ObserveMany(_ context.Context, target observation.Target, _ []string, limits observation.Limits) ([]observation.TargetResult, error) {
	whole.reads++
	if target.Path != "" || limits.MaxEntries != emptyLookBucket {
		return nil, errors.New("not a bounded read of the whole storage")
	}
	return []observation.TargetResult{whole.result}, whole.err
}

// wholeDisk answers the look for a file on a Filesystem.
type wholeDisk struct {
	observation.MultiSource
	look  FileLook
	err   error
	looks int
}

func (whole *wholeDisk) LookForFile(_ context.Context, limits observation.Limits) (FileLook, error) {
	whole.looks++
	if limits.MaxEntries != emptyLookFilesystem {
		return FileLook{}, errors.New("not a bounded look")
	}
	return whole.look, whole.err
}

func readFolder(kind observation.Kind, files int64, coverage observation.Coverage, exclusions observation.Exclusions) observation.TargetResult {
	at := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	return observation.TargetResult{Meaningful: true, Result: observation.Result{Kind: kind, Coverage: coverage, StartedAt: at, ObservedAt: at, Producer: "test", ProducerVersion: "1", Stats: &observation.Stats{Count: files}, Exclusions: exclusions}}
}

func readAbsent() observation.TargetResult {
	return observation.TargetResult{Meaningful: true, Result: observation.Result{Kind: observation.KindAbsent, Coverage: observation.CoverageFull}}
}

// TestFoundStorageEmptyOfABucket looks at the whole Bucket only beside a path
// read in full without a file. A look that says nothing of the whole Bucket does
// not call it empty, and one that failed fails the read.
func TestFoundStorageEmptyOfABucket(t *testing.T) {
	prefix := func(files int64, coverage observation.Coverage) observation.TargetResult {
		return readFolder(observation.KindPrefix, files, coverage, observation.Exclusions{})
	}
	broken := errors.New("broken")
	for _, test := range []struct {
		name  string
		path  observation.TargetResult
		whole wholeStorage
		empty bool
		reads int
		err   error
	}{
		{name: "nothing anywhere", path: readAbsent(), whole: wholeStorage{result: prefix(0, observation.CoverageFull)}, empty: true, reads: 1},
		{name: "a prefix without a file, nothing anywhere", path: prefix(0, observation.CoverageFull), whole: wholeStorage{result: prefix(0, observation.CoverageFull)}, empty: true, reads: 1},
		{name: "a file elsewhere", path: readAbsent(), whole: wholeStorage{result: prefix(1, observation.CoverageFull)}, reads: 1},
		{name: "a file at the path", path: prefix(1, observation.CoverageFull)},
		{name: "the path not read in full", path: prefix(0, observation.CoverageTruncated)},
		{name: "the storage not read in full", path: readAbsent(), whole: wholeStorage{result: prefix(0, observation.CoverageTruncated)}, reads: 1},
		{name: "stopped before it found anything", path: readAbsent(), whole: wholeStorage{err: apierr.New(apierr.CodeNoMeaningfulResult, "stopped", nil)}, reads: 1},
		{name: "not allowed to list the storage", path: readAbsent(), whole: wholeStorage{err: &BucketUnreachableError{Reason: "access_denied"}}, reads: 1},
		{name: "the look failed", path: readAbsent(), whole: wholeStorage{err: broken}, reads: 1, err: broken},
	} {
		t.Run(test.name, func(t *testing.T) {
			empty, err := FoundStorageEmpty(t.Context(), extid.Bucket, &test.whole, []observation.TargetResult{test.path}, 0)
			if (empty != nil) != test.empty || !errors.Is(err, test.err) || test.whole.reads != test.reads {
				t.Errorf("FoundStorageEmpty = (%v, %v) after %d reads, want (%t, %v) after %d", empty, err, test.whole.reads, test.empty, test.err, test.reads)
			}
		})
	}
}

// TestFoundStorageEmptyOfAFilesystem calls a disk empty when the look found no
// file and could not read a part of it, but not when a limit ended the look.
func TestFoundStorageEmptyOfAFilesystem(t *testing.T) {
	folder := func(files int64, coverage observation.Coverage, exclusions observation.Exclusions) observation.TargetResult {
		return readFolder(observation.KindDirectory, files, coverage, exclusions)
	}
	unread := "private"
	broken := errors.New("broken")
	for _, test := range []struct {
		name   string
		path   observation.TargetResult
		whole  wholeDisk
		empty  bool
		unread *string
		looks  int
		err    error
	}{
		{name: "nothing anywhere", path: readAbsent(), empty: true, looks: 1},
		{name: "a folder without a file, nothing anywhere", path: folder(0, observation.CoverageFull, observation.Exclusions{}), empty: true, looks: 1},
		{name: "a part not readable", path: readAbsent(), whole: wholeDisk{look: FileLook{Unread: &unread}}, empty: true, unread: &unread, looks: 1},
		{name: "a part of the path not readable", path: folder(0, observation.CoverageTruncated, observation.Exclusions{PermissionDenied: 1}), whole: wholeDisk{look: FileLook{Unread: &unread}}, empty: true, unread: &unread, looks: 1},
		{name: "the path cut short by a limit", path: folder(0, observation.CoverageTruncated, observation.Exclusions{Budget: 1})},
		{name: "a file elsewhere", path: readAbsent(), whole: wholeDisk{look: FileLook{Found: true, Unread: &unread}}, looks: 1},
		{name: "a file at the path", path: folder(1, observation.CoverageFull, observation.Exclusions{})},
		{name: "the look cut short by a limit", path: readAbsent(), whole: wholeDisk{look: FileLook{Stopped: true, Unread: &unread}}, looks: 1},
		{name: "the look failed", path: readAbsent(), whole: wholeDisk{err: broken}, looks: 1, err: broken},
	} {
		t.Run(test.name, func(t *testing.T) {
			empty, err := FoundStorageEmpty(t.Context(), extid.Filesystem, &test.whole, []observation.TargetResult{test.path}, 0)
			if (empty != nil) != test.empty || !errors.Is(err, test.err) || test.whole.looks != test.looks {
				t.Fatalf("FoundStorageEmpty = (%v, %v) after %d looks, want (%t, %v) after %d", empty, err, test.whole.looks, test.empty, test.err, test.looks)
			}
			if empty != nil && empty.Unread != test.unread {
				t.Errorf("unread = %v, want %v", empty.Unread, test.unread)
			}
		})
	}
}

// TestNoteUnreadNamesAPath keeps the first entry noted, and gives one whose name
// is not UTF-8 by the folder that holds it.
func TestNoteUnreadNamesAPath(t *testing.T) {
	for _, test := range []struct {
		keys []string
		want string
	}{
		{keys: []string{"a/b", "c"}, want: "a/b"},
		{keys: []string{""}, want: ""},
		{keys: []string{"a/b/\xff"}, want: "a/b"},
		{keys: []string{"a/\xff/b"}, want: "a"},
		{keys: []string{"\xff"}, want: ""},
	} {
		var look FileLook
		for _, key := range test.keys {
			look.NoteUnread(key)
		}
		if look.Unread == nil || *look.Unread != test.want {
			t.Errorf("unread after %q = %v, want %q", test.keys, look.Unread, test.want)
		}
	}
}
