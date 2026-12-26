// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestObservationRangeWindow checks the unexported observationRangeWindow
// helper directly: its interval-subtraction and time-envelope invariants
// over reader.Metadata are pure key-span arithmetic that callers rely on
// when settling per-path observation windows.
func TestObservationRangeWindow(t *testing.T) {
	t0Start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t0End := time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC)
	t1Start := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	t1End := time.Date(2026, 12, 1, 11, 2, 0, 0, time.UTC)
	t2Start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t2End := time.Date(2026, 12, 1, 12, 3, 0, 0, time.UTC)
	t3Start := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	t3End := time.Date(2026, 12, 1, 13, 4, 0, 0, time.UTC)

	exactRange := func(key string, start, end time.Time) reader.RefreshedRange {
		return reader.RefreshedRange{
			StartKey:          []byte(key),
			EndKey:            []byte(key + "\x00"),
			ListingStartedAt:  start,
			ListingFinishedAt: end,
		}
	}
	dirRange := func(prefix string, start, end time.Time) reader.RefreshedRange {
		return reader.RefreshedRange{
			StartKey:          []byte(prefix),
			EndKey:            []byte(prefix[:len(prefix)-1] + "0"),
			ListingStartedAt:  start,
			ListingFinishedAt: end,
		}
	}

	prefixScope := func(prefix string) *reader.Scope {
		kind := "prefix"
		return &reader.Scope{Kind: &kind, Prefix: &prefix}
	}

	// Child a/b/ refreshed at [t2Start, t2End] on Filesystem (restating a, a/, a/b and a/b/).
	fsChildRefreshed := reader.Metadata{
		RefreshedRanges: []reader.RefreshedRange{
			exactRange("a", t2Start, t2End),
			exactRange("a/", t2Start, t2End),
			exactRange("a/b", t2Start, t2End),
			dirRange("a/b/", t2Start, t2End),
		},
	}

	// Full refresh of a/ at [t3Start, t3End] replacing earlier a/b/ and base under a/.
	fsFullARefreshed := reader.Metadata{
		RefreshedRanges: []reader.RefreshedRange{
			exactRange("a", t3Start, t3End),
			dirRange("a/", t3Start, t3End),
		},
	}

	// Refresh of top/ split around ownOutput folder top/home/inv/ at [t2Start, t2End].
	fsOwnOutputSplit := reader.Metadata{
		Coverage: &reader.Coverage{
			OwnOutputExclusions: []string{"top/home/inv/"},
		},
		RefreshedRanges: []reader.RefreshedRange{
			exactRange("top", t2Start, t2End),
			{StartKey: []byte("top/"), EndKey: []byte("top/home/inv"), ListingStartedAt: t2Start, ListingFinishedAt: t2End},
			{StartKey: []byte("top/home/inv\x00"), EndKey: []byte("top/home/inv/"), ListingStartedAt: t2Start, ListingFinishedAt: t2End},
			{StartKey: []byte("top/home/inv0"), EndKey: []byte("top0"), ListingStartedAt: t2Start, ListingFinishedAt: t2End},
		},
	}

	// Bucket child a/b/ refreshed at [t2Start, t2End].
	bucketChildRefreshed := reader.Metadata{
		RefreshedRanges: []reader.RefreshedRange{
			dirRange("a/b/", t2Start, t2End),
		},
	}

	// Bucket full a/ refreshed at [t3Start, t3End].
	bucketFullARefreshed := reader.Metadata{
		RefreshedRanges: []reader.RefreshedRange{
			dirRange("a/", t3Start, t3End),
		},
	}

	// Two adjacent refreshed ranges together covering a/ completely without base remainder.
	fsAdjacentCover := reader.Metadata{
		RefreshedRanges: []reader.RefreshedRange{
			exactRange("a", t1Start, t1End),
			{StartKey: []byte("a/"), EndKey: []byte("a/m"), ListingStartedAt: t1Start, ListingFinishedAt: t1End},
			{StartKey: []byte("a/m"), EndKey: []byte("a0"), ListingStartedAt: t2Start, ListingFinishedAt: t2End},
		},
	}

	// Undated refreshed range on a/b/ (zero ListingStartedAt).
	fsUndatedRefresh := reader.Metadata{
		RefreshedRanges: []reader.RefreshedRange{
			exactRange("a/b", time.Time{}, t2End),
			dirRange("a/b/", time.Time{}, t2End),
		},
	}

	// Unbounded refreshed range from m/ to +infinity.
	bucketUnboundedRefresh := reader.Metadata{
		RefreshedRanges: []reader.RefreshedRange{
			{StartKey: []byte("m/"), EndKey: nil, ListingStartedAt: t2Start, ListingFinishedAt: t2End},
		},
	}

	cases := []struct {
		name        string
		storageType extid.Type
		metadata    reader.Metadata
		baseStart   *time.Time
		baseEnd     *time.Time
		path        string
		kind        observation.Kind
		wantFrom    *time.Time
		wantAt      time.Time
		wantOK      bool
	}{
		// Base-only inventories.
		{
			name:        "filesystem base-only root",
			storageType: extid.Filesystem,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "",
			kind:        observation.KindDirectory,
			wantFrom:    &t0Start,
			wantAt:      t0End,
			wantOK:      true,
		},
		{
			name:        "bucket base-only prefix",
			storageType: extid.Bucket,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a/b/",
			kind:        observation.KindPrefix,
			wantFrom:    &t0Start,
			wantAt:      t0End,
			wantOK:      true,
		},
		{
			name:        "base falls back to metadata coverage times when nil",
			storageType: extid.Filesystem,
			metadata: reader.Metadata{
				Coverage: &reader.Coverage{
					ListingStartedAt:  &t0Start,
					ListingFinishedAt: &t0End,
				},
			},
			path:     "a",
			kind:     observation.KindDirectory,
			wantFrom: &t0Start,
			wantAt:   t0End,
			wantOK:   true,
		},
		{
			name:        "no end time in base or refreshed ranges returns not ok",
			storageType: extid.Filesystem,
			path:        "a",
			kind:        observation.KindDirectory,
			wantOK:      false,
		},

		// Filesystem: child a/b refreshed at [t2Start, t2End] over base [t0Start, t0End].
		{
			name:        "filesystem refreshed folder a/b is fully covered",
			storageType: extid.Filesystem,
			metadata:    fsChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a/b",
			kind:        observation.KindDirectory,
			wantFrom:    &t2Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "filesystem child a/b/c under refreshed range",
			storageType: extid.Filesystem,
			metadata:    fsChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a/b/c",
			kind:        observation.KindFile,
			wantFrom:    &t2Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "filesystem nested directory a/b/c under refreshed range",
			storageType: extid.Filesystem,
			metadata:    fsChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a/b/c",
			kind:        observation.KindDirectory,
			wantFrom:    &t2Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "filesystem ancestor a has partial overlap with base",
			storageType: extid.Filesystem,
			metadata:    fsChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a",
			kind:        observation.KindDirectory,
			wantFrom:    &t0Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "filesystem root has partial overlap with base",
			storageType: extid.Filesystem,
			metadata:    fsChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "",
			kind:        observation.KindDirectory,
			wantFrom:    &t0Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "filesystem untouched sibling x keeps base window",
			storageType: extid.Filesystem,
			metadata:    fsChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "x",
			kind:        observation.KindDirectory,
			wantFrom:    &t0Start,
			wantAt:      t0End,
			wantOK:      true,
		},

		// Filesystem: full refresh of a/ at [t3Start, t3End].
		{
			name:        "filesystem full refresh of a covers a completely",
			storageType: extid.Filesystem,
			metadata:    fsFullARefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a",
			kind:        observation.KindDirectory,
			wantFrom:    &t3Start,
			wantAt:      t3End,
			wantOK:      true,
		},
		{
			name:        "filesystem full refresh of a leaves root spanning base to t3",
			storageType: extid.Filesystem,
			metadata:    fsFullARefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "",
			kind:        observation.KindDirectory,
			wantFrom:    &t0Start,
			wantAt:      t3End,
			wantOK:      true,
		},

		// Filesystem: exact-entry file/symlink/other vs directory at the same path.
		{
			name:        "filesystem file at a ignores subtree range a/b/",
			storageType: extid.Filesystem,
			metadata: reader.Metadata{
				RefreshedRanges: []reader.RefreshedRange{
					dirRange("a/b/", t2Start, t2End),
				},
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "a",
			kind:      observation.KindFile,
			wantFrom:  &t0Start,
			wantAt:    t0End,
			wantOK:    true,
		},
		{
			name:        "filesystem symlink at a ignores subtree range a/b/",
			storageType: extid.Filesystem,
			metadata: reader.Metadata{
				RefreshedRanges: []reader.RefreshedRange{
					dirRange("a/b/", t2Start, t2End),
				},
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "a",
			kind:      observation.KindSymlink,
			wantFrom:  &t0Start,
			wantAt:    t0End,
			wantOK:    true,
		},
		{
			name:        "filesystem other at a ignores subtree range a/b/",
			storageType: extid.Filesystem,
			metadata: reader.Metadata{
				RefreshedRanges: []reader.RefreshedRange{
					dirRange("a/b/", t2Start, t2End),
				},
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "a",
			kind:      observation.KindOther,
			wantFrom:  &t0Start,
			wantAt:    t0End,
			wantOK:    true,
		},
		{
			name:        "filesystem file at a covered solely by exact range a",
			storageType: extid.Filesystem,
			metadata: reader.Metadata{
				RefreshedRanges: []reader.RefreshedRange{
					exactRange("a", t2Start, t2End),
				},
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "a",
			kind:      observation.KindFile,
			wantFrom:  &t2Start,
			wantAt:    t2End,
			wantOK:    true,
		},
		{
			name:        "filesystem directory at a with only exact range a still spans base",
			storageType: extid.Filesystem,
			metadata: reader.Metadata{
				RefreshedRanges: []reader.RefreshedRange{
					exactRange("a", t2Start, t2End),
				},
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "a",
			kind:      observation.KindDirectory,
			wantFrom:  &t0Start,
			wantAt:    t2End,
			wantOK:    true,
		},
		{
			name:        "filesystem absent a checks both exact and subtree",
			storageType: extid.Filesystem,
			metadata: reader.Metadata{
				RefreshedRanges: []reader.RefreshedRange{
					dirRange("a/b/", t2Start, t2End),
				},
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "a",
			kind:      observation.KindAbsent,
			wantFrom:  &t0Start,
			wantAt:    t2End,
			wantOK:    true,
		},

		// Bucket: exact key p vs prefix p/ vs root "".
		{
			name:        "bucket refreshed prefix a/b/ is fully covered",
			storageType: extid.Bucket,
			metadata:    bucketChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a/b/",
			kind:        observation.KindPrefix,
			wantFrom:    &t2Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "bucket object a/b/c inside refreshed prefix",
			storageType: extid.Bucket,
			metadata:    bucketChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a/b/c",
			kind:        observation.KindObject,
			wantFrom:    &t2Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "bucket ancestor prefix a/ spans base to t2",
			storageType: extid.Bucket,
			metadata:    bucketChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a/",
			kind:        observation.KindPrefix,
			wantFrom:    &t0Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "bucket non-slash object a does not overlap a/b/",
			storageType: extid.Bucket,
			metadata:    bucketChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a",
			kind:        observation.KindObject,
			wantFrom:    &t0Start,
			wantAt:      t0End,
			wantOK:      true,
		},
		{
			name:        "bucket root spans base to t2",
			storageType: extid.Bucket,
			metadata:    bucketChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "",
			kind:        observation.KindPrefix,
			wantFrom:    &t0Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "bucket untouched sibling x/ keeps base window",
			storageType: extid.Bucket,
			metadata:    bucketChildRefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "x/",
			kind:        observation.KindPrefix,
			wantFrom:    &t0Start,
			wantAt:      t0End,
			wantOK:      true,
		},
		{
			name:        "bucket full refresh of a/ covers a/ completely",
			storageType: extid.Bucket,
			metadata:    bucketFullARefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a/",
			kind:        observation.KindObjectAndPrefix,
			wantFrom:    &t3Start,
			wantAt:      t3End,
			wantOK:      true,
		},
		{
			name:        "bucket full refresh of a/ leaves root spanning base to t3",
			storageType: extid.Bucket,
			metadata:    bucketFullARefreshed,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "",
			kind:        observation.KindPrefix,
			wantFrom:    &t0Start,
			wantAt:      t3End,
			wantOK:      true,
		},

		// Split refresh around ownOutput folder (Filesystem only).
		{
			name:        "filesystem refresh split around ownOutput leaves zero base remainder for parent",
			storageType: extid.Filesystem,
			metadata:    fsOwnOutputSplit,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "top",
			kind:        observation.KindDirectory,
			wantFrom:    &t2Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "filesystem folder holding ownOutput inside refreshed parent leaves zero base remainder",
			storageType: extid.Filesystem,
			metadata:    fsOwnOutputSplit,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "top/home",
			kind:        observation.KindDirectory,
			wantFrom:    &t2Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "filesystem path at ownOutput itself has empty domain",
			storageType: extid.Filesystem,
			metadata:    fsOwnOutputSplit,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "top/home/inv",
			kind:        observation.KindDirectory,
			wantOK:      false,
		},
		{
			name:        "filesystem path inside ownOutput has empty domain",
			storageType: extid.Filesystem,
			metadata:    fsOwnOutputSplit,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "top/home/inv/parts",
			kind:        observation.KindDirectory,
			wantOK:      false,
		},

		// Adjacent refreshed ranges covering a folder without base remainder.
		{
			name:        "filesystem adjacent refreshed ranges span t1 to t2 without base",
			storageType: extid.Filesystem,
			metadata:    fsAdjacentCover,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a",
			kind:        observation.KindDirectory,
			wantFrom:    &t1Start,
			wantAt:      t2End,
			wantOK:      true,
		},

		// Undated base or undated refreshed range.
		{
			name:        "undated base alone produces nil from and base end",
			storageType: extid.Bucket,
			baseStart:   nil,
			baseEnd:     &t0End,
			path:        "a/",
			kind:        observation.KindPrefix,
			wantFrom:    nil,
			wantAt:      t0End,
			wantOK:      true,
		},
		{
			name:        "undated base with partial refresh produces nil from for ancestor",
			storageType: extid.Bucket,
			metadata:    bucketChildRefreshed,
			baseStart:   nil,
			baseEnd:     &t0End,
			path:        "a/",
			kind:        observation.KindPrefix,
			wantFrom:    nil,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "undated base with fully covered child keeps child start",
			storageType: extid.Bucket,
			metadata:    bucketChildRefreshed,
			baseStart:   nil,
			baseEnd:     &t0End,
			path:        "a/b/",
			kind:        observation.KindPrefix,
			wantFrom:    &t2Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "undated refreshed range produces nil from for covered child",
			storageType: extid.Filesystem,
			metadata:    fsUndatedRefresh,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a/b",
			kind:        observation.KindDirectory,
			wantFrom:    nil,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "undated refreshed range produces nil from for ancestor despite dated base",
			storageType: extid.Filesystem,
			metadata:    fsUndatedRefresh,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "a",
			kind:        observation.KindDirectory,
			wantFrom:    nil,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "undated refreshed range does not affect untouched sibling",
			storageType: extid.Filesystem,
			metadata:    fsUndatedRefresh,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "x",
			kind:        observation.KindDirectory,
			wantFrom:    &t0Start,
			wantAt:      t0End,
			wantOK:      true,
		},

		// Scoped inventory clipping to scopeKey(metadata).
		{
			name:        "scoped inventory clips root to scope so refreshed scope drops base",
			storageType: extid.Filesystem,
			metadata: reader.Metadata{
				Scope: prefixScope("a/b/"),
				RefreshedRanges: []reader.RefreshedRange{
					dirRange("a/b/", t2Start, t2End),
				},
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "",
			kind:      observation.KindDirectory,
			wantFrom:  &t2Start,
			wantAt:    t2End,
			wantOK:    true,
		},
		{
			name:        "scoped inventory clips scoped folder a/b to scope prefix",
			storageType: extid.Filesystem,
			metadata: reader.Metadata{
				Scope: prefixScope("a/b/"),
				RefreshedRanges: []reader.RefreshedRange{
					dirRange("a/b/", t2Start, t2End),
				},
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "a/b",
			kind:      observation.KindDirectory,
			wantFrom:  &t2Start,
			wantAt:    t2End,
			wantOK:    true,
		},
		{
			name:        "scoped inventory ignores refreshed range outside scope",
			storageType: extid.Bucket,
			metadata: reader.Metadata{
				Scope: prefixScope("a/b/"),
				RefreshedRanges: []reader.RefreshedRange{
					dirRange("x/", t2Start, t2End),
				},
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "",
			kind:      observation.KindPrefix,
			wantFrom:  &t0Start,
			wantAt:    t0End,
			wantOK:    true,
		},
		{
			name:        "scoped inventory returns not ok for path outside scope",
			storageType: extid.Bucket,
			metadata: reader.Metadata{
				Scope: prefixScope("a/b/"),
			},
			baseStart: &t0Start,
			baseEnd:   &t0End,
			path:      "x/",
			kind:      observation.KindPrefix,
			wantOK:    false,
		},

		// Unbounded refreshed range (EndKey == nil).
		{
			name:        "unbounded refreshed range covers keys past its start",
			storageType: extid.Bucket,
			metadata:    bucketUnboundedRefresh,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "z/",
			kind:        observation.KindPrefix,
			wantFrom:    &t2Start,
			wantAt:      t2End,
			wantOK:      true,
		},
		{
			name:        "unbounded refreshed range leaves root spanning base to t2",
			storageType: extid.Bucket,
			metadata:    bucketUnboundedRefresh,
			baseStart:   &t0Start,
			baseEnd:     &t0End,
			path:        "",
			kind:        observation.KindPrefix,
			wantFrom:    &t0Start,
			wantAt:      t2End,
			wantOK:      true,
		},

		// Time normalization (UTC microsecond truncation via storage.Instant).
		{
			name:        "instants are normalized to UTC microseconds",
			storageType: extid.Bucket,
			metadata: reader.Metadata{
				RefreshedRanges: []reader.RefreshedRange{
					dirRange("a/",
						time.Date(2026, 12, 1, 14, 0, 0, 123456789, time.FixedZone("UTC+2", 2*3600)),
						time.Date(2026, 12, 1, 14, 5, 0, 987654321, time.FixedZone("UTC+2", 2*3600)),
					),
				},
			},
			path:     "a/",
			kind:     observation.KindPrefix,
			wantFrom: new(time.Date(2026, 12, 1, 12, 0, 0, 123456000, time.UTC)),
			wantAt:   time.Date(2026, 12, 1, 12, 5, 0, 987654000, time.UTC),
			wantOK:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotFrom, gotAt, gotOK := observationRangeWindow(
				tc.storageType,
				tc.metadata,
				tc.baseStart,
				tc.baseEnd,
				tc.path,
				tc.kind,
			)
			if gotOK != tc.wantOK {
				t.Fatalf("ok = %v, want %v (from=%v, at=%v)", gotOK, tc.wantOK, gotFrom, gotAt)
			}
			if !tc.wantOK {
				if gotFrom != nil || !gotAt.IsZero() {
					t.Fatalf("not-ok result returned non-zero times: from=%v, at=%v", gotFrom, gotAt)
				}
				return
			}
			if tc.wantFrom == nil {
				if gotFrom != nil {
					t.Errorf("from = %v, want nil", *gotFrom)
				}
			} else if gotFrom == nil || !gotFrom.Equal(*tc.wantFrom) || gotFrom.Location() != time.UTC {
				t.Errorf("from = %v, want %v (UTC)", gotFrom, *tc.wantFrom)
			}
			if !gotAt.Equal(tc.wantAt) || gotAt.Location() != time.UTC {
				t.Errorf("at = %v, want %v (UTC)", gotAt, tc.wantAt)
			}
		})
	}
}

func TestEndedWithWalkAlignsBeganAndEnded(t *testing.T) {
	outerStart := time.Date(2026, 12, 26, 14, 3, 8, 724030000, time.UTC)
	walkStart := time.Date(2026, 12, 26, 14, 3, 8, 724621000, time.UTC)
	walkEnd := time.Date(2026, 12, 26, 14, 3, 8, 728545000, time.UTC)
	outerEnd := time.Date(2026, 12, 26, 14, 3, 8, 729100000, time.UTC)

	read := storage.PathRead{BeganAt: outerStart, EndedAt: outerEnd}
	got := endedWithWalk(read, listing.WalkSummary{
		Evidence: listing.Evidence{Started: &walkStart, Finished: &walkEnd},
	})
	if !got.BeganAt.Equal(walkStart) || !got.EndedAt.Equal(walkEnd) {
		t.Fatalf("endedWithWalk = [%v, %v], want [%v, %v]", got.BeganAt, got.EndedAt, walkStart, walkEnd)
	}
	// Reading back the same RefreshedRange from the inventory must tie the
	// live observation rather than replacing it.
	live := storage.ExistingObservation{
		ObservedFrom: &got.BeganAt,
		ObservedAt:   &got.EndedAt,
		Kind:         observation.KindDirectory,
		Coverage:     observation.CoverageFull,
		Source:       storage.ObservationSourceLive,
	}
	fromInv := storage.CandidateObservation{
		ObservedFrom: &walkStart,
		ObservedAt:   walkEnd,
		Kind:         observation.KindDirectory,
		Coverage:     observation.CoverageFull,
		Source:       storage.ObservationSourceInventory,
	}
	if storage.ShouldReplaceObservation(live, fromInv, storage.SettleOptions{}) {
		t.Fatal("inventory read of the same RefreshedRange replaced the live observation that wrote it")
	}
}
