// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
)

// leaving is an admission (Options.Admit) that admits each read until it is
// armed, and then ends its caller's context at the at-th read from then on,
// as a client that leaves while its read waits, and fails that read with
// the context's cause, as a host's admission does.
type leaving struct {
	mu    sync.Mutex
	at    int
	asked int
	left  bool
	leave context.CancelCauseFunc
}

// arm makes the at-th read from now on end its caller's context with leave.
func (hook *leaving) arm(at int, leave context.CancelCauseFunc) {
	hook.mu.Lock()
	defer hook.mu.Unlock()
	hook.at, hook.asked, hook.left, hook.leave = at, 0, false, leave
}

// disarm admits every read again and reports whether the caller left.
func (hook *leaving) disarm() bool {
	hook.mu.Lock()
	defer hook.mu.Unlock()
	hook.at, hook.leave = 0, nil
	return hook.left
}

func (hook *leaving) AdmitRead(ctx context.Context) (context.Context, func(), error) {
	hook.mu.Lock()
	defer hook.mu.Unlock()
	if hook.at == 0 {
		return ctx, func() {}, nil
	}
	hook.asked++
	if hook.asked != hook.at {
		return ctx, func() {}, nil
	}
	hook.left = true
	hook.leave(errGone)
	return nil, nil, context.Cause(ctx)
}

func (*leaving) AdmitWrite(context.Context) error { return nil }

// TestASettlementWhoseReaderLeavesIsLeftForTheNextReader settles a
// completed listing whose process died before it settled it, through a
// composition whose admission (Options.Admit) ends the context of the
// reader that settles it, at its read of the listing or at the read that
// puts it in use. The settlement records nothing: the inventory stays
// active and not in use, with no use_error. The next reader settles it
// completed and in use.
func TestASettlementWhoseReaderLeavesIsLeftForTheNextReader(t *testing.T) {
	for _, at := range []int{1, 2} {
		t.Run("at read "+strconv.Itoa(at), func(t *testing.T) {
			record := newListerRecord(t)
			hook := new(leaving)
			record.limits.admission = hook
			id := record.orphanedListing(t)

			ctx, leave := context.WithCancelCause(t.Context())
			defer leave(nil)
			hook.arm(at, leave)
			response := httptest.NewRecorder()
			apiHandler(record.backend).ServeHTTP(response, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/inventories/"+extid.NewInventoryID(id).String(), http.NoBody))
			if !hook.disarm() {
				t.Fatalf("the reader never read the listing: %d %s", response.Code, response.Body)
			}

			stored, err := record.store.GetInventoryRecord(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if !stored.Status.Active() || stored.InUse || stored.UseError != nil {
				t.Fatalf("recorded once its reader left: status %s, in use %t, use_error %+v; want it active, with nothing recorded", stored.Status, stored.InUse, stored.UseError)
			}
			if settled := record.Inventory(t, extid.NewInventoryID(id).String()); settled["status"] != "completed" || settled["in_use"] != true {
				t.Fatalf("getInventory by the next reader = %v, want it completed and in use", settled)
			}
		})
	}
}

// orphanedListing is a managed inventory of work pending, whose folder
// holds a completed listing of work and the report of its first attempt,
// as a listing whose process died once it had listed leaves it: no
// process carries it, and the next reader settles it.
func (record *listerRecord) orphanedListing(t *testing.T) extid.Payload {
	t.Helper()
	completed, _ := record.CompletedListing(t)
	workID := record.WorkID(t)
	id := extid.Payload{0xa0, 1}
	if _, created, err := record.store.InsertPendingInventory(t.Context(), storage.PendingInventory{ID: id, StorageID: workID, RequestedAt: time.Now().UTC()}); err != nil || !created {
		t.Fatalf("insert pending inventory = (%t, %v)", created, err)
	}
	from := swathlist.NewInventoryFiles(record.home.InventoriesDirectory(), workID.String(), completed)
	to := swathlist.NewInventoryFiles(record.home.InventoriesDirectory(), workID.String(), extid.NewInventoryID(id).String())
	if err := os.CopyFS(to.Folder(), os.DirFS(from.Folder())); err != nil {
		t.Fatal(err)
	}
	report, err := os.ReadFile(from.ReportPath(1))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to.ReportPath(1), report, 0o600); err != nil {
		t.Fatal(err)
	}
	// The in-process lister records no child in its owner lock file.
	if err := os.WriteFile(to.OwnerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return id
}

// panickingContext is a context whose Err panics, as a read that panics
// as soon as it looks at its context does.
type panickingContext struct {
	context.Context
}

func (panickingContext) Err() error {
	panic("the read panicked")
}

// TestAReadThatPanicsGivesItsAdmissionBack admits each read under a
// context that panics once the read looks at it, before a source it
// resolves or a capture it arms holds the admission: each read panics,
// and its admission is given back once. The capture lets go of the
// inventory's versions too, so that its files can be removed.
func TestAReadThatPanicsGivesItsAdmissionBack(t *testing.T) {
	ctx := t.Context()
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	handle := fixtureHandle(t, directory)
	bucket, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	var admitted, released atomic.Int32
	admit := storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
		admitted.Add(1)
		return ctx, func() { released.Add(1) }, nil
	})
	reads := New(store, Options{RecordHome: string(home), Admit: admit})
	t.Cleanup(func() { _ = reads.Close() })
	resolver := reads.Resolver("test")

	files := swathlist.NewInventoryFiles(t.TempDir(), bucketID.String(), "inv_test")
	if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(files.Folder(), os.DirFS(directory)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.OwnerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	managed := fixtureHandle(t, files.Folder())
	managed.Managed = true
	browser := newInventoryBrowser(staticHandleReader{handle: managed})
	t.Cleanup(func() { _ = browser.Close() })
	observer := &versionObserver{
		versionRanges: &bucketRanges{bucketObserver: &bucketObserver{}},
		inventories:   browser,
		binding:       bucket,
		limits:        &settings{admission: admit},
	}

	panicking := panickingContext{ctx}
	for name, read := range map[string]func(){
		"inventory": func() {
			_, _ = resolver.(storage.InventoryRefreshObserverResolver).ResolveInventory(panicking, bucketID, bucket, handle)
		},
		"figures": func() {
			_, _ = reads.ReadFigures(panicking, bucketID, storage.FiguresSource{Binding: bucket, Handle: handle}, usage.FiguresRequest{})
		},
		"range capture": func() {
			_, _ = observer.CaptureRange(panicking, bucketID, "bulk/", storage.InventoryInUse{Handle: &managed}, storage.CaptureWhole)
		},
	} {
		admittedBefore, releasedBefore := admitted.Load(), released.Load()
		panicked := func() (panicked bool) {
			defer func() { panicked = recover() != nil }()
			read()
			return false
		}()
		if !panicked || admitted.Load()-admittedBefore != 1 || released.Load()-releasedBefore != 1 {
			t.Errorf("%s panicked %t, admitted %d and released %d, want one of each", name, panicked, admitted.Load()-admittedBefore, released.Load()-releasedBefore)
		}
	}

	if err := browser.Close(); err != nil {
		t.Fatal(err)
	}
	removing, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	if err := swathlist.RemoveInventoryFiles(removing, files, 1); err != nil {
		t.Errorf("removing the files of an inventory a capture panicked on = %v, want them removed", err)
	}
}

// TestAdmittedContextBoundsTheRead verifies that a derived context
// returned by Admission.AdmitRead flows into the read and that its cause
// is returned when it ends while the caller's context stays live.
func TestAdmittedContextBoundsTheRead(t *testing.T) {
	errLimit := errors.New("read time limit")
	var released atomic.Int32
	limits := &settings{admission: storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
		limited, cancel := context.WithCancelCause(ctx)
		cancel(errLimit)
		return limited, func() { released.Add(1) }, nil
	})}

	var sawErr error
	_, err := admitted(t.Context(), limits, func(ctx context.Context) (struct{}, error) {
		sawErr = ctx.Err()
		return struct{}{}, ctx.Err()
	})
	if sawErr == nil {
		t.Fatal("read saw a live context, want the admitted context")
	}
	if !errors.Is(err, errLimit) {
		t.Errorf("admitted = %v, want the admitted context's cause", err)
	}
	if got := released.Load(); got != 1 {
		t.Errorf("released %d times, want once", got)
	}
}

// errorsIsGone reports whether err is the end of a caller that left
// (errGone), as a read fails once its caller's context ended.
func errorsIsGone(err error) bool {
	return errors.Is(err, errGone) || errors.Is(err, context.Canceled)
}
