// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/observation"
)

// TestStrictCaptureWalksNothingPastAnUnreachedPath: a strict capture of a
// folder in which the lookups found a registered path below a nested
// mount, or one they could not reach, hands no walk to Walk, so a refresh
// that will refuse the read writes nothing for it. A capture that is not
// strict, or a folder whose registered paths are all reached, is armed.
func TestStrictCaptureWalksNothingPastAnUnreachedPath(t *testing.T) {
	folder := refreshPlan{path: "a", key: "a/", kind: observation.KindDirectory, meaningful: true}
	mount := refreshPlan{path: "a/m", key: "a/m/", kind: observation.KindDirectory, meaningful: true, otherDevice: true}
	below := refreshPlan{path: "a/m/child", key: "a/m/child"}
	blocked := refreshPlan{path: "a/x", key: "a/x", blocked: true}
	reached := refreshPlan{path: "a/f", key: "a/f", kind: observation.KindFile, meaningful: true}
	denied := refreshPlan{path: "a/d", key: "a/d"}
	ownDenied := refreshPlan{path: "a/own/x", key: "a/own/x"}
	ownDenied.observe(listing.LookupResult{State: listing.LookupUnknown, Reason: listing.ErrAuth}, nil)
	denied.observe(listing.LookupResult{State: listing.LookupUnknown, Reason: listing.ErrAuth}, nil)

	for _, test := range []struct {
		name    string
		strict  bool
		leftOut []string
		plans   []refreshPlan
		want    error
	}{
		{name: "a path below a nested mount", strict: true, plans: []refreshPlan{folder, mount, below}, want: ErrUnreachedPath},
		{name: "a path its lookup could not reach", strict: true, plans: []refreshPlan{folder, blocked}, want: ErrUnreachedPath},
		{name: "a path its lookup was denied", strict: true, plans: []refreshPlan{folder, denied}, want: ErrUnreachedPath},
		{name: "a denied path in a folder left out by design", strict: true, leftOut: []string{"a/own/"}, plans: []refreshPlan{folder, ownDenied}},
		{name: "a nested mount and a path reached", strict: true, plans: []refreshPlan{folder, mount, reached}},
		{name: "not strict", plans: []refreshPlan{folder, mount, below}},
	} {
		t.Run(test.name, func(t *testing.T) {
			capture := &FolderCapture{Strict: test.strict, LeftOut: test.leftOut, Walk: func(context.Context, *source.Source, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error) {
				t.Fatal("the capture walked")
				return listing.WalkSummary{}, nil
			}}
			capture.begin(&fakeInventory{}, test.plans)
			if test.want != nil && !errors.Is(capture.err, test.want) {
				t.Fatalf("capture error = %v, want %v", capture.err, test.want)
			}
			if test.want == nil && errors.Is(capture.err, ErrUnreachedPath) {
				t.Fatalf("capture error = %v, want the capture armed", capture.err)
			}
		})
	}
}
