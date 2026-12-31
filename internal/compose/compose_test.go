// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package compose_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/compose"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/listingrun"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// stubStore implements compose.Store with only the methods exercised by
// compose unit tests; unimplemented methods panic if called unexpectedly.
type stubStore struct {
	compose.Store
	buckets     []storage.BucketRecord
	filesystems []storage.FilesystemRecord
	bucketErr   error
	fsErr       error
}

func (s *stubStore) ListBuckets(context.Context) ([]storage.BucketRecord, error) {
	out := make([]storage.BucketRecord, len(s.buckets))
	copy(out, s.buckets)
	return out, s.bucketErr
}

func (s *stubStore) GetBucketBySlug(_ context.Context, slug string) (storage.BucketRecord, error) {
	if s.bucketErr != nil {
		return storage.BucketRecord{}, s.bucketErr
	}
	for _, b := range s.buckets {
		if b.Slug == slug {
			return b, nil
		}
	}
	return storage.BucketRecord{}, storage.ErrBucketNotFound
}

func (s *stubStore) GetBucketByID(_ context.Context, id extid.Payload) (storage.BucketRecord, error) {
	if s.bucketErr != nil {
		return storage.BucketRecord{}, s.bucketErr
	}
	for _, b := range s.buckets {
		if b.ID == id {
			return b, nil
		}
	}
	return storage.BucketRecord{}, storage.ErrBucketNotFound
}

func (s *stubStore) ListFilesystems(context.Context) ([]storage.FilesystemRecord, error) {
	out := make([]storage.FilesystemRecord, len(s.filesystems))
	copy(out, s.filesystems)
	return out, s.fsErr
}

func (s *stubStore) GetFilesystemBySlug(_ context.Context, slug string) (storage.FilesystemRecord, error) {
	if s.fsErr != nil {
		return storage.FilesystemRecord{}, s.fsErr
	}
	for _, f := range s.filesystems {
		if f.Slug != nil && *f.Slug == slug {
			return f, nil
		}
	}
	return storage.FilesystemRecord{}, storage.ErrFilesystemNotFound
}

func (s *stubStore) GetFilesystemByID(_ context.Context, id extid.Payload) (storage.FilesystemRecord, error) {
	if s.fsErr != nil {
		return storage.FilesystemRecord{}, s.fsErr
	}
	for _, f := range s.filesystems {
		if f.ID == id {
			return f, nil
		}
	}
	return storage.FilesystemRecord{}, storage.ErrFilesystemNotFound
}

func (s *stubStore) GetFilesystemByLocator(_ context.Context, locator string) (storage.FilesystemRecord, error) {
	if s.fsErr != nil {
		return storage.FilesystemRecord{}, s.fsErr
	}
	for _, f := range s.filesystems {
		if f.CurrentLocator == locator {
			return f, nil
		}
	}
	return storage.FilesystemRecord{}, storage.ErrFilesystemNotFound
}

func (s *stubStore) FindCommittedInventory(context.Context, extid.StorageID, string) (storage.InventoryRecord, bool, error) {
	return storage.InventoryRecord{}, false, nil
}

func TestLiveListingOff(t *testing.T) {
	ctx := t.Context()
	serverBucketID := extid.Payload{1}
	clientBucketOnID := extid.Payload{2}
	clientBucketOffID := extid.Payload{3}
	fsID := extid.Payload{4}

	base := &stubStore{
		buckets: []storage.BucketRecord{
			{ID: serverBucketID, Slug: "server-bk", Reader: storage.ReaderServer, LiveListing: true},
			{ID: clientBucketOnID, Slug: "client-bk-on", Reader: storage.ReaderClient, LiveListing: true},
			{ID: clientBucketOffID, Slug: "client-bk-off", Reader: storage.ReaderClient, LiveListing: false},
		},
		filesystems: []storage.FilesystemRecord{
			{ID: fsID, Slug: new("disk"), CurrentLocator: "file:///data", LiveListing: true},
		},
	}

	cloudPlacement := func() storage.Placement {
		return storage.Placement{DefaultBucketReader: storage.ReaderClient, ClientsRead: true}
	}
	ownPlacement := func() storage.Placement {
		return storage.Placement{DefaultBucketReader: storage.ReaderServer, OwnClient: true}
	}

	cases := []struct {
		name               string
		filesystems        bool
		buckets            bool
		placement          func() storage.Placement
		wantFS             bool
		wantServerBucket   bool
		wantClientBucketOn bool
	}{
		{
			name:               "neither off passes through",
			filesystems:        false,
			buckets:            false,
			wantFS:             true,
			wantServerBucket:   true,
			wantClientBucketOn: true,
		},
		{
			name:               "filesystems off only",
			filesystems:        true,
			buckets:            false,
			wantFS:             false,
			wantServerBucket:   true,
			wantClientBucketOn: true,
		},
		{
			name:               "buckets off without placement",
			filesystems:        false,
			buckets:            true,
			wantFS:             true,
			wantServerBucket:   false,
			wantClientBucketOn: false,
		},
		{
			name:               "buckets off with ClientsRead keeps client buckets",
			filesystems:        false,
			buckets:            true,
			placement:          cloudPlacement,
			wantFS:             true,
			wantServerBucket:   false,
			wantClientBucketOn: true,
		},
		{
			name:               "buckets off with OwnClient turns all buckets off",
			filesystems:        false,
			buckets:            true,
			placement:          ownPlacement,
			wantFS:             true,
			wantServerBucket:   false,
			wantClientBucketOn: false,
		},
		{
			name:               "both filesystems and buckets off",
			filesystems:        true,
			buckets:            true,
			wantFS:             false,
			wantServerBucket:   false,
			wantClientBucketOn: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := compose.LiveListingOff{
				Record:      base,
				Filesystems: tc.filesystems,
				Buckets:     tc.buckets,
				Placement:   tc.placement,
			}

			buckets, err := wrapped.ListBuckets(ctx)
			if err != nil {
				t.Fatalf("ListBuckets: %v", err)
			}
			if got := buckets[0].LiveListing; got != tc.wantServerBucket {
				t.Errorf("ListBuckets server bucket LiveListing = %t, want %t", got, tc.wantServerBucket)
			}
			if got := buckets[1].LiveListing; got != tc.wantClientBucketOn {
				t.Errorf("ListBuckets client-on bucket LiveListing = %t, want %t", got, tc.wantClientBucketOn)
			}
			if got := buckets[2].LiveListing; got {
				t.Errorf("ListBuckets client-off bucket LiveListing = true, want false")
			}

			for _, check := range []struct {
				slug string
				id   extid.Payload
				want bool
			}{
				{"server-bk", serverBucketID, tc.wantServerBucket},
				{"client-bk-on", clientBucketOnID, tc.wantClientBucketOn},
				{"client-bk-off", clientBucketOffID, false},
			} {
				bySlug, err := wrapped.GetBucketBySlug(ctx, check.slug)
				if err != nil {
					t.Fatalf("GetBucketBySlug(%q): %v", check.slug, err)
				}
				if bySlug.LiveListing != check.want {
					t.Errorf("GetBucketBySlug(%q).LiveListing = %t, want %t", check.slug, bySlug.LiveListing, check.want)
				}
				byID, err := wrapped.GetBucketByID(ctx, check.id)
				if err != nil {
					t.Fatalf("GetBucketByID(%x): %v", check.id, err)
				}
				if byID.LiveListing != check.want {
					t.Errorf("GetBucketByID(%x).LiveListing = %t, want %t", check.id, byID.LiveListing, check.want)
				}
			}

			filesystems, err := wrapped.ListFilesystems(ctx)
			if err != nil {
				t.Fatalf("ListFilesystems: %v", err)
			}
			if got := filesystems[0].LiveListing; got != tc.wantFS {
				t.Errorf("ListFilesystems[0].LiveListing = %t, want %t", got, tc.wantFS)
			}

			fsBySlug, err := wrapped.GetFilesystemBySlug(ctx, "disk")
			if err != nil {
				t.Fatalf("GetFilesystemBySlug: %v", err)
			}
			if fsBySlug.LiveListing != tc.wantFS {
				t.Errorf("GetFilesystemBySlug.LiveListing = %t, want %t", fsBySlug.LiveListing, tc.wantFS)
			}

			fsByID, err := wrapped.GetFilesystemByID(ctx, fsID)
			if err != nil {
				t.Fatalf("GetFilesystemByID: %v", err)
			}
			if fsByID.LiveListing != tc.wantFS {
				t.Errorf("GetFilesystemByID.LiveListing = %t, want %t", fsByID.LiveListing, tc.wantFS)
			}

			fsByLocator, err := wrapped.GetFilesystemByLocator(ctx, "file:///data")
			if err != nil {
				t.Fatalf("GetFilesystemByLocator: %v", err)
			}
			if fsByLocator.LiveListing != tc.wantFS {
				t.Errorf("GetFilesystemByLocator.LiveListing = %t, want %t", fsByLocator.LiveListing, tc.wantFS)
			}
		})
	}

	t.Run("errors propagate unchanged", func(t *testing.T) {
		wantBucketErr := errors.New("bucket read failed")
		wantFSErr := errors.New("filesystem read failed")
		failing := compose.LiveListingOff{
			Record:      &stubStore{bucketErr: wantBucketErr, fsErr: wantFSErr},
			Filesystems: true,
			Buckets:     true,
		}
		if _, err := failing.ListBuckets(ctx); !errors.Is(err, wantBucketErr) {
			t.Errorf("ListBuckets err = %v, want %v", err, wantBucketErr)
		}
		if _, err := failing.GetBucketByID(ctx, serverBucketID); !errors.Is(err, wantBucketErr) {
			t.Errorf("GetBucketByID err = %v, want %v", err, wantBucketErr)
		}
		if _, err := failing.GetBucketBySlug(ctx, "x"); !errors.Is(err, wantBucketErr) {
			t.Errorf("GetBucketBySlug err = %v, want %v", err, wantBucketErr)
		}
		if _, err := failing.ListFilesystems(ctx); !errors.Is(err, wantFSErr) {
			t.Errorf("ListFilesystems err = %v, want %v", err, wantFSErr)
		}
		if _, err := failing.GetFilesystemByID(ctx, fsID); !errors.Is(err, wantFSErr) {
			t.Errorf("GetFilesystemByID err = %v, want %v", err, wantFSErr)
		}
		if _, err := failing.GetFilesystemBySlug(ctx, "x"); !errors.Is(err, wantFSErr) {
			t.Errorf("GetFilesystemBySlug err = %v, want %v", err, wantFSErr)
		}
		if _, err := failing.GetFilesystemByLocator(ctx, "file:///x"); !errors.Is(err, wantFSErr) {
			t.Errorf("GetFilesystemByLocator err = %v, want %v", err, wantFSErr)
		}
	})
}

type stubResolver struct {
	storage.RefreshResolver
	publishedAt time.Time
}

func (r stubResolver) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	return nil, errors.New("underlying resolve should not be called")
}

func (r stubResolver) CheckListing(context.Context, storage.RefreshBinding, storage.InventoryHandleRecord) (time.Time, error) {
	return r.publishedAt, nil
}

func TestRefuseLiveHelpers(t *testing.T) {
	wantErr := errors.New("no live reads")
	opener := compose.RefuseLive(wantErr)
	if lister, err := opener(t.Context(), storage.BucketRecord{}, false); lister != nil || !errors.Is(err, wantErr) {
		t.Fatalf("RefuseLive() = (%v, %v), want (nil, %v)", lister, err, wantErr)
	}

	published := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	resolver := compose.RefuseLiveResolver(stubResolver{publishedAt: published}, wantErr)
	if src, err := resolver.Resolve(t.Context(), extid.StorageID{}, storage.RefreshBinding{}); src != nil || !errors.Is(err, wantErr) {
		t.Fatalf("RefuseLiveResolver.Resolve() = (%v, %v), want (nil, %v)", src, err, wantErr)
	}
	gotPublished, err := resolver.CheckListing(t.Context(), storage.RefreshBinding{}, storage.InventoryHandleRecord{})
	if err != nil || !gotPublished.Equal(published) {
		t.Fatalf("RefuseLiveResolver.CheckListing() = (%v, %v), want (%v, nil)", gotPublished, err, published)
	}
}

func TestSharedLimits(t *testing.T) {
	if compose.BoundedUsageLimits.Rows != 5_000_000 || compose.BoundedUsageLimits.Folders != 40_000 {
		t.Fatalf("BoundedUsageLimits = %+v, want {Rows:5000000 Folders:40000}", compose.BoundedUsageLimits)
	}
	if compose.ReadOnlyDatasets.Limits.OffsetIndexMemory != 32<<20 || compose.ReadOnlyDatasets.Limits.PageIndexCacheMemory != 16<<20 {
		t.Fatalf("ReadOnlyDatasets.Limits = %+v, want OffsetIndexMemory=32MiB PageIndexCacheMemory=16MiB", compose.ReadOnlyDatasets.Limits)
	}
}

func TestBuildValidationAndComposition(t *testing.T) {
	secret := make([]byte, storage.MinCursorSecret)
	for i := range secret {
		secret[i] = byte(i + 1)
	}
	store := &stubStore{}

	invalidCases := []struct {
		name    string
		cfg     compose.Config
		wantSub string
	}{
		{
			name:    "missing store",
			cfg:     compose.Config{},
			wantSub: "Store is required",
		},
		{
			name: "short listingread cursor secret",
			cfg: compose.Config{
				Store:        store,
				Machine:      storage.Machine{Hostname: storage.NoHostname},
				Locations:    storage.NoLocationLookup,
				CursorSecret: secret,
				ListingReads: listingread.Options{CursorSecret: []byte("short")},
			},
			wantSub: "cursor secret",
		},
		{
			name: "non-positive runner stop allowance",
			cfg: compose.Config{
				Store:        store,
				Machine:      storage.Machine{Hostname: storage.NoHostname},
				Locations:    storage.NoLocationLookup,
				CursorSecret: secret,
				Runner:       &listingrun.Options{StopAllowance: 0},
			},
			wantSub: "listing runner",
		},
		{
			name: "missing hostname and locations",
			cfg: compose.Config{
				Store:        store,
				CursorSecret: secret,
			},
			wantSub: "storage service",
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			comp, err := compose.Build(tc.cfg)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Build() = (%v, %v), want error containing %q", comp, err, tc.wantSub)
			}
		})
	}

	t.Run("read-only composition without runner", func(t *testing.T) {
		home := t.TempDir()
		comp, err := compose.Build(compose.Config{
			Store:          store,
			LiveListingOff: &compose.LiveListingPolicy{Filesystems: true, Buckets: true},
			Machine:        storage.Machine{Hostname: storage.NoHostname},
			Locations:      storage.NoLocationLookup,
			RecordHome:     home,
			ListingHome:    home,
			Version:        "test",
			CursorSecret:   secret,
			ListingReads: listingread.Options{
				OpenLive:  compose.RefuseLive(server.ErrLiveReadOnly),
				LocalOnly: true,
				Datasets:  compose.ReadOnlyDatasets,
			},
		})
		if err != nil {
			t.Fatalf("Build read-only: %v", err)
		}
		t.Cleanup(func() {
			if err := comp.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})

		if comp.Lister != nil || comp.Receiver != nil || comp.DropOffs != nil || comp.InventoryDeleter != nil {
			t.Fatalf("runnerless composition created writers: lister=%v receiver=%v dropOffs=%v deleter=%v",
				comp.Lister, comp.Receiver, comp.DropOffs, comp.InventoryDeleter)
		}
		if comp.Service == nil || comp.Explore == nil || comp.Refresher == nil || comp.Observer != comp.Refresher {
			t.Fatalf("missing core services: service=%v explore=%v refresher=%v observer=%v",
				comp.Service, comp.Explore, comp.Refresher, comp.Observer)
		}

		build := server.BuildStamp{Version: "test"}
		versionFn := func(context.Context) (int64, error) { return 7, nil }
		backend := comp.ReadOnlyBackend(build, versionFn)
		if !backend.ReadOnly || backend.Build != build || backend.Service != comp.Service || backend.Explore != comp.Explore || backend.Store != store || backend.RecordVersion == nil || backend.Home != home || backend.ListingHome != home {
			t.Fatalf("unexpected ReadOnlyBackend: %+v", backend)
		}
		if backend.Observer != nil || backend.Refresher != nil || backend.Lister != nil || backend.Receiver != nil || backend.DropOffs != nil || backend.InventoryDeleter != nil {
			t.Fatalf("ReadOnlyBackend exposed writers: %+v", backend)
		}
	})

	t.Run("full composition with runner, placement, observer live refusal, and drop-offs", func(t *testing.T) {
		root := t.TempDir()
		placement := storage.Placement{DefaultBucketReader: storage.ReaderClient, ClientsRead: true}
		features := []string{"query.groups", "inventory.create"}
		wrapRunnerCalled := false
		wrapRefreshCalled := false
		fsAddedCalled := false
		refuseErr := errors.New("observer refuses live")

		comp, err := compose.Build(compose.Config{
			Store:          store,
			LiveListingOff: &compose.LiveListingPolicy{Buckets: true, KeepClientBuckets: true},
			WrapRefreshStore: func(r storage.RefreshRepository) storage.RefreshRepository {
				wrapRefreshCalled = true
				return r
			},
			Machine:            storage.Machine{Hostname: storage.NoHostname},
			Locations:          storage.NoLocationLookup,
			Placement:          &placement,
			NoHome:             true,
			ListingHome:        root,
			Version:            "test",
			CursorSecret:       secret,
			ObserverRefuseLive: refuseErr,
			ListingReads: listingread.Options{
				OpenLive:  compose.RefuseLive(refuseErr),
				LocalOnly: true,
			},
			Runner: &listingrun.Options{
				StopAllowance: time.Second,
			},
			WrapRunner: func(r listingrun.Runner) storage.ListingRunner {
				wrapRunnerCalled = true
				return r
			},
			DropOffOffers: []dropoff.Offer{{Kind: dropoff.Upload, MaxBytes: dropoff.UploadMaxBytes}},
			Name:          "varve-cloud",
			Features:      features,
			FilesystemAdded: func(*storage.Service) func(context.Context, extid.StorageID) {
				return func(context.Context, extid.StorageID) { fsAddedCalled = true }
			},
		})
		if err != nil {
			t.Fatalf("Build full: %v", err)
		}
		t.Cleanup(func() {
			if comp.Lister != nil {
				_ = comp.Lister.Close(context.Background())
			}
			if err := comp.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})

		if !wrapRunnerCalled || !wrapRefreshCalled {
			t.Fatalf("hooks not called: wrapRunner=%t wrapRefresh=%t", wrapRunnerCalled, wrapRefreshCalled)
		}
		if got := comp.Service.Placement(); got != placement {
			t.Fatalf("Service.Placement() = %+v, want %+v", got, placement)
		}
		if comp.Observer == comp.Refresher {
			t.Fatalf("Observer == Refresher when ObserverRefuseLive is set")
		}
		if comp.Lister == nil || comp.Importer == nil || comp.Inbox == nil || comp.Receiver == nil || comp.DropOffs == nil || comp.InventoryDeleter == nil {
			t.Fatalf("full composition missing component: lister=%v importer=%v inbox=%v receiver=%v dropOffs=%v deleter=%v",
				comp.Lister, comp.Importer, comp.Inbox, comp.Receiver, comp.DropOffs, comp.InventoryDeleter)
		}

		// Mutating caller's features slice must not affect the backend.
		features[0] = "mutated"
		backend := comp.Backend()
		if backend.ReadOnly || !backend.NoHome || backend.Name != "varve-cloud" || backend.ListingHome != root || backend.Home != "" {
			t.Fatalf("unexpected Backend metadata: %+v", backend)
		}
		if len(backend.Features) != 2 || backend.Features[0] != "query.groups" {
			t.Fatalf("Backend.Features = %v, want cloned original slice", backend.Features)
		}
		if backend.Observer != comp.Observer || backend.Refresher != comp.Refresher || backend.Lister != comp.Lister || backend.Receiver != comp.Receiver || backend.DropOffs != comp.DropOffs || backend.InventoryDeleter != comp.InventoryDeleter {
			t.Fatalf("Backend components do not match Composition")
		}
		backend.FilesystemAdded(t.Context(), extid.StorageID{})
		if !fsAddedCalled {
			t.Fatalf("Backend.FilesystemAdded did not invoke callback")
		}
	})
}

func TestBuildWithListingHomeFolderStaysBoundAfterRename(t *testing.T) {
	secret := make([]byte, storage.MinCursorSecret)
	for i := range secret {
		secret[i] = byte(i + 1)
	}
	base := t.TempDir()
	homeDir := filepath.Join(base, "home")
	movedDir := filepath.Join(base, "home-moved")
	decoyDir := filepath.Join(base, "decoy")
	for _, dir := range []string{homeDir, decoyDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	held, err := localfs.OpenFolder(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	comp, err := compose.Build(compose.Config{
		Store:             &stubStore{},
		Machine:           storage.Machine{Hostname: storage.NoHostname},
		Locations:         storage.NoLocationLookup,
		NoHome:            true,
		ListingHome:       homeDir,
		ListingHomeFolder: held,
		Version:           "test",
		CursorSecret:      secret,
		ListingReads:      listingread.Options{LocalOnly: true},
		Runner:            &listingrun.Options{StopAllowance: time.Second},
		DropOffOffers:     []dropoff.Offer{{Kind: dropoff.Upload, MaxBytes: dropoff.UploadMaxBytes}},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if err := os.Rename(homeDir, movedDir); err != nil {
		_ = comp.Lister.Close(context.Background())
		_ = comp.Close()
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, decoyDir, homeDir)

	storageID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{3}}}

	// Exercise DropOffs through the composition.
	made, err := comp.DropOffs.Reserve(t.Context(), dropoff.Reservation{
		Storage: storageID,
		Kind:    dropoff.Upload,
		Origin:  "client",
		Check:   func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("DropOffs.Reserve: %v", err)
	}
	if _, err := comp.DropOffs.Put(t.Context(), dropoff.File{
		Storage: storageID,
		Handle:  made.Handle,
		Name:    "manifest.json",
		Body:    strings.NewReader(`{"parts":[]}`),
		Check:   func(context.Context) error { return nil },
	}); err != nil {
		t.Fatalf("DropOffs.Put: %v", err)
	}

	// Exercise Inbox through the composition by opening the staged drop-off and copying it.
	openedDrop, err := comp.DropOffs.Open(t.Context(), storage.DropOffOpening{
		Storage: storageID,
		Handle:  made.Handle,
		Check:   func(context.Context, storage.InventoryOrigin) error { return nil },
	})
	if err != nil {
		t.Fatalf("DropOffs.Open: %v", err)
	}
	copied, err := comp.Inbox.Copy(t.Context(), storageID, openedDrop)
	openedDrop.Close()
	if err != nil {
		t.Fatalf("Inbox.Copy: %v", err)
	}
	invPayload := extid.Payload{11}
	invID := extid.NewInventoryID(invPayload).String()
	if err := copied.Keep(t.Context(), invPayload); err != nil {
		t.Fatalf("copied.Keep: %v", err)
	}

	// Exercise Runner through the composition.
	proc, err := comp.Runner.Hold(storageID, extid.Payload{12})
	if err != nil {
		t.Fatalf("Runner.Hold: %v", err)
	}
	if err := proc.Abandon(); err != nil {
		t.Fatalf("proc.Abandon: %v", err)
	}

	// Everything must live under movedDir; decoyDir behind the symlink must stay empty.
	if _, err := os.Stat(filepath.Join(movedDir, dropoff.FolderName)); err != nil {
		t.Fatalf("moved drop-offs folder missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(movedDir, compose.DefaultInventoriesDir, storageID.String(), invID, "manifest.json")); err != nil {
		t.Fatalf("moved kept inventory missing: %v", err)
	}
	if entries, err := os.ReadDir(decoyDir); err != nil || len(entries) != 0 {
		t.Fatalf("decoy directory holds %v, %v; want empty", entries, err)
	}

	// Closing the composition must not close the caller-owned ListingHomeFolder.
	if err := comp.Lister.Close(context.Background()); err != nil {
		t.Fatalf("Lister.Close: %v", err)
	}
	if err := comp.Close(); err != nil {
		t.Fatalf("Composition.Close: %v", err)
	}
	if _, err := held.Stat(); err != nil {
		t.Fatalf("ListingHomeFolder was closed by Composition.Close: %v", err)
	}
}

func TestBuildAndRunnerRejectFolderWithoutRoot(t *testing.T) {
	secret := make([]byte, storage.MinCursorSecret)
	for i := range secret {
		secret[i] = byte(i + 1)
	}
	parent, err := localfs.OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	if err := parent.MakeFolder("child"); err != nil {
		t.Fatal(err)
	}
	child, err := parent.Folder("child")
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()

	if _, err := listingrun.New(listingrun.Options{
		HomeFolder:    child,
		StopAllowance: time.Second,
	}); !errors.Is(err, localfs.ErrNoRoot) {
		t.Fatalf("listingrun.New(child without root) = %v, want localfs.ErrNoRoot", err)
	}

	if _, err := compose.Build(compose.Config{
		Store:             &stubStore{},
		Machine:           storage.Machine{Hostname: storage.NoHostname},
		Locations:         storage.NoLocationLookup,
		ListingHomeFolder: child,
		CursorSecret:      secret,
	}); !errors.Is(err, localfs.ErrNoRoot) {
		t.Fatalf("compose.Build(ListingHomeFolder without root) = %v, want localfs.ErrNoRoot", err)
	}
}
