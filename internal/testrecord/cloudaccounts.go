// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// cloudAccountRules are the rules of the record's cloud accounts
// (storage.CloudAccountRepository and the server's cloud account reads).
var cloudAccountRules = []rule{
	{"ReadsOfNone", testCloudAccountReadsOfNone, core},
	{"Add", testCloudAccountAdd, core},
	{"Identity", testCloudAccountIdentity, core},
	{"Buckets", testCloudAccountBuckets, core},
	{"Edit", testCloudAccountEdit, core},
	{"Remove", testCloudAccountRemove, core},
}

// testCloudAccountReadsOfNone reads, edits and removes cloud accounts the
// record does not hold, by ID and by slug: each is
// storage.ErrCloudAccountNotFound, and the list is empty.
func testCloudAccountReadsOfNone(t *testing.T, s *suite) {
	r := newRecord(t, s)
	unknown := extid.Payload{'c', 99}
	edit := func(current storage.CloudAccountRecord, _ []storage.CloudAccountRecord) (storage.CloudAccountRecord, error) {
		return current, nil
	}

	_, err := r.store.GetCloudAccountByID(r.ctx(), unknown)
	wantIs(t, "GetCloudAccountByID", err, storage.ErrCloudAccountNotFound)
	_, err = r.store.GetCloudAccountBySlug(r.ctx(), "nowhere")
	wantIs(t, "GetCloudAccountBySlug", err, storage.ErrCloudAccountNotFound)
	_, err = r.store.EditCloudAccount(r.ctx(), storage.CloudAccountRef{ID: unknown}, at(1), edit)
	wantIs(t, "EditCloudAccount by ID", err, storage.ErrCloudAccountNotFound)
	_, err = r.store.EditCloudAccount(r.ctx(), storage.CloudAccountRef{Slug: "nowhere"}, at(1), edit)
	wantIs(t, "EditCloudAccount by slug", err, storage.ErrCloudAccountNotFound)
	_, err = r.store.RemoveCloudAccount(r.ctx(), storage.CloudAccountRef{Slug: "nowhere"}, func(storage.CloudAccountRecord) error { return nil })
	wantIs(t, "RemoveCloudAccount", err, storage.ErrCloudAccountNotFound)
	accounts, err := r.store.ListCloudAccounts(r.ctx())
	wantNone(t, "ListCloudAccounts", accounts, err)
}

// testCloudAccountAdd adds cloud accounts: decide is shown every one in
// slug order (storage.CloudAccountRepository states it, not its
// collation), a decision not to create stores nothing and answers what
// decide returned, a refusal of decide is returned as it is and stores
// nothing, and an account created is read back as it was written by every
// read, in slug order.
func testCloudAccountAdd(t *testing.T, s *suite) {
	r := newRecord(t, s)
	var accounts []storage.CloudAccountRecord
	// The slugs are of one case, so that their order is the same by bytes
	// and by any collation.
	for _, slug := range []string{"b", "c", "a"} {
		account := r.cloudAccount(storage.CloudProviderAWS, slug)
		account.Description, account.Tags = new("team "+slug), map[string]string{"owner": slug}
		account.ProviderAccountID, account.AWSProfile = new("12345678901"+slug), new("read-"+slug)
		r.addCloudAccount(account)
		accounts = append(accounts, account)
	}
	ordered := []storage.CloudAccountRecord{accounts[2], accounts[0], accounts[1]}

	for _, test := range []struct {
		name   string
		create bool
		err    error
	}{
		{name: "Found"},
		{name: "Refused", create: true, err: errRefused},
	} {
		var shown []storage.CloudAccountRecord
		decided := r.cloudAccount(storage.CloudProviderGCP, "new")
		held := r.everything()
		answered, created, err := r.store.AddCloudAccount(r.ctx(), func(accounts []storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error) {
			shown = accounts
			return decided, test.create, test.err
		})
		wantSame(t, test.name+" decide shown", shown, ordered)
		if test.err != nil {
			wantIs(t, test.name+" AddCloudAccount", err, test.err)
			wantHeld(t, "after the refusal", r.everything(), held)
		} else if err != nil || created || !same(answered, decided) {
			t.Errorf("%s AddCloudAccount = (%s, %t, %v), want what decide returned, not created", test.name, format(answered), created, err)
		}
	}

	listed, err := r.store.ListCloudAccounts(r.ctx())
	if err != nil {
		t.Fatalf("ListCloudAccounts = %v", err)
	}
	wantSame(t, "ListCloudAccounts", listed, ordered)
	for _, want := range accounts {
		byID, err := r.store.GetCloudAccountByID(r.ctx(), want.ID)
		if err != nil {
			t.Fatalf("GetCloudAccountByID = %v", err)
		}
		wantSame(t, "GetCloudAccountByID", byID, want)
		bySlug, err := r.store.GetCloudAccountBySlug(r.ctx(), want.Slug)
		if err != nil {
			t.Fatalf("GetCloudAccountBySlug = %v", err)
		}
		wantSame(t, "GetCloudAccountBySlug", bySlug, want)
	}
}

// testCloudAccountIdentity adds a second cloud account with the first's
// slug, or with its provider and provider account ID, and finds it
// refused as storage.ErrCloudAccountConflict, with nothing stored. Accounts
// with no provider account ID, or of another provider, do not collide. An
// account of a provider this binary does not know is refused.
func testCloudAccountIdentity(t *testing.T, s *suite) {
	for _, test := range []struct {
		name     string
		second   func(first storage.CloudAccountRecord, r *record) storage.CloudAccountRecord
		conflict bool
	}{
		{
			name: "Slug",
			second: func(first storage.CloudAccountRecord, r *record) storage.CloudAccountRecord {
				return r.cloudAccount(storage.CloudProviderGCP, first.Slug)
			},
			conflict: true,
		},
		{
			name: "ProviderAccountID",
			second: func(first storage.CloudAccountRecord, r *record) storage.CloudAccountRecord {
				second := r.cloudAccount(storage.CloudProviderAWS, "again")
				second.ProviderAccountID = first.ProviderAccountID
				return second
			},
			conflict: true,
		},
		{
			name: "ProviderAccountIDOfAnotherProvider",
			second: func(first storage.CloudAccountRecord, r *record) storage.CloudAccountRecord {
				second := r.cloudAccount(storage.CloudProviderGCP, "again")
				second.ProviderAccountID = first.ProviderAccountID
				return second
			},
		},
		{
			name: "UnknownProvider",
			second: func(_ storage.CloudAccountRecord, r *record) storage.CloudAccountRecord {
				return r.cloudAccount("oracle", "again")
			},
			conflict: true,
		},
		{
			name: "NoProviderAccountID",
			second: func(_ storage.CloudAccountRecord, r *record) storage.CloudAccountRecord {
				return r.cloudAccount(storage.CloudProviderAWS, "again")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			first := r.cloudAccount(storage.CloudProviderAWS, "prod")
			if test.name != "NoProviderAccountID" {
				first.ProviderAccountID = new("123456789012")
			}
			r.addCloudAccount(first)
			second := test.second(first, r)
			held := r.everything()

			_, created, err := r.store.AddCloudAccount(r.ctx(), func([]storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error) {
				return second, true, nil
			})
			accounts, listErr := r.store.ListCloudAccounts(r.ctx())
			if listErr != nil {
				t.Fatalf("ListCloudAccounts = %v", listErr)
			}
			if test.conflict {
				if test.name == "UnknownProvider" {
					if err == nil {
						t.Errorf("AddCloudAccount of an unknown provider = nil, want a refusal")
					}
				} else {
					wantIs(t, "AddCloudAccount", err, storage.ErrCloudAccountConflict)
				}
				if len(accounts) != 1 {
					t.Errorf("ListCloudAccounts after a conflict = %s, want the first alone", format(accounts))
				}
				wantHeld(t, "after the refusal", r.everything(), held)
				return
			}
			if err != nil || !created || len(accounts) != 2 {
				t.Errorf("AddCloudAccount = (%t, %v) with %d listed, want a second account", created, err, len(accounts))
			}
		})
	}
}

// testCloudAccountBuckets binds Buckets to a cloud account: its BucketCount
// counts them, and a Bucket's read fills CloudAccountAWSProfile with the
// account's profile, which reads the Bucket when it has none of its own.
// The Bucket's listing binding (InventoryListingBinding) carries the
// profile that reads it: its own, else its account's, else none, and none
// for a GCS Bucket whatever its account holds, as the Bucket's settings
// are after a change of them. A change to an account the Bucket cannot
// belong to (storage.ErrCloudAccountMismatch) or one the record does not
// hold (storage.ErrCloudAccountNotFound) is refused and changes nothing.
func testCloudAccountBuckets(t *testing.T, s *suite) {
	r := newRecord(t, s)
	account := r.cloudAccount(storage.CloudProviderAWS, "prod")
	account.AWSProfile = new("prod-read")
	r.addCloudAccount(account)
	ids := map[string]extid.StorageID{}
	for _, name := range []string{"logs", "audit"} {
		bucket := r.gcsBucket(name, name)
		bucket.Provider, bucket.Namespace = storage.BucketProviderS3, "aws"
		bucket.Region, bucket.UsePathStyle, bucket.CloudAccount = new("us-east-1"), new(false), &account.ID
		if name == "audit" {
			bucket.AWSProfile = new("audit")
		}
		ids[name] = r.addBucket(bucket)
	}
	r.addBucket(r.gcsBucket("lake", "lake"))
	read, err := r.store.GetCloudAccountBySlug(r.ctx(), "prod")
	if err != nil || read.BucketCount != 2 {
		t.Errorf("GetCloudAccountBySlug = (%s, %v), want 2 Buckets", format(read), err)
	}
	listed, err := r.store.ListCloudAccounts(r.ctx())
	if err != nil || len(listed) != 1 || listed[0].BucketCount != 2 {
		t.Errorf("ListCloudAccounts = (%s, %v), want 2 Buckets", format(listed), err)
	}
	bucket, err := r.store.GetBucketBySlug(r.ctx(), "logs")
	if err != nil || bucket.AWSProfile != nil || !same(bucket.CloudAccountAWSProfile, new("prod-read")) || !same(bucket.ReadProfile(), new("prod-read")) {
		t.Errorf("GetBucketBySlug = (%s, %v), want read with the account's profile", format(bucket), err)
	}

	alone := r.gcsBucket("alone", "alone")
	alone.Provider, alone.Namespace, alone.Region, alone.UsePathStyle = storage.BucketProviderS3, "aws", new("us-east-1"), new(false)
	aloneID := r.addBucket(alone)
	// The store keeps a profile on any account it is given; the service
	// refuses one on a GCP account.
	project := r.cloudAccount(storage.CloudProviderGCP, "research")
	project.AWSProfile = new("prod-read")
	r.addCloudAccount(project)
	research := r.gcsBucket("research", "research")
	research.CloudAccount = &project.ID
	researchID := r.addBucket(research)
	for _, test := range []struct {
		name string
		id   extid.StorageID
		want *string
	}{
		{"its account's", ids["logs"], new("prod-read")},
		{"its own", ids["audit"], new("audit")},
		{"none", aloneID, nil},
		{"a GCS Bucket's", researchID, nil},
	} {
		binding, err := r.store.InventoryListingBinding(r.ctx(), test.id)
		bucket, ok := binding.Bucket()
		if err != nil || !ok || !same(bucket.AWSProfile, test.want) {
			t.Errorf("InventoryListingBinding profile, %s = (%s, %t, %v), want %s", test.name, format(bucket.AWSProfile), ok, err, format(test.want))
		}
	}

	// A change of the Bucket's settings (UpdateStorage) is what the binding
	// reads next: bound to the account, then given a profile of its own.
	for _, test := range []struct {
		name   string
		change func(*storage.BucketRecord)
		want   string
	}{
		{"bound to the account", func(bucket *storage.BucketRecord) { bucket.CloudAccount = &account.ID }, "prod-read"},
		{"given its own profile", func(bucket *storage.BucketRecord) { bucket.AWSProfile = new("alone") }, "alone"},
	} {
		if _, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &aloneID}, at(1), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
			changed := *current.Bucket
			test.change(&changed)
			current.Bucket = &changed
			return current, nil
		}, storage.UpdateStorageOptions{}); err != nil {
			t.Fatalf("UpdateStorage, %s = %v", test.name, err)
		}
		binding, err := r.store.InventoryListingBinding(r.ctx(), aloneID)
		bucket, _ := binding.Bucket()
		if err != nil || !same(bucket.AWSProfile, new(test.want)) {
			t.Errorf("InventoryListingBinding profile, %s = (%s, %v), want %q", test.name, format(bucket.AWSProfile), err, test.want)
		}
	}

	before, err := r.store.GetBucketByID(r.ctx(), aloneID.Payload)
	if err != nil {
		t.Fatalf("GetBucketByID = %v", err)
	}
	held := r.everything()
	for _, test := range []struct {
		name    string
		account extid.Payload
		want    error
	}{
		{"another cloud's account", project.ID, storage.ErrCloudAccountMismatch},
		{"an account not recorded", extid.Payload{'c', 99}, storage.ErrCloudAccountNotFound},
	} {
		_, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &aloneID}, at(2), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
			changed := *current.Bucket
			changed.CloudAccount = &test.account
			current.Bucket = &changed
			return current, nil
		}, storage.UpdateStorageOptions{})
		wantIs(t, "UpdateStorage to "+test.name, err, test.want)
		after, err := r.store.GetBucketByID(r.ctx(), aloneID.Payload)
		if err != nil || !same(after, before) {
			t.Errorf("GetBucketByID after the refusal of %s = (%s, %v), want %s", test.name, format(after), err, format(before))
		}
		wantHeld(t, "after the refusal of "+test.name, r.everything(), held)
	}
}

// testCloudAccountEdit edits a cloud account, named by ID or by slug: edit
// is shown it and every account in slug order, an unchanged result keeps
// the update time, a changed one is stored with now as it and keeps the
// creation time, also when edit changed what it was shown in place, its
// AWS profile alone among them, and a refusal of edit is returned as it is
// and stores nothing. The account is read back so by ID and in the list.
func testCloudAccountEdit(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		ref  func(storage.CloudAccountRecord) storage.CloudAccountRef
		edit func(*storage.CloudAccountRecord) error
		// changed is whether the edit is stored.
		changed bool
	}{
		{
			name: "UnchangedByID",
			ref:  func(a storage.CloudAccountRecord) storage.CloudAccountRef { return storage.CloudAccountRef{ID: a.ID} },
			edit: func(*storage.CloudAccountRecord) error { return nil },
		},
		{
			name: "ChangedBySlug",
			ref: func(a storage.CloudAccountRecord) storage.CloudAccountRef {
				return storage.CloudAccountRef{Slug: a.Slug}
			},
			edit: func(a *storage.CloudAccountRecord) error {
				a.Slug, a.Name, a.Description, a.Tags = "renamed", "Renamed", nil, map[string]string{"team": "finance"}
				return nil
			},
			changed: true,
		},
		{
			name: "ChangedInPlace",
			ref:  func(a storage.CloudAccountRecord) storage.CloudAccountRef { return storage.CloudAccountRef{ID: a.ID} },
			edit: func(a *storage.CloudAccountRecord) error {
				a.Tags["team"], *a.Description = "finance", "audit"
				return nil
			},
			changed: true,
		},
		{
			name: "ProfileChangedInPlace",
			ref:  func(a storage.CloudAccountRecord) storage.CloudAccountRef { return storage.CloudAccountRef{ID: a.ID} },
			edit: func(a *storage.CloudAccountRecord) error {
				*a.AWSProfile = "audit"
				return nil
			},
			changed: true,
		},
		{
			name: "Refused",
			ref:  func(a storage.CloudAccountRecord) storage.CloudAccountRef { return storage.CloudAccountRef{ID: a.ID} },
			edit: func(a *storage.CloudAccountRecord) error {
				a.Name = "Refused"
				return errRefused
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			account := r.cloudAccount(storage.CloudProviderAWS, "prod")
			account.Description, account.Tags, account.AWSProfile = new("billing"), map[string]string{"team": "ops"}, new("prod-read")
			r.addCloudAccount(account)
			// Added second, with a later ID, and first by slug.
			other := r.cloudAccount(storage.CloudProviderGCP, "a")
			r.addCloudAccount(other)

			held := r.everything()

			var want storage.CloudAccountRecord
			answered, err := r.store.EditCloudAccount(r.ctx(), test.ref(account), at(1), func(current storage.CloudAccountRecord, accounts []storage.CloudAccountRecord) (storage.CloudAccountRecord, error) {
				wantSame(t, "edit shown", current, account)
				wantSame(t, "edit shown every account", accounts, []storage.CloudAccountRecord{other, account})
				want = current
				err := test.edit(&want)
				return want, err
			})

			if !test.changed {
				want = account
			} else {
				want.UpdatedAt = at(1)
			}
			if test.name == "Refused" {
				wantIs(t, "EditCloudAccount", err, errRefused)
				wantHeld(t, "after the refusal", r.everything(), held)
			} else if err != nil {
				t.Fatalf("EditCloudAccount = %v", err)
			} else {
				wantSame(t, "EditCloudAccount", answered, want)
			}
			read, err := r.store.GetCloudAccountByID(r.ctx(), account.ID)
			if err != nil {
				t.Fatalf("GetCloudAccountByID = %v", err)
			}
			wantSame(t, "GetCloudAccountByID", read, want)
			listed, err := r.store.ListCloudAccounts(r.ctx())
			if err != nil {
				t.Fatalf("ListCloudAccounts = %v", err)
			}
			wantSame(t, "ListCloudAccounts", listed, []storage.CloudAccountRecord{other, want})
		})
	}
}

// testCloudAccountRemove removes a cloud account: check is shown it, with
// its Bucket count, and its refusal is returned as it is and removes
// nothing; otherwise the account is answered as it was and is gone. An
// account a Bucket belongs to stays, as storage.ErrCloudAccountInUse,
// although check allows it.
func testCloudAccountRemove(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		// inUse is whether a Bucket belongs to the account.
		inUse bool
		// answer is what check returns, and want the removal's error.
		answer, want error
	}{
		{name: "Allowed"},
		{name: "Refused", inUse: true, answer: errRefused, want: errRefused},
		{name: "InUse", inUse: true, want: storage.ErrCloudAccountInUse},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			account := r.cloudAccount(storage.CloudProviderGCP, "project")
			r.addCloudAccount(account)
			if test.inUse {
				bucket := r.gcsBucket("lake", "lake")
				bucket.CloudAccount = &account.ID
				r.addBucket(bucket)
				account.BucketCount = 1
			}
			held := r.everything()

			var shown storage.CloudAccountRecord
			removed, err := r.store.RemoveCloudAccount(r.ctx(), storage.CloudAccountRef{Slug: "project"}, func(current storage.CloudAccountRecord) error {
				shown = current
				return test.answer
			})
			wantSame(t, "check shown", shown, account)
			read, readErr := r.store.GetCloudAccountByID(r.ctx(), account.ID)
			if test.want != nil {
				wantIs(t, "RemoveCloudAccount", err, test.want)
				if readErr != nil || !same(read, account) {
					t.Errorf("GetCloudAccountByID after a refusal = (%s, %v), want the account", format(read), readErr)
				}
				wantHeld(t, "after the refusal", r.everything(), held)
				return
			}
			if err != nil {
				t.Fatalf("RemoveCloudAccount = %v", err)
			}
			wantSame(t, "RemoveCloudAccount", removed, account)
			wantIs(t, "GetCloudAccountByID after the removal", readErr, storage.ErrCloudAccountNotFound)
		})
	}
}
