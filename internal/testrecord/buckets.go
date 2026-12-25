// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// bucketRules are the rules of the record's Buckets
// (storage.BucketRepository and the server's Bucket reads).
var bucketRules = []rule{
	{"ReadsOfNone", testBucketReadsOfNone, core},
	{"ReadsAgree", testBucketReadsAgree, core},
	{"Reader", testBucketReader, core},
	{"ReaderWhileListed", testBucketReaderWhileListed, core},
	{"AddAtARecordedIdentity", testBucketAddAtARecordedIdentity, core},
	{"AddRefused", testBucketAddRefused, core},
}

// testBucketReadsOfNone reads Buckets the record does not hold, by ID and
// by slug, a Filesystem's slug included: each is storage.ErrBucketNotFound,
// and the list is empty.
func testBucketReadsOfNone(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addFilesystem("file:///mnt/a", new("disk"))

	_, err := r.store.GetBucketByID(r.ctx(), extid.Payload{'b', 99})
	wantIs(t, "GetBucketByID", err, storage.ErrBucketNotFound)
	for _, slug := range []string{"nowhere", "disk"} {
		_, err := r.store.GetBucketBySlug(r.ctx(), slug)
		wantIs(t, "GetBucketBySlug("+slug+")", err, storage.ErrBucketNotFound)
	}
	buckets, err := r.store.ListBuckets(r.ctx())
	wantNone(t, "ListBuckets", buckets, err)
}

// testBucketReadsAgree adds Buckets of each provider's settings and reads
// each back by every read as it was written, its instants to the
// microsecond, with the addition's description and tags on its root, which
// is registered with it.
func testBucketReadsAgree(t *testing.T, s *suite) {
	for _, test := range []struct {
		name   string
		bucket func(r *record) storage.BucketRecord
	}{
		{"GCS", func(r *record) storage.BucketRecord {
			bucket := r.gcsBucket("archive", "archive")
			bucket.Pricing = storage.BucketPricing{Location: new("us"), LocationType: new("dual-region"), DataLocations: []string{"us-central1", "us-east1"}}
			return bucket
		}},
		{"S3", func(r *record) storage.BucketRecord {
			bucket := r.s3Bucket("logs", "logs", "http://localhost:4566")
			bucket.Options["profile"] = "audit"
			return bucket
		}},
		{"Settings", func(r *record) storage.BucketRecord {
			bucket := r.gcsBucket("quiet", "quiet")
			bucket.LiveListing, bucket.InventoryRetention, bucket.UpdatedAt = false, storage.RetentionAll, at(1)
			return bucket
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			want := test.bucket(r)
			addition := bucketAddition(want)
			addition.Description, addition.Tags = new("cold data"), map[string]string{"team": "ops"}

			added, created, err := r.store.AddBucket(r.ctx(), addition)
			if err != nil || !created || added.Bucket == nil {
				t.Fatalf("AddBucket = (%s, %t, %v), want a new Bucket", format(added), created, err)
			}
			wantSame(t, "AddBucket", *added.Bucket, want)
			wantSame(t, "AddBucket description", added.Description, addition.Description)
			wantSame(t, "AddBucket tags", added.Tags, addition.Tags)

			byID, err := r.store.GetBucketByID(r.ctx(), want.ID)
			if err != nil {
				t.Fatalf("GetBucketByID = %v", err)
			}
			wantSame(t, "GetBucketByID", byID, want)
			bySlug, err := r.store.GetBucketBySlug(r.ctx(), want.Slug)
			if err != nil {
				t.Fatalf("GetBucketBySlug = %v", err)
			}
			wantSame(t, "GetBucketBySlug", bySlug, want)
			listed, err := r.store.ListBuckets(r.ctx())
			if err != nil {
				t.Fatalf("ListBuckets = %v", err)
			}
			wantSame(t, "ListBuckets", listed, []storage.BucketRecord{want})

			root, err := r.store.GetRegisteredPath(r.ctx(), added.ID().Owner(), "")
			if err != nil || root.Path != "" || !same(root.Description, addition.Description) {
				t.Errorf("GetRegisteredPath of the root = (%s, %v), want it registered with the description", format(root), err)
			}
		})
	}
}

// testBucketReader reads back a Bucket's reader as it was added, the server
// where none was given, and as it was changed.
func testBucketReader(t *testing.T, s *suite) {
	r := newRecord(t, s)
	client, unstated := r.gcsBucket("client", "client"), r.gcsBucket("unstated", "unstated")
	client.Reader, unstated.Reader = storage.ReaderClient, ""
	r.addBucket(client)
	changed := r.addBucket(unstated)

	wantReaders := func(when string, want ...storage.BucketReader) {
		t.Helper()
		var got []storage.BucketReader
		for _, id := range []extid.Payload{client.ID, unstated.ID} {
			bucket, err := r.store.GetBucketByID(r.ctx(), id)
			if err != nil {
				t.Fatalf("GetBucketByID = %v", err)
			}
			got = append(got, bucket.Reader)
		}
		wantSame(t, "readers "+when, got, want)
	}
	wantReaders("as added", storage.ReaderClient, storage.ReaderServer)

	_, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &changed}, at(1), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		bucket := *current.Bucket
		bucket.Reader = storage.ReaderClient
		return storage.Resource{Bucket: &bucket}, nil
	}, storage.UpdateStorageOptions{})
	if err != nil {
		t.Fatalf("UpdateStorage = %v", err)
	}
	wantReaders("after the change", storage.ReaderClient, storage.ReaderClient)
}

// testBucketReaderWhileListed makes the client the reader of a Bucket with an
// active inventory. The update is refused with INVENTORY_ACTIVE, naming the
// Bucket and that inventory, and nothing is written. Once the inventory has
// ended, the same update is made.
func testBucketReaderWhileListed(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		// status is that of the active inventory.
		status storage.InventoryStatus
	}{
		{"Pending", storage.InventoryPending},
		{"Running", storage.InventoryRunning},
		{"Canceling", storage.InventoryCanceling},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			lake := r.addBucket(r.gcsBucket("lake", "lake"))
			ending := storage.ListingSettlement{StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(4), Result: listingResult(1, 4)}
			switch test.status {
			case storage.InventoryPending:
				ending.ID = r.pending(lake, 1).ID
			case storage.InventoryRunning:
				ending.ID = r.running(lake, 1).ID
			case storage.InventoryCanceling:
				ending.ID = r.running(lake, 1).ID
				if _, asked, err := r.store.RequestListingCancel(r.ctx(), ending.ID, at(2)); err != nil || !asked {
					t.Fatalf("RequestListingCancel = (%t, %v)", asked, err)
				}
				ending.CancelSeen, ending.Status, ending.Result = true, storage.InventoryCanceled, nil
			}
			if active := r.readInventory(ending.ID); active.Status != test.status {
				t.Fatalf("the inventory is %s, want %s", active.Status, test.status)
			}

			change := func() (storage.Resource, error) {
				return r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &lake}, at(3), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
					bucket := *current.Bucket
					bucket.Reader = storage.ReaderClient
					return storage.Resource{Bucket: &bucket, Description: new("read by its client")}, nil
				}, storage.UpdateStorageOptions{})
			}
			held := r.everything()
			_, err := change()
			wantCode(t, "UpdateStorage while the Bucket is listed", err, apierr.CodeInventoryActive)
			var refusal *apierr.Error
			if errors.As(err, &refusal) {
				wantSame(t, "the refusal's details", refusal.Details(), map[string]any{"storage_id": lake.String(), "inventory_id": extid.NewInventoryID(ending.ID).String()})
			}
			if bucket, err := r.store.GetBucketByID(r.ctx(), lake.Payload); err != nil || bucket.Reader != storage.ReaderServer {
				t.Errorf("GetBucketByID after the refusal = (%s, %v), want the reader server", format(bucket), err)
			}
			wantHeld(t, "after the refusal", r.everything(), held)

			if settled, _, err := r.settle(ending); err != nil || !settled {
				t.Fatalf("SettleListing = (%t, %v)", settled, err)
			}
			changed, err := change()
			if err != nil || changed.Bucket == nil || changed.Bucket.Reader != storage.ReaderClient {
				t.Errorf("UpdateStorage after the listing = (%s, %v), want the reader client", format(changed), err)
			}
		})
	}
}

// testBucketAddAtARecordedIdentity adds a Bucket at the provider, namespace
// and name of one the record holds: the repeat is shown it, and the add
// answers it as it is and adds nothing, or returns the repeat's refusal. A
// Bucket of the same name in another namespace is another Bucket.
func testBucketAddAtARecordedIdentity(t *testing.T, s *suite) {
	for _, test := range []struct {
		name      string
		change    func(*storage.BucketRecord)
		refuse    bool
		wantAdded bool
	}{
		{name: "SameIdentity", change: func(b *storage.BucketRecord) { b.Slug = "other" }},
		{name: "Refused", change: func(b *storage.BucketRecord) { b.Slug = "other" }, refuse: true},
		{name: "OtherNamespace", change: func(b *storage.BucketRecord) {
			b.Slug, b.Namespace, b.Options["endpoint_url"] = "other", "http://b.test", "http://b.test"
		}, wantAdded: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			first := r.s3Bucket("lake", "lake", "http://a.test")
			r.addBucket(first)
			again := r.s3Bucket("lake", "lake", "http://a.test")
			test.change(&again)

			held := r.everything()

			var shown []storage.Resource
			addition := bucketAddition(again)
			addition.Repeat = func(recorded storage.Resource) error {
				shown = append(shown, recorded)
				if test.refuse {
					return errRefused
				}
				return nil
			}
			added, created, err := r.store.AddBucket(r.ctx(), addition)

			buckets, listErr := r.store.ListBuckets(r.ctx())
			if listErr != nil {
				t.Fatalf("ListBuckets = %v", listErr)
			}
			switch {
			case test.wantAdded:
				if err != nil || !created || added.ID().Payload != again.ID || len(shown) != 0 || len(buckets) != 2 {
					t.Errorf("AddBucket = (%s, %t, %v), shown %d, listed %d; want a second Bucket", format(added), created, err, len(shown), len(buckets))
				}
			case test.refuse:
				wantIs(t, "AddBucket", err, errRefused)
				if len(buckets) != 1 || !same(buckets[0], first) {
					t.Errorf("ListBuckets after a refusal = %s, want the first alone", format(buckets))
				}
				wantHeld(t, "after the refusal", r.everything(), held)
			default:
				if err != nil || created || added.Bucket == nil || !same(*added.Bucket, first) {
					t.Errorf("AddBucket = (%s, %t, %v), want the first Bucket, not created", format(added), created, err)
				}
				if len(shown) != 1 || shown[0].Bucket == nil || shown[0].Bucket.ID != first.ID || len(buckets) != 1 {
					t.Errorf("repeat shown %s and %d Buckets listed, want the first alone", format(shown), len(buckets))
				}
			}
		})
	}
}

// testBucketAddRefused refuses a new Bucket, by its admission, a slug
// another storage holds (*storage.SlugConflictError), a cloud account it
// cannot belong to (storage.ErrCloudAccountMismatch: another cloud's, or
// any for a Bucket at a custom endpoint) or a provider this binary does
// not know, and finds nothing added.
func testBucketAddRefused(t *testing.T, s *suite) {
	for _, test := range []struct {
		name   string
		refuse func(r *record, addition *storage.BucketAddition) (owner extid.ID)
		want   error
	}{
		{
			name: "Admit",
			refuse: func(_ *record, addition *storage.BucketAddition) extid.ID {
				addition.Admit = func() error { return errRefused }
				return extid.ID{}
			},
			want: errRefused,
		},
		{
			name: "SlugOfAFilesystem",
			refuse: func(r *record, addition *storage.BucketAddition) extid.ID {
				addition.Record.Slug = "disk"
				return r.addFilesystem("file:///mnt/a", new("disk")).ID
			},
			want: storage.ErrSlugConflict,
		},
		{
			name: "SlugOfABucket",
			refuse: func(r *record, addition *storage.BucketAddition) extid.ID {
				addition.Record.Slug = "lake"
				return r.addBucket(r.gcsBucket("lake", "lake")).ID
			},
			want: storage.ErrSlugConflict,
		},
		{
			name: "UnknownProvider",
			refuse: func(_ *record, addition *storage.BucketAddition) extid.ID {
				addition.Record.Provider = "ftp"
				return extid.ID{}
			},
		},
		{
			name: "CloudAccountOfAnotherProvider",
			refuse: func(r *record, addition *storage.BucketAddition) extid.ID {
				account := r.cloudAccount(storage.CloudProviderAWS, "prod")
				r.addCloudAccount(account)
				addition.Record.CloudAccount = &account.ID
				return extid.ID{}
			},
			want: storage.ErrCloudAccountMismatch,
		},
		{
			name: "CloudAccountAtAnEndpoint",
			refuse: func(r *record, addition *storage.BucketAddition) extid.ID {
				account := r.cloudAccount(storage.CloudProviderAWS, "prod")
				r.addCloudAccount(account)
				addition.Record = r.s3Bucket("archive", "archive", "http://a.test")
				addition.Record.CloudAccount = &account.ID
				return extid.ID{}
			},
			want: storage.ErrCloudAccountMismatch,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			addition := bucketAddition(r.gcsBucket("archive", "archive"))
			owner := test.refuse(r, &addition)
			before, err := r.store.ListBuckets(r.ctx())
			if err != nil {
				t.Fatalf("ListBuckets = %v", err)
			}
			held := r.everything()

			_, _, err = r.store.AddBucket(r.ctx(), addition)
			switch {
			case test.want == nil:
				if err == nil {
					t.Errorf("AddBucket = nil, want a refusal")
				}
			case test.want == storage.ErrSlugConflict:
				wantSlugConflict(t, "AddBucket", err, addition.Record.Slug, owner)
			default:
				wantIs(t, "AddBucket", err, test.want)
			}
			after, err := r.store.ListBuckets(r.ctx())
			if err != nil || !same(after, before) {
				t.Errorf("ListBuckets after a refusal = (%s, %v), want %s", format(after), err, format(before))
			}
			wantHeld(t, "after the refusal", r.everything(), held)
		})
	}
}
