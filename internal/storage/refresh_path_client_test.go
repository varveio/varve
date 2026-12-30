// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

type fakePatchDropOff struct {
	mu           sync.Mutex
	files        map[string]string
	ended        int
	recording    int
	notRecorded  int
	closed       int
	endErr       error
	openErr      error
	openCheckErr error
}

func (d *fakePatchDropOff) Origin() InventoryOrigin { return "" }
func (d *fakePatchDropOff) MaxBytes() int64         { return 1 << 30 }
func (d *fakePatchDropOff) OpenFile(name string) (*os.File, error) {
	if path, ok := d.files[name]; ok {
		return os.Open(path)
	}
	return nil, os.ErrNotExist
}
func (d *fakePatchDropOff) Reserve(context.Context, int64) error { return nil }
func (d *fakePatchDropOff) Recording(context.Context) error {
	d.mu.Lock()
	d.recording++
	d.mu.Unlock()
	return nil
}
func (d *fakePatchDropOff) NotRecorded(context.Context) error {
	d.mu.Lock()
	d.notRecorded++
	d.mu.Unlock()
	return nil
}
func (d *fakePatchDropOff) End(context.Context) error {
	d.mu.Lock()
	d.ended++
	d.mu.Unlock()
	return d.endErr
}
func (d *fakePatchDropOff) Close() {
	d.mu.Lock()
	d.closed++
	d.mu.Unlock()
}

type fakePatchDropOffs struct {
	drop *fakePatchDropOff
}

func (f fakePatchDropOffs) Open(ctx context.Context, opening DropOffOpening) (DropOff, error) {
	if f.drop.openErr != nil {
		return nil, f.drop.openErr
	}
	if opening.Check != nil {
		if err := opening.Check(ctx, ""); err != nil {
			return nil, err
		}
	}
	if f.drop.openCheckErr != nil {
		return nil, f.drop.openCheckErr
	}
	return f.drop, nil
}

func (f fakePatchDropOffs) CommitTurn(context.Context) (func(), error) {
	return func() {}, nil
}

// TestReadPatchManifestC14 verifies C14's three refusal rows: missing
// patch.json (not_a_patch), oversized patch.json (not_a_patch), and digest
// mismatch (digest_mismatch).
func TestReadPatchManifestC14(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(`{"parts":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	goodSum := sha256.Sum256([]byte(`{"parts":[]}`))
	goodHex := hex.EncodeToString(goodSum[:])

	oversized := filepath.Join(dir, "big.json")
	f, err := os.Create(oversized)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxPatchManifestBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	// Missing patch.json -> not_a_patch.
	if _, err := readPatchManifest(&fakePatchDropOff{files: map[string]string{}}, goodHex); err == nil {
		t.Fatal("missing patch.json succeeded")
	} else if refusal, ok := errors.AsType[*PatchRefusal](err); !ok || refusal.Reason != PatchReasonNotAPatch {
		t.Errorf("missing patch.json = %v, want not_a_patch", err)
	}

	// Oversized patch.json -> not_a_patch.
	if _, err := readPatchManifest(&fakePatchDropOff{files: map[string]string{PatchManifestName: oversized}}, goodHex); err == nil {
		t.Fatal("oversized patch.json succeeded")
	} else if refusal, ok := errors.AsType[*PatchRefusal](err); !ok || refusal.Reason != PatchReasonNotAPatch {
		t.Errorf("oversized patch.json = %v, want not_a_patch", err)
	}

	// Wrong digest -> digest_mismatch.
	if _, err := readPatchManifest(&fakePatchDropOff{files: map[string]string{PatchManifestName: good}}, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong digest succeeded")
	} else if refusal, ok := errors.AsType[*PatchRefusal](err); !ok || refusal.Reason != PatchReasonDigestMismatch {
		t.Errorf("wrong digest = %v, want digest_mismatch", err)
	}

	// Matching digest -> succeeds.
	data, err := readPatchManifest(&fakePatchDropOff{files: map[string]string{PatchManifestName: good}}, goodHex)
	if err != nil || string(data) != `{"parts":[]}` {
		t.Fatalf("valid patch.json = (%q, %v)", data, err)
	}
}

// fakePatchRepo is a minimal RefreshRepository for unit testing C5-C13,
// patchTurn ordering, 30-minute timeout, and drop-off End/Recording invariants.
type fakePatchRepo struct {
	RefreshRepository
	mu         sync.Mutex
	bucket     BucketRecord
	inUse      InventoryInUse
	hasInUse   bool
	paths      map[string]PathRecord
	publishErr error
	publishVer error
	settleVer  bool
	published  int
	onPublish  func()
}

func (r *fakePatchRepo) GetBucketByID(_ context.Context, _ extid.Payload) (BucketRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bucket, nil
}
func (r *fakePatchRepo) InventoryInUse(context.Context, extid.StorageID) (InventoryInUse, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inUse, r.hasInUse, nil
}
func (r *fakePatchRepo) GetRegisteredPath(_ context.Context, _ extid.StorageOrMachineID, path string) (PathRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.paths[path]
	if !ok {
		return PathRecord{}, ErrPathRecordNotFound
	}
	return rec, nil
}
func (r *fakePatchRepo) RegisteredPathsUnder(_ context.Context, _ extid.StorageID, path string) ([]RegisteredPathState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var rows []RegisteredPathState
	for p, rec := range r.paths {
		if p == path || strings.HasPrefix(p, path) {
			state := RegisteredPathState{Path: p, RegisteredAt: rec.RegisteredAt, Automatic: rec.RegistrationMethod.Automatic()}
			if rec.Observation != nil {
				obsAt := rec.Observation.ObservedAt
				state.ObservedFrom = InstantPtr(rec.Observation.ObservedFrom)
				state.ObservedAt = &obsAt
				state.Kind = rec.Observation.Kind
				state.Coverage = rec.Observation.Coverage
				state.Source = rec.Observation.Source
				if ver, ok := rec.Observation.FromVersion(); ok {
					state.InventoryID = &ver.InventoryID
				}
			}
			rows = append(rows, state)
		}
	}
	return rows, nil
}
func (r *fakePatchRepo) InventoryAttachmentBinding(context.Context, extid.StorageID) (RefreshBinding, error) {
	return NewBucketRefreshBinding(BucketRefreshBinding{Provider: BucketProviderS3, Namespace: "aws", Name: "b", Options: map[string]string{"region": "us-east-1", "path_style": "true"}})
}
func (r *fakePatchRepo) PublishPathRefresh(_ context.Context, _ extid.StorageID, _ PathRead) (PathRefreshResult, error) {
	r.mu.Lock()
	err := r.publishErr
	cb := r.onPublish
	if err == nil {
		r.published++
	}
	r.mu.Unlock()
	if cb != nil {
		cb()
	}
	return PathRefreshResult{UpdatedCount: 1, Unchanged: []UnchangedPath{}}, err
}
func (r *fakePatchRepo) PublishInventoryVersion(ctx context.Context, id extid.StorageID, u InventoryVersionUpdate) (PathRefreshResult, error) {
	if r.settleVer {
		rows, err := r.RegisteredPathsUnder(ctx, id, u.Read.Path)
		if err != nil {
			return PathRefreshResult{}, err
		}
		settled, err := u.Read.Settle(rows)
		if err != nil {
			return PathRefreshResult{}, err
		}
		r.mu.Lock()
		r.published++
		r.mu.Unlock()
		return settled.Result, nil
	}
	r.mu.Lock()
	err := r.publishVer
	cb := r.onPublish
	if err == nil {
		r.published++
	}
	r.mu.Unlock()
	if cb != nil {
		cb()
	}
	return PathRefreshResult{InventoryID: &u.Expected.InventoryID, UpdatedCount: 1, Unchanged: []UnchangedPath{}}, err
}

type fakePatchWriter struct {
	captureFn func(context.Context) (bool, error)
	prepareFn func(context.Context, PathRead) (*InventoryVersionUpdate, error)
}

func (w fakePatchWriter) CaptureRange(ctx context.Context, _ extid.StorageID, _ string, _ InventoryInUse, _ CaptureMode) (bool, error) {
	if w.captureFn != nil {
		return w.captureFn(ctx)
	}
	return true, nil
}
func (w fakePatchWriter) PrepareVersion(ctx context.Context, read PathRead, _ []SavedAncestor) (*InventoryVersionUpdate, error) {
	if w.prepareFn != nil {
		return w.prepareFn(ctx, read)
	}
	return &InventoryVersionUpdate{
		Expected:       InventoryVersion{InventoryID: extid.Payload{1}, ManifestSHA256: strings.Repeat("a", 64)},
		ManifestSHA256: strings.Repeat("b", 64),
		PublishedAt:    read.EndedAt,
		Totals:         InventoryTotals{ObjectCount: new(int64(1))},
		Coverage:       InventoryCoverageFull,
		Read:           read,
	}, nil
}

type fakePatchResolver struct {
	RefreshResolver
	writer  RangeVersionWriter
	offerFn func(context.Context, extid.StorageID, RefreshBinding, string, InventoryInUse) (*InventoryBase, error)
}

func (f fakePatchResolver) OfferInventoryBase(ctx context.Context, id extid.StorageID, binding RefreshBinding, path string, inUse InventoryInUse) (*InventoryBase, error) {
	if f.offerFn != nil {
		return f.offerFn(ctx, id, binding, path, inUse)
	}
	return nil, nil
}
func (f fakePatchResolver) PatchWriter(extid.StorageID, RefreshBinding, ReceivedPatch) RangeVersionWriter {
	return f.writer
}

// TestBeginPathRefreshVersionPlanning verifies that planning a client refresh
// of a Bucket refuses an unregistered exact key (without a trailing slash)
// with ErrPathRecordNotFound without offering an inventory base, while
// planning an unregistered prefix (ending in "/") or a manually registered
// exact key into the inventory in use.
func TestBeginPathRefreshVersionPlanning(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	invID := extid.Payload{1}
	baseVer := InventoryVersion{InventoryID: invID, ManifestSHA256: strings.Repeat("a", 64)}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	offeredBase := &InventoryBase{InventoryVersion: baseVer, Manifest: []byte(`{}`)}

	for _, tc := range []struct {
		name        string
		path        string
		method      RegistrationMethod
		registered  bool
		includeBase bool
		wantErr     error
		wantPlan    PathRefreshPlan
		wantBase    *InventoryBase
		wantOffers  int
	}{
		{
			name:        "unregistered key without trailing slash",
			path:        "notes.txt",
			includeBase: true,
			wantErr:     ErrPathRecordNotFound,
		},
		{
			name:        "unregistered key without trailing slash and includeBase false",
			path:        "notes.txt",
			includeBase: false,
			wantErr:     ErrPathRecordNotFound,
		},
		{
			name:        "unregistered prefix with trailing slash",
			path:        "notes/",
			includeBase: true,
			wantPlan:    PathRefreshPlan{BeganAt: now, Paths: []string{"notes/"}, Registered: false, InventoryBase: &baseVer},
			wantBase:    offeredBase,
			wantOffers:  1,
		},
		{
			name:        "manually registered key without trailing slash",
			path:        "notes.txt",
			registered:  true,
			method:      RegisteredManually,
			includeBase: true,
			wantPlan:    PathRefreshPlan{BeganAt: now, Paths: []string{"notes.txt"}, Registered: true, InventoryBase: &baseVer},
			wantBase:    offeredBase,
			wantOffers:  1,
		},
		{
			name:        "automatically registered prefix counts as unregistered",
			path:        "notes/",
			registered:  true,
			method:      RegisteredByObjectCount,
			includeBase: true,
			wantPlan:    PathRefreshPlan{BeganAt: now, Paths: []string{"notes/"}, Registered: false, InventoryBase: &baseVer},
			wantBase:    offeredBase,
			wantOffers:  1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakePatchRepo{
				bucket: BucketRecord{Provider: BucketProviderS3, Name: "b", LiveListing: true, Reader: ReaderClient},
				inUse: InventoryInUse{
					ID: invID, Completed: true,
					Handle: &InventoryHandleRecord{InventoryID: &invID, ManifestSHA256: baseVer.ManifestSHA256, Managed: true},
				},
				hasInUse: true,
				paths:    map[string]PathRecord{},
			}
			if tc.registered {
				repo.paths[tc.path] = PathRecord{Path: tc.path, RegisteredAt: now.Add(-time.Hour), RegistrationMethod: tc.method}
			}

			offers := 0
			resolver := fakePatchResolver{
				offerFn: func(context.Context, extid.StorageID, RefreshBinding, string, InventoryInUse) (*InventoryBase, error) {
					offers++
					return offeredBase, nil
				},
			}
			ref := NewRefresher(repo, resolver, nil, func() time.Time { return now })

			plan, base, err := ref.BeginPathRefresh(t.Context(), id, tc.path, tc.includeBase)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("BeginPathRefresh err = %v, want %v", err, tc.wantErr)
			}
			if !reflect.DeepEqual(plan, tc.wantPlan) {
				t.Errorf("plan = %+v, want %+v", plan, tc.wantPlan)
			}
			if !reflect.DeepEqual(base, tc.wantBase) {
				t.Errorf("base = %+v, want %+v", base, tc.wantBase)
			}
			if offers != tc.wantOffers {
				t.Errorf("OfferInventoryBase calls = %d, want %d", offers, tc.wantOffers)
			}
		})
	}
}

// TestCompletePathRefreshPatchLifecycleAndOrder verifies C10 before C11 during
// patchTurn wait, automatic registrations not refusing C10, C13 require_full
// with rule 2 before CaptureRange, 30-minute timeout returning 408 without
// spending the plan, no Recording/NotRecorded marks, and End called only on
// success.
func TestCompletePathRefreshPatchLifecycleAndOrder(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	invID := extid.Payload{1}
	baseVer := InventoryVersion{InventoryID: invID, ManifestSHA256: strings.Repeat("a", 64)}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	newFixture := func(registered bool) (*Refresher, *fakePatchRepo, *fakePatchDropOff, ClientRefresh) {
		repo := &fakePatchRepo{
			bucket: BucketRecord{Provider: BucketProviderS3, Name: "b", LiveListing: true, Reader: ReaderClient},
			inUse: InventoryInUse{
				ID: invID, Completed: true,
				Handle: &InventoryHandleRecord{InventoryID: &invID, ManifestSHA256: baseVer.ManifestSHA256, Managed: true},
			},
			hasInUse: true,
			paths:    map[string]PathRecord{},
		}
		if registered {
			repo.paths["logs/"] = PathRecord{Path: "logs/", RegisteredAt: now.Add(-time.Hour), RegistrationMethod: RegisteredManually}
		}
		drop := &fakePatchDropOff{files: map[string]string{}}
		ref := NewRefresher(repo, fakePatchResolver{writer: fakePatchWriter{}}, nil, func() time.Time { return now })
		req := ClientRefresh{
			Plan: PathRefreshPlan{BeganAt: now.Add(-time.Minute), Paths: []string{"logs/"}, Registered: registered, InventoryBase: &baseVer},
			Results: []ClientPathResult{{
				Path: "logs/", Reached: true,
				Observation: &ClientObservation{
					Kind: observation.KindPrefix, Coverage: observation.CoverageFull,
					Subtree: &StatsRecord{Count: 1, SizeBytes: new(int64(10))}, Exclusions: &observation.Exclusions{},
				},
			}},
			Patch: &ClientPatchDropOff{
				DropOffs: fakePatchDropOffs{drop: drop}, Handle: "h1",
				ManifestSHA256: strings.Repeat("c", 64), PlanTokenDigest: strings.Repeat("d", 64),
			},
		}
		return ref, repo, drop, req
	}

	t.Run("success calls End once and never calls Recording or NotRecorded", func(t *testing.T) {
		ref, _, drop, req := newFixture(true)
		var state PublicationState
		outcome, err := ref.CompletePathRefresh(t.Context(), id, "logs/", req, &state)
		if err != nil || state != PublicationPublished || outcome.State != PublicationPublished {
			t.Fatalf("CompletePathRefresh = (%+v, %v), state=%v", outcome, err, state)
		}
		if drop.ended != 1 || drop.recording != 0 || drop.notRecorded != 0 || drop.closed != 1 {
			t.Errorf("drop counts = ended:%d recording:%d notRecorded:%d closed:%d, want 1,0,0,1", drop.ended, drop.recording, drop.notRecorded, drop.closed)
		}
	})

	t.Run("uncertain publication does not call End and sets PublicationUncertain", func(t *testing.T) {
		ref, repo, drop, req := newFixture(true)
		repo.publishVer = errors.New("db commit lost")
		var state PublicationState
		_, err := ref.CompletePathRefresh(t.Context(), id, "logs/", req, &state)
		if err == nil || state != PublicationUncertain {
			t.Fatalf("CompletePathRefresh = %v, state=%v, want err + PublicationUncertain", err, state)
		}
		if drop.ended != 0 || drop.recording != 0 || drop.notRecorded != 0 {
			t.Errorf("drop counts = ended:%d recording:%d notRecorded:%d, want 0,0,0", drop.ended, drop.recording, drop.notRecorded)
		}
	})

	t.Run("C10 manual registration during patchTurn wait precedes C11 inventory_changed", func(t *testing.T) {
		ref, repo, _, req := newFixture(false)
		// Hold patchTurn until the waiter hits onPatchTurnWait.
		releaseFirst, err := ref.takePatchTurn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		waiting := make(chan struct{})
		ref.SetOnPatchTurnWait(func() { close(waiting) })

		done := make(chan error, 1)
		var state PublicationState
		go func() {
			_, err := ref.CompletePathRefresh(t.Context(), id, "logs/", req, &state)
			done <- err
		}()
		<-waiting
		// Both register logs/ manually (C10) AND change inventory in use (C11).
		repo.mu.Lock()
		repo.paths["logs/"] = PathRecord{Path: "logs/", RegisteredAt: now, RegistrationMethod: RegisteredManually}
		repo.inUse.Handle.ManifestSHA256 = strings.Repeat("f", 64)
		repo.mu.Unlock()
		releaseFirst()

		err = <-done
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodePathRefreshConflict || failure.Details()["reason"] != ReasonPathRegistered {
			t.Fatalf("err = %v, want PATH_REFRESH_CONFLICT path_registered (C10 before C11)", err)
		}
		if state != PublicationNotPublished {
			t.Errorf("state = %v, want PublicationNotPublished", state)
		}
	})

	t.Run("automatic registration at unregistered target does not trip C10", func(t *testing.T) {
		ref, repo, drop, req := newFixture(false)
		repo.paths["logs/"] = PathRecord{Path: "logs/", RegisteredAt: now, RegistrationMethod: RegisteredByObjectCount}
		var state PublicationState
		if _, err := ref.CompletePathRefresh(t.Context(), id, "logs/", req, &state); err != nil {
			t.Fatalf("automatic registration refused C10: %v", err)
		}
		if drop.ended != 1 {
			t.Errorf("drop.ended = %d, want 1", drop.ended)
		}
	})

	t.Run("30-minute deadline ends patchTurn wait with 408 and keeps drop-off open", func(t *testing.T) {
		ref, _, drop, req := newFixture(true)
		ref.SetPatchAllowance(30 * time.Millisecond)
		releaseFirst, err := ref.takePatchTurn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer releaseFirst()

		var state PublicationState
		_, err = ref.CompletePathRefresh(t.Context(), id, "logs/", req, &state)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.HTTPStatus() != http.StatusRequestTimeout {
			t.Fatalf("err = %v, want 408 INVALID_REQUEST", err)
		}
		if state != PublicationNotPublished || drop.ended != 0 {
			t.Errorf("state=%v, drop.ended=%d, want NotPublished and 0", state, drop.ended)
		}
	})

	t.Run("C13 require_full with rule 2 refuses before CaptureRange", func(t *testing.T) {
		ref, repo, _, req := newFixture(false)
		// A child path under logs/ has a later observation naming invID (rule 2
		// means it will NOT be superseded, so truncated observation fails require_full).
		later := now.Add(5 * time.Minute)
		repo.paths["logs/sub/"] = PathRecord{
			Path: "logs/sub/", RegisteredAt: now.Add(-time.Hour), RegistrationMethod: RegisteredManually,
			Observation: &ObservationRecord{
				Kind: observation.KindPrefix, Coverage: observation.CoverageFull, ObservedFrom: &later, ObservedAt: later,
				Source: ObservationSourceInventory, InventoryID: &invID, Run: baseVer.ManifestSHA256,
			},
		}
		req.Plan.Paths = []string{"logs/", "logs/sub/"}
		req.RequireFull = true
		req.Results = []ClientPathResult{
			req.Results[0],
			{
				Path: "logs/sub/", Reached: true,
				Observation: &ClientObservation{
					Kind: observation.KindPrefix, Coverage: observation.CoverageTruncated,
					Subtree: &StatsRecord{Count: 1, SizeBytes: new(int64(10))}, Exclusions: &observation.Exclusions{},
				},
			},
		}
		captureCalled := false
		ref.resolver = fakePatchResolver{writer: fakePatchWriter{captureFn: func(context.Context) (bool, error) {
			captureCalled = true
			return true, nil
		}}}
		_, err := ref.CompletePathRefresh(t.Context(), id, "logs/", req, nil)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeIncompleteCoverage {
			t.Fatalf("err = %v, want INCOMPLETE_COVERAGE", err)
		}
		if captureCalled {
			t.Error("CaptureRange was called despite C13 require_full refusal")
		}
	})

	t.Run("newly manual target and child after C13 with require_full and allow_new_registrations returns PATH_REFRESH_CONFLICT", func(t *testing.T) {
		ref, repo, drop, req := newFixture(false)
		repo.settleVer = true
		req.RequireFull = true
		req.AllowNewRegistrations = true
		ref.resolver = fakePatchResolver{writer: fakePatchWriter{
			prepareFn: func(_ context.Context, read PathRead) (*InventoryVersionUpdate, error) {
				// After C13 passes and before publication commits, both the
				// unregistered target and a child become manually registered.
				repo.mu.Lock()
				repo.paths["logs/"] = PathRecord{Path: "logs/", RegisteredAt: now, RegistrationMethod: RegisteredManually}
				repo.paths["logs/late/"] = PathRecord{Path: "logs/late/", RegisteredAt: now, RegistrationMethod: RegisteredManually}
				repo.mu.Unlock()
				return &InventoryVersionUpdate{
					Expected:       baseVer,
					ManifestSHA256: strings.Repeat("b", 64),
					PublishedAt:    read.EndedAt,
					Totals:         InventoryTotals{ObjectCount: new(int64(1))},
					Coverage:       InventoryCoverageFull,
					Read:           read,
				}, nil
			},
		}}

		var state PublicationState
		_, err := ref.CompletePathRefresh(t.Context(), id, "logs/", req, &state)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodePathRefreshConflict || failure.Details()["reason"] != ReasonPathRegistered {
			t.Fatalf("err = %v, want PATH_REFRESH_CONFLICT path_registered", err)
		}
		if state != PublicationNotPublished || drop.ended != 0 {
			t.Errorf("state=%v, drop.ended=%d, want NotPublished and 0", state, drop.ended)
		}
	})

	t.Run("unregistered truncated figures-only completion with child registered during read returns PATH_REFRESH_CONFLICT", func(t *testing.T) {
		ref, repo, _, req := newFixture(false)
		req.Patch = nil
		req.Results = []ClientPathResult{{
			Path: "logs/", Reached: true,
			Observation: &ClientObservation{
				Kind: observation.KindPrefix, Coverage: observation.CoverageTruncated,
				Subtree: &StatsRecord{Count: 1, SizeBytes: new(int64(10))}, Exclusions: &observation.Exclusions{},
			},
		}}
		// A child is registered under the unregistered target after BeginPathRefresh.
		repo.paths["logs/late/"] = PathRecord{Path: "logs/late/", RegisteredAt: now, RegistrationMethod: RegisteredManually}

		var state PublicationState
		_, err := ref.CompletePathRefresh(t.Context(), id, "logs/", req, &state)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodePathRefreshConflict || failure.Details()["reason"] != ReasonPathRegistered {
			t.Fatalf("err = %v, want PATH_REFRESH_CONFLICT path_registered", err)
		}
		if state != PublicationNotPublished {
			t.Errorf("state=%v, want PublicationNotPublished", state)
		}
	})
}
