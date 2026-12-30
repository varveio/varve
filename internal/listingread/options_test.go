// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/usage"
)

// TestOneOpenerReachesEveryLiveRead builds the reads with an opener of a
// Bucket's live lister that refuses (Options.OpenLive), and reads a Bucket
// live through the server: browsing, a live usage report and a refresh
// (Reads.Resolver). Each asks that opener, and nothing reaches the Bucket's
// provider.
func TestOneOpenerReachesEveryLiveRead(t *testing.T) {
	var provider atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		provider.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(endpoint.Close)

	var asked atomic.Int32
	refuse := func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		asked.Add(1)
		return nil, errors.New("this composition opens no provider")
	}
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(t.Context(), home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	record := composeOver(store, store, thisMachine(), localfs.NewSource("test"), home, "test", listingread.Options{OpenLive: refuse})
	t.Cleanup(func() { _ = record.close() })
	serve := wiredServer(t, record.backend())

	body := `{"slug": "lake", "uri": "s3://example-lake", "options": {"region": "us-east-1", "endpoint_url": "` + endpoint.URL + `", "path_style": true}, "anonymous": true, "live_listing": true}`
	if status, added := serve(http.MethodPost, "/api/v1/storage", body); status != http.StatusCreated {
		t.Fatalf("add lake: %d %v", status, added)
	}
	for _, read := range []struct{ name, method, route, body string }{
		{"browsing", http.MethodGet, "/api/v1/storage/lake/entries?source=live", ""},
		{"a live usage report", http.MethodGet, "/api/v1/storage/lake/usage?source=live", ""},
		{"a refresh", http.MethodPost, "/api/v1/storage/lake/paths", `{"path": "a/"}`},
	} {
		before := asked.Load()
		status, answer := serve(read.method, read.route, read.body)
		if asked.Load() == before {
			t.Errorf("%s = %d %v, and it did not ask the reads' opener", read.name, status, answer)
		}
	}
	if got := provider.Load(); got != 0 {
		t.Fatalf("the provider was asked %d times, want none", got)
	}
}

// TestLocalOnlyReadsNoRemoteInventory builds the reads LocalOnly and asks
// each path that reads an inventory, other than browsing
// (TestAReadOnlyBrowserAsksNoObjectStore), for one kept in an object
// store: the Resolver's inventory metadata, a named listing, and an
// import (Importer). Each is refused READ_ONLY, and no connection reaches
// the store.
func TestLocalOnlyReadsNoRemoteInventory(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(t.Context(), home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	reads := listingread.New(store, listingread.Options{RecordHome: string(home), LocalOnly: true})
	t.Cleanup(func() { _ = reads.Close() })

	ctx := t.Context()
	invID := extid.Payload{0x42}
	handle := storage.InventoryHandleRecord{InventoryID: &invID, Location: "s3://datasets/run/", Snapshot: []byte("pins"), ManifestSHA256: strings.Repeat("0", 64)}
	bucket, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	filesystem, err := storage.NewFilesystemRefreshBinding(locatorOf(t))
	if err != nil {
		t.Fatal(err)
	}
	filesystemID := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{3}}}

	resolver := reads.Resolver("test")
	publication := resolver.(storage.ListingPublication)
	named := resolver.(storage.NamedListingResolver)
	for _, tc := range []struct {
		name      string
		read      func() error
		wantIDs   bool
		wantStore extid.StorageID
	}{
		{name: "publication time", read: func() error { _, err := publication.ListingPublishedAt(ctx, handle); return err }},
		{name: "space", read: func() error { _, err := publication.ListingSpace(ctx, handle); return err }},
		{
			name:      "named listing",
			read:      func() error { _, err := named.ResolveNamedListing(ctx, filesystemID, filesystem, handle); return err },
			wantIDs:   true,
			wantStore: filesystemID,
		},
		{name: "import", read: func() error {
			_, err := reads.Importer().ReadListing(ctx, handle.Location, bucket, anyManifest)
			return err
		}},
	} {
		err := tc.read()
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeReadOnly {
			t.Errorf("%s = %v, want READ_ONLY", tc.name, err)
			continue
		}
		if tc.wantIDs {
			if refusal.Details()["reason"] != storage.ReadOnlyRemoteInventory ||
				refusal.Details()["storage_id"] != tc.wantStore.String() ||
				refusal.Details()["inventory_id"] != extid.NewInventoryID(invID).String() {
				t.Errorf("%s details = %v, want remote_inventory with storage_id=%s inventory_id=%s", tc.name, refusal.Details(), tc.wantStore.String(), extid.NewInventoryID(invID).String())
			}
		} else if refusal.Details()["reason"] != "operation" {
			t.Errorf("%s details = %v, want reason=operation (never remote_inventory without IDs)", tc.name, refusal.Details())
		}
	}
	if got := remote.ConnectionCount(); got != 0 {
		t.Fatalf("%d connections reached the object store, want none", got)
	}
}

// locatorOf is the locator of a new temporary disk.
func locatorOf(t *testing.T) string {
	t.Helper()
	locator := testtemp.NewDisk(t).Address
	return locator.String()
}

// TestDatasetLimitsReachEveryRead reads a local listing of a Bucket,
// through reads built with no limits and then with a manifest limit of one
// byte (Options.Datasets), on paths that opened a listing with the
// reader's defaults whatever those said: the Resolver's inventory
// metadata, an import (Importer) and a settlement (ReadFolderListing).
// Each reads the listing without limits, and each refuses it with them.
func TestDatasetLimitsReachEveryRead(t *testing.T) {
	ctx := t.Context()
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	swathtest.ServeS3(t, directory)
	handle := listingread.FixtureHandleForTest(t, directory)
	bucket, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	for _, limits := range []seekparquet.Limits{{}, {ManifestBytes: 1}} {
		reads := listingread.New(store, listingread.Options{RecordHome: string(home), Datasets: listingread.DatasetReads{Limits: limits}})
		t.Cleanup(func() { _ = reads.Close() })
		publication := reads.Resolver("test").(storage.ListingPublication)
		for name, read := range map[string]func() error{
			"publication time": func() error { _, err := publication.ListingPublishedAt(ctx, handle); return err },
			"space":            func() error { _, err := publication.ListingSpace(ctx, handle); return err },
			"import": func() error {
				_, err := reads.Importer().ReadListing(ctx, "s3://datasets/run/", bucket, anyManifest)
				return err
			},
			"received listing": func() error { _, err := reads.ReadReceived(ctx, folderAt(directory), bucket, anyManifest); return err },
			"settlement": func() error {
				open := func() (*os.Root, error) { return os.OpenRoot(directory) }
				_, err := reads.ReadFolderListing(ctx, bucket, open, nil, nil)
				return err
			},
		} {
			if err := read(); (err != nil) != (limits != seekparquet.Limits{}) {
				t.Errorf("%s with limits %+v = %v", name, limits, err)
			}
		}
	}
}

// errGone is the cause of the end of a caller's context that a test's
// admission (Options.Admit) ends, as a client that leaves while its read
// waits.
var errGone = errors.New("the client went away")

// TestAdmitReachesEveryRead builds the reads with an admission
// (Options.Admit) and asks each read of a saved listing, once, of a local
// listing of a Bucket or of a Filesystem's listing in use: browsing, usage
// reports and patterns, figures and groups, the Resolver's reads, an
// import and a settlement. An admission that waits until its caller has
// left fails each read, asked once, with the context's cause; one that
// fails while the caller waits fails it as an internal failure of the
// host. One that admits is asked once for each read, which succeeds, and
// released once it is over; a read that returns a source holds its one
// admission until the source is closed, and closing it again releases
// nothing more.
func TestAdmitReachesEveryRead(t *testing.T) {
	ctx := t.Context()
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	swathtest.ServeS3(t, directory)
	handle := listingread.FixtureHandleForTest(t, directory)
	bucket, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	bucketRecord := storage.BucketRecord{Provider: storage.BucketProviderS3, Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1"}}
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}

	record := newListerRecord(t)
	record.CompletedListing(t)
	workID := record.WorkID(t)
	work, err := record.Store.GetFilesystemByID(ctx, workID.Payload)
	if err != nil {
		t.Fatal(err)
	}
	listed, attached, err := record.Store.GetInventoryHandle(ctx, workID)
	if err != nil || !attached {
		t.Fatalf("the listing of work in use = %t, %v", attached, err)
	}
	filesystem, err := record.Store.InventoryAttachmentBinding(ctx, workID)
	if err != nil {
		t.Fatal(err)
	}

	// refused names what the admission keeps to itself, which no answer carries.
	refused := errors.New("queue-7 at 10.0.0.1 is busy")
	for _, mode := range []string{"leaves", "fails", "admits"} {
		var asked, released atomic.Int32
		admit := &struct{ leave context.CancelCauseFunc }{}
		hook := storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
			asked.Add(1)
			switch mode {
			case "leaves":
				admit.leave(errGone)
				return nil, nil, context.Cause(ctx)
			case "fails":
				return nil, nil, refused
			}
			return ctx, func() { released.Add(1) }, nil
		})
		reads := listingread.New(record.Store, listingread.Options{RecordHome: record.Home, Admit: hook})
		t.Cleanup(func() { _ = reads.Close() })
		resolver := reads.Resolver("test")
		publication := resolver.(storage.ListingPublication)
		source := func(source observation.MultiSource, err error) (io.Closer, error) {
			closer, _ := source.(io.Closer)
			return closer, err
		}
		done := func(err error) (io.Closer, error) { return nil, err }
		for name, read := range map[string]struct {
			// holds says the read returns a source that holds its
			// admission until it is closed.
			holds bool
			// admissions is how many reads one call makes, each admitted;
			// 0 is one.
			admissions int32
			read       func(ctx context.Context) (io.Closer, error)
		}{
			"contents of a Bucket": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.ListBucketChildren(ctx, bucketRecord, explore.BucketChildrenRequest{ID: bucketID, Limit: 10, Handle: &handle})
				return done(err)
			}},
			"a key of a Bucket": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.InventoryBucketObject(ctx, bucketID, bucketRecord, "a", handle)
				return done(err)
			}},
			"a folder of a Bucket": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.InventoryBucketFolder(ctx, bucketID, bucketRecord, "a", handle, true)
				return done(err)
			}},
			// Its names, and its one batch of entries.
			"a level to sort": {holds: false, admissions: 2, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.ListSortableLevel(ctx, bucketRecord, explore.BucketChildrenRequest{ID: bucketID, Limit: 10, Handle: &handle})
				return done(err)
			}},
			"an inventory checked again": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				return done(reads.CheckInventoryListing(ctx, bucketID, handle))
			}},
			"the files under a path": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.BucketFiles(ctx, bucketRecord, bucketID, handle, "")
				return done(err)
			}},
			"patterns of a Bucket": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.BucketPatterns(ctx, bucketRecord, bucketID, handle, "", 0)
				return done(err)
			}},
			"every pattern of a Bucket": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, _, err := reads.LargeBucketPatterns(ctx, bucketRecord, bucketID, handle, "")
				return done(err)
			}},
			"usage of a Bucket": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, _, err := reads.BucketUsage(ctx, bucketRecord, explore.StorageUsageRequest{ID: bucketID, Handle: &handle})
				return done(err)
			}},
			"contents of a Filesystem": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.ListFilesystemInventoryChildren(ctx, work, listed, storage.FilesystemContentsRequest{ID: workID, Limit: 10})
				return done(err)
			}},
			"totals of a Filesystem's folders": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.TotalFilesystemInventoryDirectories(ctx, workID, work, listed, "", nil)
				return done(err)
			}},
			"patterns of a Filesystem": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, _, err := reads.FilesystemPatterns(ctx, work, workID, listed, "", 0)
				return done(err)
			}},
			"usage of a Filesystem": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, _, err := reads.FilesystemUsage(ctx, work, explore.StorageUsageRequest{ID: workID, Handle: &listed})
				return done(err)
			}},
			"usage of a machine": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				mounts := []explore.UsageMount{{Filesystem: work, Handle: &listed, Path: "/"}}
				_, err := reads.MachineUsage(ctx, mounts, usage.Request{}, func(path string) string { return path })
				return done(err)
			}},
			"figures": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.ReadFigures(ctx, bucketID, storage.FiguresSource{Binding: bucket, Handle: handle}, usage.FiguresRequest{})
				return done(err)
			}},
			"groups": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.ReadGroupOwn(ctx, workID, storage.GroupInventory{Binding: filesystem, Handle: listed})
				return done(err)
			}},
			"publication time": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := publication.ListingPublishedAt(ctx, handle)
				return done(err)
			}},
			"space": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := publication.ListingSpace(ctx, handle)
				return done(err)
			}},
			"inventory of a Bucket": {holds: true, read: func(ctx context.Context) (io.Closer, error) {
				return source(resolver.(storage.InventoryRefreshObserverResolver).ResolveInventory(ctx, bucketID, bucket, handle))
			}},
			"inventory of a Filesystem": {holds: true, read: func(ctx context.Context) (io.Closer, error) {
				return source(resolver.(storage.InventoryRefreshObserverResolver).ResolveInventory(ctx, workID, filesystem, listed))
			}},
			"named listing": {holds: true, read: func(ctx context.Context) (io.Closer, error) {
				return source(resolver.(storage.NamedListingResolver).ResolveNamedListing(ctx, workID, filesystem, listed))
			}},
			"import": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.Importer().ReadListing(ctx, "s3://datasets/run/", bucket, anyManifest)
				return done(err)
			}},
			"received listing": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				_, err := reads.ReadReceived(ctx, folderAt(directory), bucket, anyManifest)
				return done(err)
			}},
			"settlement": {holds: false, read: func(ctx context.Context) (io.Closer, error) {
				open := func() (*os.Root, error) { return os.OpenRoot(directory) }
				_, err := reads.ReadFolderListing(ctx, bucket, open, nil, nil)
				return done(err)
			}},
		} {
			readCtx, leave := context.WithCancelCause(ctx)
			askedBefore, releasedBefore := asked.Load(), released.Load()
			admit.leave = leave
			closer, err := read.read(readCtx)
			leave(nil)
			want := max(read.admissions, 1)
			if mode != "admits" {
				want = 1
			}
			if got := asked.Load() - askedBefore; got != want {
				t.Errorf("%s asked for %d admissions, want %d", name, got, want)
			}
			var reported *apierr.Error
			switch mode {
			case "leaves":
				if !errors.Is(err, errGone) {
					t.Errorf("%s once its caller left = %v, want the cause it left with", name, err)
				}
				continue
			case "fails":
				if !errors.As(err, &reported) || reported.Code() != apierr.CodeInternal || errors.Is(err, refused) || strings.Contains(err.Error(), refused.Error()) {
					t.Errorf("%s with an admission that fails = %v, want INTERNAL, not the host's error", name, err)
				} else if reported.Message() != "the read of the listing could not be admitted" {
					t.Errorf("%s with an admission that fails says %q, want the fixed message", name, reported.Message())
				}
				continue
			}
			if err != nil {
				t.Errorf("%s = %v", name, err)
				continue
			}
			if read.holds != (closer != nil) {
				t.Errorf("%s returned closer %v, want one %t", name, closer, read.holds)
				continue
			}
			outstanding := int32(0)
			if read.holds {
				outstanding = 1
			}
			if got := released.Load() - releasedBefore; got != want-outstanding {
				t.Errorf("%s released %d admissions as it returned, want %d", name, got, want-outstanding)
			}
			if !read.holds {
				continue
			}
			for range 2 {
				_ = closer.Close()
				if got := released.Load() - releasedBefore; got != 1 {
					t.Errorf("%s released %d admissions once closed, want one", name, got)
				}
			}
		}
	}
}
