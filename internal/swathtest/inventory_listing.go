// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/wire"
)

// OpenLive opens a Bucket's live lister, as listingread.Options.OpenLive.
type OpenLive = func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)

// ChildRow is what a contents row says about the objects beneath its scope:
// its path, type, whether it is navigable, and its exact object facts.
func ChildRow(item explore.BucketChild) string {
	row := fmt.Sprintf("%s %v %v", item.Path, item.Type, item.Navigable)
	if item.ExactBytes != nil {
		row += fmt.Sprintf(" %d", *item.ExactBytes)
		if item.ExactModifiedAt != nil {
			row += " " + item.ExactModifiedAt.UTC().Format(time.RFC3339Nano)
		}
	}
	return row
}

// Deref is what value points to, nil for nil.
func Deref[T any](value *T) any {
	if value == nil {
		return nil
	}
	return *value
}

// ExpectedChildren lists the rows directly beneath scope from a dataset's
// objects, independently of the reader's delimited listing: every object
// one level down, and every deeper prefix once, an object row when an object
// has exactly its key, all in key order.
func ExpectedChildren(t *testing.T, directory, scope string) []string {
	t.Helper()
	type row struct {
		object   bool
		bytes    int64
		modified *time.Time
	}
	rows := map[string]*row{}
	var order []string
	for _, object := range Objects(t, directory) {
		key := string(object.Key)
		if !strings.HasPrefix(key, scope) || key == scope {
			continue
		}
		path, marker := key, true
		if slash := strings.IndexByte(key[len(scope):], '/'); slash >= 0 {
			path = key[:len(scope)+slash+1]
			marker = key == path
		}
		current, seen := rows[path]
		if !seen {
			current = &row{}
			rows[path] = current
			order = append(order, path)
		}
		if marker {
			current.object, current.bytes, current.modified = true, object.Size, object.Modified
		}
	}

	slices.Sort(order)
	expected := make([]string, 0, len(order))
	for _, path := range order {
		current := rows[path]
		child := explore.BucketChild{Path: path, Type: explore.EntryKindPrefix, Navigable: true}
		if current.object {
			child.Type = explore.EntryKindObject
			child.Navigable = strings.HasSuffix(path, "/")
			child.ExactBytes = &current.bytes
			child.ExactModifiedAt = current.modified
		}
		expected = append(expected, ChildRow(child))
	}
	return expected
}

// AssertRefusedHandle requires the refusal of an attached inventory, with the
// recovery.
func AssertRefusedHandle(t *testing.T, err error) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest || !strings.HasSuffix(portable.Error(), "; re-attach a Swath dataset") {
		t.Fatalf("error = %v, want an INVALID_REQUEST refusal with the recovery", err)
	}
}

// AssertUnusableInventory checks that err is INVENTORY_NOT_USABLE with the
// reason unreadable, which a read of one inventory in use answers when the
// listing cannot be read.
func AssertUnusableInventory(t *testing.T, err error) {
	t.Helper()
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || refusal.Details()["reason"] != storage.UseRefusedUnreadable {
		t.Fatalf("got %v, want INVENTORY_NOT_USABLE with reason %q", err, storage.UseRefusedUnreadable)
	}
}

// FixtureKeys returns every object key in the dataset at directory.
func FixtureKeys(t *testing.T, directory string) []string {
	t.Helper()
	var keys []string
	for _, object := range Objects(t, directory) {
		keys = append(keys, string(object.Key))
	}
	return keys
}

// BrowseReaders is the Bucket reader pair wired into BrowseHarness's explore
// service.
type BrowseReaders interface {
	explore.InventoryReader
	explore.StorageUsageSource
	Close() error
}

// BrowseHarness holds one database, its v1 record, its explore service, and
// its Bucket reader, serving a Bucket from its attached inventory or live.
type BrowseHarness[S BrowseReaders] struct {
	Database    string
	Record      *Record
	Backend     server.Backend
	Store       *sqlite.Store
	Home        string
	Inventories *explore.Service
	Source      S
	// Live overrides how Source opens a Bucket live; nil opens through
	// swathsource.
	Live   *OpenLive
	attach func(ctx context.Context, databasePath string, id extid.StorageID, location string) (storage.InventoryHandleRecord, error)
}

// NewBrowseHarness opens a new record in a temporary home, constructs its
// read-only SQLite store and Bucket reader via newSource, and wires an
// explore.Service over it.
func NewBrowseHarness[S BrowseReaders](
	t *testing.T,
	open OpenBackend,
	newSource func(store *sqlite.Store, openLive OpenLive) S,
	attach func(ctx context.Context, databasePath string, id extid.StorageID, location string) (storage.InventoryHandleRecord, error),
) BrowseHarness[S] {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	database := filepath.Join(home, "db", "varve.db")

	backend, closeRecord, err := open(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	record := &Record{Client: V1Client(t, backend)}

	store, found, err := sqlite.OpenRead(ctx, database)
	if err != nil || !found {
		t.Fatalf("open store = (%t, %v)", found, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.SetListingHome(home)

	live := new(OpenLive)
	source := newSource(store, func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error) {
		if open := *live; open != nil {
			return open(ctx, bucket, anonymous)
		}
		return swathsource.Open(ctx, swathsource.Request{Bucket: &bucket, Anonymous: anonymous})
	})
	t.Cleanup(func() { _ = source.Close() })

	readers := explore.Readers{
		Children: localfs.NewSource("1"),
		Roots:    localfs.MarkerDisk{Locate: localfs.PathMountLocator(EveryFolderIsAMount)},
		Buckets:  source,
		Usages:   source,
	}
	return BrowseHarness[S]{
		Database:    database,
		Record:      record,
		Backend:     backend,
		Store:       RecordStore(t, backend),
		Home:        home,
		Inventories: teststorage.NewExplore(store, readers, nil),
		Source:      source,
		Live:        live,
		attach:      attach,
	}
}

// SetOpenLive makes the harness's source open a Bucket live with open.
func (harness BrowseHarness[S]) SetOpenLive(open OpenLive) {
	*harness.Live = open
}

// Bucket adds the S3 Bucket name with live listing on.
func (harness BrowseHarness[S]) Bucket(t *testing.T, name string) extid.StorageID {
	t.Helper()
	return StorageIDOf(t, harness.Record.SwathTestBucket(t, name))
}

// OfflineBucket is Bucket with live listing turned off.
func (harness BrowseHarness[S]) OfflineBucket(t *testing.T, name string) extid.StorageID {
	t.Helper()
	id := harness.Bucket(t, name)
	harness.SetLiveListing(t, id, false)
	return id
}

// SetLiveListing turns a storage's live listing on or off.
func (harness BrowseHarness[S]) SetLiveListing(t *testing.T, id extid.StorageID, on bool) {
	t.Helper()
	if _, err := harness.Record.UpdateStorage(context.Background(), id.String(), apiv1.StoragePatch{LiveListing: wire.Of(on)}); err != nil {
		t.Fatal(err)
	}
}

// ImportSwath attaches directory, a swath listing of the whole Bucket, as
// the Bucket's inventory in use.
func (harness BrowseHarness[S]) ImportSwath(t *testing.T, id extid.StorageID, directory string) {
	t.Helper()
	if _, err := harness.attach(context.Background(), harness.Database, id, directory); err != nil {
		t.Fatal(err)
	}
}

// ContentsPage returns one page of the rows directly beneath scope.
func (harness BrowseHarness[S]) ContentsPage(id extid.StorageID, scope string, limit int, cursor *string) (explore.BucketChildrenResult, error) {
	return harness.ListChildren(id, explore.BucketChildrenRequest{Scope: scope, Limit: limit, Cursor: cursor})
}

// ListChildren asks the Bucket reader under listEntries for one page.
func (harness BrowseHarness[S]) ListChildren(id extid.StorageID, request explore.BucketChildrenRequest) (explore.BucketChildrenResult, error) {
	ctx := context.Background()
	bucket, err := harness.Backend.Store.GetBucketByID(ctx, id.Payload)
	if err != nil {
		return explore.BucketChildrenResult{}, err
	}
	request.ID = id
	return harness.Source.ListBucketChildren(ctx, bucket, request)
}
