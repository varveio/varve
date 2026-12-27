// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// resourceRules are the rules that hold for Filesystems and Buckets
// alike: their reads as storage.Resource, their update
// (storage.BucketRepository.UpdateStorage), and an Azure container's
// update with its storage account's other containers.
var resourceRules = []rule{
	{"ReadsOfNone", testResourceReadsOfNone, core},
	{"List", testResourceList, core},
	{"Update", testStorageUpdate, core},
	{"ContainerAttributes", testStorageContainerAttributes, core},
	{"AzurePricing", testAzurePricing, core},
}

// notFound reports whether err is one of the errors a read of a storage
// the record does not hold may be; the server answers each the same.
func notFound(err error) bool {
	return errors.Is(err, storage.ErrStorageNotFound) || errors.Is(err, storage.ErrFilesystemNotFound) || errors.Is(err, storage.ErrBucketNotFound)
}

// testResourceReadsOfNone reads and updates storages the record does not
// hold: GetResource of an unknown ID is not found, and a slug that names
// nothing, or names the machine, is storage.ErrStorageNotFound to an
// update.
func testResourceReadsOfNone(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addFilesystem("file:///mnt/a", nil)
	keep := func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) { return current, nil }

	for _, id := range []extid.StorageID{
		storageID(extid.Filesystem, extid.Payload{'f', 99}),
		storageID(extid.Bucket, extid.Payload{'b', 99}),
	} {
		if _, err := r.store.GetResource(r.ctx(), id); !notFound(err) {
			t.Errorf("GetResource(%v) = %v, want not found", id, err)
		}
	}
	for _, slug := range []string{"nowhere", host.Name} {
		_, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{Slug: slug}, at(1), keep, storage.UpdateStorageOptions{})
		wantIs(t, "UpdateStorage("+slug+")", err, storage.ErrStorageNotFound)
	}
}

// testResourceList lists every Filesystem and Bucket once, each as it was
// added and as GetResource reads it, with its root's description and tags.
//
// The list's order is not stated, and the suite does not rely on one.
func testResourceList(t *testing.T, s *suite) {
	r := newRecord(t, s)
	type added struct {
		id          extid.StorageID
		slug        string
		description *string
		tags        map[string]string
	}
	var want []added
	for _, slug := range []string{"disk", "work"} {
		addition := r.filesystemAddition("file:///mnt/"+slug, new(slug))
		addition.Description, addition.Tags = new("about "+slug), tags("team", slug)
		if _, err := r.store.AddFilesystem(r.ctx(), addition); err != nil {
			t.Fatalf("AddFilesystem = %v", err)
		}
		want = append(want, added{storageID(extid.Filesystem, addition.Record.ID), slug, addition.Description, addition.Tags})
	}
	bucket := bucketAddition(r.gcsBucket("lake", "lake"))
	bucket.Description, bucket.Tags = new("about lake"), tags("team", "lake")
	if _, _, err := r.store.AddBucket(r.ctx(), bucket); err != nil {
		t.Fatalf("AddBucket = %v", err)
	}
	want = append(want, added{storageID(extid.Bucket, bucket.Record.ID), "lake", bucket.Description, bucket.Tags})

	listed, err := r.store.ListResources(r.ctx())
	if err != nil {
		t.Fatalf("ListResources = %v", err)
	}
	var got []added
	for _, resource := range listed {
		slug, _ := resource.Slug()
		got = append(got, added{resource.ID(), slug, resource.Description, resource.Tags})
		read, err := r.store.GetResource(r.ctx(), resource.ID())
		if err != nil {
			t.Fatalf("GetResource(%v) = %v", resource.ID(), err)
		}
		wantSame(t, "ListResources against GetResource", resource, read)
	}
	wantSameSet(t, "ListResources", got, want, func(a added) string { return a.slug })
}

// testStorageUpdate updates Filesystems and Buckets, named by ID or by
// slug: change is shown the storage as stored, a refusal of it or a slug
// another resource holds (*storage.SlugConflictError) writes nothing, an
// unchanged storage keeps its update time, and a changed one, also one
// whose live listing alone changed and one that change changed in place,
// a Bucket's setting included, is answered and read back with the change
// and now as its update time. A change that removes a Filesystem's slug is
// refused (storage.CheckStorageIdentity) and writes nothing.
func testStorageUpdate(t *testing.T, s *suite) {
	for _, test := range []struct {
		name   string
		kind   extid.Type
		bySlug bool
		change func(*storage.Resource) error
		// changed is whether the update writes.
		changed bool
		// conflict is the slug the update is refused for, held by the
		// other storage or the machine.
		conflict string
		// invalid is whether the change is one no store may write.
		invalid bool
	}{
		{name: "UnchangedFilesystem", kind: extid.Filesystem, change: func(*storage.Resource) error { return nil }},
		{name: "UnchangedBucket", kind: extid.Bucket, bySlug: true, change: func(*storage.Resource) error { return nil }},
		{name: "SlugBySlug", kind: extid.Filesystem, bySlug: true, change: func(resource *storage.Resource) error { return setSlug(resource, "renamed") }, changed: true},
		{name: "SlugByID", kind: extid.Bucket, change: func(resource *storage.Resource) error { return setSlug(resource, "renamed") }, changed: true},
		{name: "SlugOfABucket", kind: extid.Filesystem, change: func(resource *storage.Resource) error { return setSlug(resource, "lake") }, conflict: "lake"},
		{name: "SlugOfAFilesystem", kind: extid.Bucket, change: func(resource *storage.Resource) error { return setSlug(resource, "disk") }, conflict: "disk"},
		{name: "SlugOfTheMachine", kind: extid.Bucket, bySlug: true, change: func(resource *storage.Resource) error { return setSlug(resource, host.Name) }, conflict: host.Name},
		{name: "SlugRemoved", kind: extid.Filesystem, change: func(resource *storage.Resource) error {
			resource.Filesystem.Slug = nil
			return nil
		}, invalid: true},
		{name: "Root", kind: extid.Filesystem, change: func(resource *storage.Resource) error {
			resource.Description, resource.Tags = new("renamed"), map[string]string{"team": "finance"}
			return nil
		}, changed: true},
		{name: "RootInPlace", kind: extid.Bucket, change: func(resource *storage.Resource) error {
			resource.Tags["team"], *resource.Description = "finance", "renamed"
			return nil
		}, changed: true},
		{name: "LiveListingOfAFilesystem", kind: extid.Filesystem, change: func(resource *storage.Resource) error {
			resource.Filesystem.LiveListing = !resource.Filesystem.LiveListing
			return nil
		}, changed: true},
		{name: "LiveListingOfABucket", kind: extid.Bucket, bySlug: true, change: func(resource *storage.Resource) error {
			resource.Bucket.LiveListing = !resource.Bucket.LiveListing
			return nil
		}, changed: true},
		{name: "SettingInPlace", kind: extid.Bucket, change: func(resource *storage.Resource) error {
			*resource.Bucket.Pricing.Location = "eu"
			return nil
		}, changed: true},
		{name: "Refused", kind: extid.Filesystem, bySlug: true, change: func(resource *storage.Resource) error {
			resource.Description = new("refused")
			return errRefused
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			filesystem := r.filesystemAddition("file:///mnt/a", new("disk"))
			filesystem.Description, filesystem.Tags = new("scratch"), map[string]string{"team": "ops"}
			if _, err := r.store.AddFilesystem(r.ctx(), filesystem); err != nil {
				t.Fatalf("AddFilesystem = %v", err)
			}
			bucket := bucketAddition(r.gcsBucket("lake", "lake"))
			bucket.Record.Pricing = storage.BucketPricing{Location: new("us"), LocationType: new("multi-region")}
			bucket.Description, bucket.Tags = new("scratch"), map[string]string{"team": "ops"}
			if _, _, err := r.store.AddBucket(r.ctx(), bucket); err != nil {
				t.Fatalf("AddBucket = %v", err)
			}
			id, slug, other := storageID(extid.Filesystem, filesystem.Record.ID), "disk", storageID(extid.Bucket, bucket.Record.ID)
			if test.kind == extid.Bucket {
				id, slug, other = other, "lake", id
			}
			ref := storage.StorageRef{ID: &id}
			if test.bySlug {
				ref = storage.StorageRef{Slug: slug}
			}
			before, err := r.store.GetResource(r.ctx(), id)
			if err != nil {
				t.Fatalf("GetResource = %v", err)
			}

			held := r.everything()

			var want storage.Resource
			answered, err := r.store.UpdateStorage(r.ctx(), ref, at(1), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
				wantSame(t, "change shown", current, before)
				changeErr := test.change(&current)
				want = current
				return current, changeErr
			}, storage.UpdateStorageOptions{})

			switch {
			case test.conflict == host.Name:
				wantSlugConflict(t, "UpdateStorage", err, test.conflict, extid.ID{Type: extid.Machine, Payload: host.ID})
				want = before
			case test.conflict != "":
				wantSlugConflict(t, "UpdateStorage", err, test.conflict, other.ID)
				want = before
			case test.invalid:
				if err == nil {
					t.Errorf("UpdateStorage = %s, want a refusal", format(answered))
				}
				want = before
			case test.name == "Refused":
				wantIs(t, "UpdateStorage", err, errRefused)
				want = before
			case err != nil:
				t.Fatalf("UpdateStorage = %v", err)
			case !test.changed:
				want = before
				wantSame(t, "UpdateStorage", answered, want)
			default:
				wantSame(t, "UpdateStorage", withoutTimes(answered), withoutTimes(want))
				if !answered.UpdatedAt().Equal(at(1)) {
					t.Errorf("UpdateStorage update time = %v, want %v", answered.UpdatedAt(), at(1))
				}
				want = answered
			}
			read, err := r.store.GetResource(r.ctx(), id)
			if err != nil {
				t.Fatalf("GetResource = %v", err)
			}
			wantSame(t, "GetResource", read, want)
			if !test.changed {
				wantHeld(t, "after an update that writes nothing", r.everything(), held)
			}
		})
	}
}

// setSlug gives resource slug.
func setSlug(resource *storage.Resource, slug string) error {
	if resource.Filesystem != nil {
		resource.Filesystem.Slug = &slug
	} else {
		resource.Bucket.Slug = slug
	}
	return nil
}

// withoutTimes is resource without its update times, which a test checks
// by Resource.UpdatedAt instead: whether the storage's or the root's time
// moves for a change is the store's to keep.
func withoutTimes(resource storage.Resource) storage.Resource {
	resource.RootUpdatedAt = time.Time{}
	if resource.Filesystem != nil {
		filesystem := *resource.Filesystem
		filesystem.UpdatedAt = time.Time{}
		resource.Filesystem = &filesystem
	}
	if resource.Bucket != nil {
		bucket := *resource.Bucket
		bucket.UpdatedAt = time.Time{}
		resource.Bucket = &bucket
	}
	return resource
}

// testStorageContainerAttributes verifies that Filesystem and Bucket
// container attributes persist through AddFilesystem, AddBucket, and
// UpdateStorage and remain distinct from attributes set on the root path "".
func testStorageContainerAttributes(t *testing.T, s *suite) {
	r := newRecord(t, s)

	fsAdd := r.filesystemAddition("file:///mnt/a", new("disk"))
	fsAdd.Attributes = map[string]storage.AttributeValue{
		"tier":   "nvme",
		"labels": []string{"fast", "local"},
	}
	if _, err := r.store.AddFilesystem(r.ctx(), fsAdd); err != nil {
		t.Fatalf("AddFilesystem = %v", err)
	}
	fsID := storageID(extid.Filesystem, fsAdd.Record.ID)

	bkAdd := bucketAddition(r.gcsBucket("lake", "lake"))
	bkAdd.Attributes = map[string]storage.AttributeValue{
		"publisher": "nf-core",
		"formats":   []string{"bam", "fastq"},
	}
	if _, _, err := r.store.AddBucket(r.ctx(), bkAdd); err != nil {
		t.Fatalf("AddBucket = %v", err)
	}
	bkID := storageID(extid.Bucket, bkAdd.Record.ID)

	// Set distinct root "" path attributes on the Filesystem; they must not
	// overwrite or mix with container attributes.
	r.register(fsID, "", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"root_only": "yes"},
	}, at(1))

	fsRes, err := r.store.GetResource(r.ctx(), fsID)
	if err != nil {
		t.Fatalf("GetResource(fs) = %v", err)
	}
	wantSame(t, "fs container attributes", fsRes.Attributes, map[string]storage.AttributeValue{
		"tier":   "nvme",
		"labels": []string{"fast", "local"},
	})
	rootState := r.state(fsID, "")
	wantSame(t, "fs root path attributes", rootState.Registration.Attributes, map[string]storage.AttributeValue{
		"root_only": "yes",
	})

	// Update container attributes via UpdateStorage.
	updated, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &bkID}, at(2), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		next := map[string]storage.AttributeValue{
			"publisher": "example-org",
			"formats":   []string{"bam", "cram"},
		}
		current.Attributes = next
		current.Bucket.Attributes = next
		return current, nil
	}, storage.UpdateStorageOptions{})
	if err != nil {
		t.Fatalf("UpdateStorage(bk) = %v", err)
	}
	wantSame(t, "updated bucket container attributes", updated.Attributes, map[string]storage.AttributeValue{
		"publisher": "example-org",
		"formats":   []string{"bam", "cram"},
	})
}
