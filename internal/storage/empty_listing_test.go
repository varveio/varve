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
	most   int64
}

func (whole *wholeStorage) ObserveMany(_ context.Context, target observation.Target, _ []string, limits observation.Limits) ([]observation.TargetResult, error) {
	whole.reads++
	if target.Path != "" || limits.MaxEntries != whole.most {
		return nil, errors.New("not a bounded read of the whole storage")
	}
	return []observation.TargetResult{whole.result}, whole.err
}

// TestFoundStorageEmpty looks at the whole storage only beside a path read in
// full without a file. A look that says nothing of the whole storage does not
// call it empty, and one that failed fails the read.
func TestFoundStorageEmpty(t *testing.T) {
	at := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	folder := func(files int64, coverage observation.Coverage) observation.TargetResult {
		return observation.TargetResult{Meaningful: true, Result: observation.Result{Kind: observation.KindDirectory, Coverage: coverage, StartedAt: at, ObservedAt: at, Producer: "test", ProducerVersion: "1", Stats: &observation.Stats{Count: files}}}
	}
	absent := observation.TargetResult{Meaningful: true, Result: observation.Result{Kind: observation.KindAbsent, Coverage: observation.CoverageFull}}
	broken := errors.New("broken")
	for _, test := range []struct {
		name  string
		path  observation.TargetResult
		whole wholeStorage
		empty bool
		reads int
		err   error
	}{
		{name: "nothing anywhere", path: absent, whole: wholeStorage{result: folder(0, observation.CoverageFull)}, empty: true, reads: 1},
		{name: "a folder without a file, nothing anywhere", path: folder(0, observation.CoverageFull), whole: wholeStorage{result: folder(0, observation.CoverageFull)}, empty: true, reads: 1},
		{name: "a file elsewhere", path: absent, whole: wholeStorage{result: folder(1, observation.CoverageFull)}, reads: 1},
		{name: "a file at the path", path: folder(1, observation.CoverageFull)},
		{name: "the path not read in full", path: folder(0, observation.CoverageTruncated)},
		{name: "the storage not read in full", path: absent, whole: wholeStorage{result: folder(0, observation.CoverageTruncated)}, reads: 1},
		{name: "stopped before it found anything", path: absent, whole: wholeStorage{err: apierr.New(apierr.CodeNoMeaningfulResult, "stopped", nil)}, reads: 1},
		{name: "not allowed to list the storage", path: absent, whole: wholeStorage{err: &BucketUnreachableError{Reason: "access_denied"}}, reads: 1},
		{name: "the look failed", path: absent, whole: wholeStorage{err: broken}, reads: 1, err: broken},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.whole.most = emptyLookFilesystem
			empty, err := FoundStorageEmpty(t.Context(), extid.Filesystem, &test.whole, []observation.TargetResult{test.path}, 0)
			if empty != test.empty || !errors.Is(err, test.err) || test.whole.reads != test.reads {
				t.Errorf("FoundStorageEmpty = (%t, %v) after %d reads, want (%t, %v) after %d", empty, err, test.whole.reads, test.empty, test.err, test.reads)
			}
		})
	}
}
