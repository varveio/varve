// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
)

// stalledRootOperations opens the root only once release closes, as a
// stalled mount answers, whatever the context says.
type stalledRootOperations struct {
	fileOperations
	release chan struct{}
}

func (ops stalledRootOperations) openRoot(ctx context.Context, path string) (directory, error) {
	<-ops.release
	return ops.fileOperations.openRoot(ctx, path)
}

// TestObserveManyTimeLimitStopsAStalledRoot gives a read a time limit and
// a root that does not open: the read ends at the limit, having found
// nothing, and no path gets an answer.
func TestObserveManyTimeLimitStopsAStalledRoot(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	source := newSource("test", stalledRootOperations{fileOperations: nativeOperations{}, release: release})
	bound, err := source.Bind(fileLocator(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}

	type observed struct {
		results []observation.TargetResult
		err     error
	}
	done := make(chan observed, 1)
	go func() {
		results, err := bound.ObserveMany(context.Background(), observation.Target{Path: "data"}, []string{"data"}, observation.Limits{MaxDuration: 50 * time.Millisecond})
		done <- observed{results: results, err: err}
	}()

	select {
	case got := <-done:
		if got.err != nil || len(got.results) != 1 || got.results[0].Meaningful {
			t.Fatalf("stopped read = %+v, %v; want one path without an answer", got.results, got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the read waited for a stalled root past its time limit")
	}
}
