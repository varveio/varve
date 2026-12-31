// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// base is the instant the suite's records begin at. Its microseconds are
// not zero, so that a store that keeps less than the microsecond an
// instant reaches it with is seen to.
var base = time.Date(2026, 11, 23, 12, 0, 0, 123456000, time.UTC)

// at is minutes after base.
func at(minutes int) time.Time {
	return base.Add(time.Duration(minutes) * time.Minute)
}

// host is the machine the suite's Filesystems are on: the record's own, or for
// a store with NoOwnMachine one the fixture adds.
var host = storage.OwnMachine{ID: extid.Payload{'m', 1}, Name: "host"}

// record is one test's store and what the test added to it. Every ID it
// gives is new to the store, and no ID of one kind is another's.
type record struct {
	t     *testing.T
	suite *suite
	store Store
	ids   int
}

// newRecord opens a new, empty store for t.
func newRecord(t *testing.T, s *suite) *record {
	t.Helper()
	return &record{t: t, suite: s, store: s.open(t)}
}

// ctx is the context of the record's calls.
func (r *record) ctx() context.Context {
	return r.t.Context()
}

// payload is a new ID payload whose first byte is kind. Payloads ascend
// in the order they are given.
func (r *record) payload(kind byte) extid.Payload {
	r.ids++
	return extid.Payload{kind, byte(r.ids >> 16), byte(r.ids >> 8), byte(r.ids)}
}

// storageID is the ID of the storage of kind whose payload is payload.
func storageID(kind extid.Type, payload extid.Payload) extid.StorageID {
	return extid.StorageID{ID: extid.ID{Type: kind, Payload: payload}}
}

// filesystemAddition is a new Filesystem at locator on host, with slug,
// which a test may change before adding it. Its judge admits whatever is
// recorded at the place and reports no marker of its own. For a store with
// NoOwnMachine, host is added here unless the record has it.
func (r *record) filesystemAddition(locator string, slug *string) storage.FilesystemAddition {
	r.t.Helper()
	addition := storage.FilesystemAddition{
		Record: storage.FilesystemRecord{
			ID:                 r.payload('f'),
			Slug:               slug,
			DeclaredLocator:    locator,
			CurrentLocator:     locator,
			LiveListing:        true,
			InventoryRetention: storage.RetentionTwo,
			CreatedAt:          base,
			UpdatedAt:          base,
		},
		Own:     host,
		Now:     base,
		Judge:   func(*storage.Resource, storage.FilesystemByID) (bool, error) { return false, nil },
		Recheck: func(context.Context) error { return nil },
	}
	if r.suite.lacking(NoOwnMachine) {
		machine := storage.MachineRecord{ID: host.ID, Name: host.Name, CreatedAt: base, UpdatedAt: base}
		if _, _, err := r.store.AddMachine(r.ctx(), machine, func(storage.MachineRecord) error { return nil }); err != nil {
			r.t.Fatalf("AddMachine(%s) = %v", host.Name, err)
		}
		addition.Machine, addition.Own = &host.ID, storage.OwnMachine{}
	}
	return addition
}

// wantNoOwnMachine fails the test unless the record has no machine of its
// own: GetRecordMachine is nil and no error (server.Store).
func (r *record) wantNoOwnMachine(when string) {
	r.t.Helper()
	if machine, err := r.store.GetRecordMachine(r.ctx()); machine != nil || err != nil {
		r.t.Errorf("GetRecordMachine %s = (%s, %v), want (nil, nil)", when, format(machine), err)
	}
}

// addFilesystem adds a Filesystem at locator with slug and returns its ID.
func (r *record) addFilesystem(locator string, slug *string) extid.StorageID {
	r.t.Helper()
	added, err := r.store.AddFilesystem(r.ctx(), r.filesystemAddition(locator, slug))
	if err != nil {
		r.t.Fatalf("AddFilesystem(%s) = %v", locator, err)
	}
	return added.Resource.ID()
}

// addRemoteFilesystem adds the HDFS Filesystem at uri with slug and returns
// its ID.
func (r *record) addRemoteFilesystem(uri, slug string) extid.StorageID {
	r.t.Helper()
	added, _, err := r.store.AddRemoteFilesystem(r.ctx(), storage.RemoteFilesystemAddition{Record: storage.FilesystemRecord{
		ID:                 r.payload('f'),
		Slug:               &slug,
		LiveListing:        true,
		InventoryRetention: storage.RetentionTwo,
		Remote:             &storage.RemoteFilesystemBinding{Protocol: "hdfs", URI: uri, Reader: storage.ReaderServer},
		CreatedAt:          base,
		UpdatedAt:          base,
	}})
	if err != nil {
		r.t.Fatalf("AddRemoteFilesystem(%s) = %v", uri, err)
	}
	return added.ID()
}

// gcsBucket is a new Google Cloud Storage Bucket named name with slug,
// which a test may change before adding it.
func (r *record) gcsBucket(slug, name string) storage.BucketRecord {
	return storage.BucketRecord{
		ID:                 r.payload('b'),
		Slug:               slug,
		Provider:           storage.BucketProviderGCS,
		Namespace:          "gcs",
		Name:               name,
		LiveListing:        true,
		Reader:             storage.ReaderServer,
		InventoryRetention: storage.RetentionTwo,
		CreatedAt:          base,
		UpdatedAt:          base,
	}
}

// s3Bucket is a new Bucket named name with slug at an S3-compatible
// endpoint, which a test may change before adding it.
func (r *record) s3Bucket(slug, name, endpoint string) storage.BucketRecord {
	bucket := r.gcsBucket(slug, name)
	bucket.Provider, bucket.Namespace = storage.BucketProviderS3, endpoint
	bucket.Options = map[string]string{"region": "us-east-1", "endpoint_url": endpoint, "path_style": "true"}
	return bucket
}

// bucketAddition adds bucket, admitting it and any Bucket recorded at its
// identity.
func bucketAddition(bucket storage.BucketRecord) storage.BucketAddition {
	return storage.BucketAddition{
		Record: bucket,
		Repeat: func(storage.Resource) error { return nil },
		Admit:  func() error { return nil },
	}
}

// addBucket adds bucket and returns its ID.
func (r *record) addBucket(bucket storage.BucketRecord) extid.StorageID {
	r.t.Helper()
	resource, _, err := r.store.AddBucket(r.ctx(), bucketAddition(bucket))
	if err != nil {
		r.t.Fatalf("AddBucket(%s) = %v", bucket.Slug, err)
	}
	return resource.ID()
}

// cloudAccount is a new cloud account of provider with slug, which a test
// may change before adding it.
func (r *record) cloudAccount(provider storage.CloudProvider, slug string) storage.CloudAccountRecord {
	return storage.CloudAccountRecord{
		ID:        r.payload('c'),
		Slug:      slug,
		Name:      slug,
		Provider:  provider,
		Tags:      map[string]string{},
		CreatedAt: base,
		UpdatedAt: base,
	}
}

// addCloudAccount stores account as it is.
func (r *record) addCloudAccount(account storage.CloudAccountRecord) {
	r.t.Helper()
	if _, _, err := r.store.AddCloudAccount(r.ctx(), func([]storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error) {
		return account, true, nil
	}); err != nil {
		r.t.Fatalf("AddCloudAccount(%s) = %v", account.Slug, err)
	}
}

// manifest is a manifest digest of n: 64 hexadecimal digits.
func manifest(n int) string {
	return fmt.Sprintf("%064x", n)
}

// commitKey is a commit key of n: 64 hexadecimal digits, no manifest's.
func commitKey(n int) string {
	return fmt.Sprintf("c%063x", n)
}

// pending records a new managed inventory of id, requested at minutes.
func (r *record) pending(id extid.StorageID, minutes int) storage.InventoryRecord {
	r.t.Helper()
	inventory, created, err := r.store.InsertPendingInventory(r.ctx(), storage.PendingInventory{ID: r.payload('i'), StorageID: id, RequestedAt: at(minutes)})
	if err != nil || !created {
		r.t.Fatalf("InsertPendingInventory = (%t, %v)", created, err)
	}
	return inventory
}

// running records a managed inventory of id requested at minutes and
// starts its first attempt then.
func (r *record) running(id extid.StorageID, minutes int) storage.InventoryRecord {
	r.t.Helper()
	inventory := r.pending(id, minutes)
	if started, err := r.store.StartInventoryAttempt(r.ctx(), inventory.ID, 1, at(minutes)); err != nil || !started {
		r.t.Fatalf("StartInventoryAttempt = (%t, %v)", started, err)
	}
	return inventory
}

// settle settles a listing (SettleListing) and reads the inventory back,
// returning whether it settled, what the inventory reads, and the
// settlement's error.
func (r *record) settle(settlement storage.ListingSettlement) (bool, storage.InventoryRecord, error) {
	r.t.Helper()
	settled, _, err := r.store.SettleListing(r.ctx(), settlement, "", noFolders)
	record, readErr := r.store.GetInventoryRecord(r.ctx(), settlement.ID)
	if readErr != nil {
		r.t.Fatalf("GetInventoryRecord = %v", readErr)
	}
	return settled, record, err
}

// external records an external inventory of the whole of id at location
// with manifest n, imported at minutes.
func (r *record) external(id extid.StorageID, location string, n, minutes int) (storage.InventoryRecord, bool) {
	r.t.Helper()
	return r.externalUnder(id, "", location, n, minutes)
}

// externalUnder is external of a listing of prefix, "" for the whole.
func (r *record) externalUnder(id extid.StorageID, prefix, location string, n, minutes int) (storage.InventoryRecord, bool) {
	r.t.Helper()
	inventory, created, err := r.store.InsertExternalInventory(r.ctx(), storage.ExternalInventory{
		ID:          r.payload('i'),
		StorageID:   id,
		Location:    location,
		ImportedAt:  at(minutes),
		ScopePrefix: prefix,
		Snapshot:    []byte("{}"),
		Result: storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         new(int64(3)),
			SizeBytes:         new(int64(30)),
			ListingStartedAt:  new(at(minutes)),
			ListingFinishedAt: at(minutes),
			ManifestSHA256:    manifest(n),
		},
	})
	if err != nil {
		r.t.Fatalf("InsertExternalInventory = %v", err)
	}
	return inventory, created
}

// clientBucket adds a Bucket named slug that its clients read, with the
// retention given.
func (r *record) clientBucket(slug string, retention storage.InventoryRetention) extid.StorageID {
	r.t.Helper()
	bucket := r.gcsBucket(slug, slug)
	bucket.Reader, bucket.InventoryRetention = storage.ReaderClient, retention
	return r.addBucket(bucket)
}

// committed is the row of a listing of manifest n of id that a client commits
// with origin and commit key n at minutes.
func (r *record) committed(id extid.StorageID, origin storage.InventoryOrigin, n, minutes int) storage.ExternalInventory {
	return storage.ExternalInventory{
		ID:         r.payload('i'),
		StorageID:  id,
		ImportedAt: at(minutes),
		Result:     *listingResult(n, minutes),
		Origin:     origin,
		CommitKey:  commitKey(n),
	}
}

// pendingCommit is the commit that row, from committed, is the end of.
func pendingCommit(row storage.ExternalInventory) storage.PendingCommit {
	return storage.PendingCommit{
		ID:             row.ID,
		StorageID:      row.StorageID,
		RequestedAt:    row.ImportedAt,
		Origin:         row.Origin,
		ManifestSHA256: row.Result.ManifestSHA256,
		CommitKey:      row.CommitKey,
		ImportedFrom:   row.ImportedFrom,
		Location:       row.Location,
	}
}

// completing is the settlement that completes the commit of row at the time it
// began, with neither a use nor a refusal of one.
func completing(row storage.ExternalInventory) storage.CommitSettlement {
	return storage.CommitSettlement{ID: row.ID, StorageID: row.StorageID, Status: storage.InventoryCompleted, FinishedAt: row.ImportedAt, Listing: &row}
}

// using is completing of row put in use at minutes.
func using(row storage.ExternalInventory, minutes int) storage.CommitSettlement {
	settlement := completing(row)
	settlement.FinishedAt, settlement.Use = at(minutes), new(useOfRow(row, minutes))
	return settlement
}

// begin records the commit of row, running (InsertCommit).
func (r *record) begin(row storage.ExternalInventory) (storage.InventoryRecord, bool) {
	r.t.Helper()
	inventory, created, err := r.store.InsertCommit(r.ctx(), pendingCommit(row))
	if err != nil {
		r.t.Fatalf("InsertCommit = %v", err)
	}
	return inventory, created
}

// settleCommit settles a commit (SettleCommit), and returns the inventory as it
// reads then and the files deleted.
func (r *record) settleCommit(settlement storage.CommitSettlement) (storage.InventoryRecord, []storage.ListingFiles) {
	r.t.Helper()
	settled, dropped, err := r.store.SettleCommit(r.ctx(), settlement, "")
	if err != nil || !settled {
		r.t.Fatalf("SettleCommit = (%t, %v), want it settled", settled, err)
	}
	return r.readInventory(settlement.ID), dropped
}

// receive records row as a completed received inventory not put in use. The
// inventory that row repeats is returned as it is, with false.
func (r *record) receive(row storage.ExternalInventory) (storage.InventoryRecord, bool) {
	r.t.Helper()
	inventory, created := r.begin(row)
	if !created {
		return inventory, false
	}
	inventory, _ = r.settleCommit(completing(row))
	return inventory, true
}

// receiveInUse is receive of row put in use at minutes by its settlement. It
// also returns the files of those deleted.
func (r *record) receiveInUse(row storage.ExternalInventory, minutes int) (storage.InventoryRecord, []storage.ListingFiles) {
	r.t.Helper()
	r.begin(row)
	inventory, dropped := r.settleCommit(using(row, minutes))
	if !inventory.InUse || inventory.UseError != nil {
		r.t.Fatalf("the inventory committed reads %s, want it in use", format(inventory))
	}
	return inventory, dropped
}

// useOfRow is useOf of the inventory that the commit of row records.
func useOfRow(row storage.ExternalInventory, minutes int) storage.InventoryUse {
	inventory := storage.InventoryRecord{ID: row.ID, StorageID: row.StorageID, Result: &row.Result}
	if row.ScopePrefix != "" {
		inventory.ScopePrefix = &row.ScopePrefix
	}
	if row.Location != "" {
		inventory.Location = &row.Location
	}
	return useOf(row.StorageID, inventory, minutes)
}

// readInventory reads the inventory id.
func (r *record) readInventory(id extid.Payload) storage.InventoryRecord {
	r.t.Helper()
	inventory, err := r.store.GetInventoryRecord(r.ctx(), id)
	if err != nil {
		r.t.Fatalf("GetInventoryRecord = %v", err)
	}
	return inventory
}

// wantInventories fails the test unless the inventories of id are those
// of want, in any order.
func (r *record) wantInventories(when string, id extid.StorageID, want ...extid.Payload) {
	r.t.Helper()
	listed, total, err := r.store.ListInventoryRecords(r.ctx(), storage.InventoryFilter{Storage: &id}, nil, len(want)+10)
	if err != nil || total != int64(len(want)) {
		r.t.Errorf("ListInventoryRecords %s = (%d, %v), want %d", when, total, err, len(want))
	}
	var got []extid.Payload
	for _, inventory := range listed {
		got = append(got, inventory.ID)
	}
	wantSameSet(r.t, "the inventories "+when, got, want, func(id extid.Payload) string { return string(id[:]) })
}

// errRefused is the refusal a test's judge or check returns, which the
// store must return as it is.
var errRefused = errors.New("refused by the test")

// wantIs fails t unless err is target, as errors.Is matches.
func wantIs(t *testing.T, what string, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Errorf("%s = %v, want %v", what, err, target)
	}
}

// wantCode fails t unless err is an *apierr.Error of code.
func wantCode(t *testing.T, what string, err error, code apierr.Code) {
	t.Helper()
	var coded *apierr.Error
	if !errors.As(err, &coded) || coded.Code() != code {
		t.Errorf("%s = %v, want %s", what, err, code)
	}
}

// wantSlugConflict fails t unless err is a *storage.SlugConflictError of
// slug held by owner.
func wantSlugConflict(t *testing.T, what string, err error, slug string, owner extid.ID) {
	t.Helper()
	var conflict *storage.SlugConflictError
	if !errors.As(err, &conflict) {
		t.Errorf("%s = %v, want a slug conflict", what, err)
		return
	}
	if conflict.Slug != slug || conflict.Owner != owner {
		t.Errorf("%s = conflict of %q with %v, want of %q with %v", what, conflict.Slug, conflict.Owner, slug, owner)
	}
}

// timeType is the type of an instant, which same compares by Equal.
var timeType = reflect.TypeFor[time.Time]()

// numberType is the type a test expects a number attribute value as where
// a store may answer it either as one or as a float64.
var numberType = reflect.TypeFor[json.Number]()

// same reports whether got and want are deeply equal as reflect.DeepEqual
// has it, but for what a store may answer either way:
//   - instants are equal when they are the same instant in any location;
//   - a nil slice or map equals an empty one;
//   - a json.Number in want equals a json.Number or a float64 of the same
//     value in got, as a path's number attribute (storage.AttributeValue)
//     may be either; every attribute value is a binary64 number, so the
//     comparison is exact. A want of any other type, a float64 among
//     them, equals only a value of that type, so where an interface names
//     float64 the test expects one.
//
// An instant in an unexported field is compared field by field; no record
// of the contract has one.
func same(got, want any) bool {
	return sameValue(reflect.ValueOf(got), reflect.ValueOf(want))
}

func sameValue(got, want reflect.Value) bool {
	if !got.IsValid() || !want.IsValid() {
		return got.IsValid() == want.IsValid()
	}
	if got.Kind() == reflect.Interface && want.Kind() == reflect.Interface {
		if got.IsNil() || want.IsNil() {
			return got.IsNil() == want.IsNil()
		}
		return sameValue(got.Elem(), want.Elem())
	}
	if want.Type() == numberType && want.CanInterface() && got.CanInterface() {
		return sameNumber(got.Interface(), want.Interface().(json.Number))
	}
	if got.Type() != want.Type() {
		return false
	}
	if got.Type() == timeType && got.CanInterface() {
		return got.Interface().(time.Time).Equal(want.Interface().(time.Time))
	}

	switch got.Kind() {
	case reflect.Pointer:
		if got.IsNil() || want.IsNil() {
			return got.IsNil() == want.IsNil()
		}
		return sameValue(got.Elem(), want.Elem())
	case reflect.Struct:
		for i := range got.NumField() {
			if !sameValue(got.Field(i), want.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Map:
		if got.Len() != want.Len() {
			return false
		}
		for _, key := range got.MapKeys() {
			other := want.MapIndex(key)
			if !other.IsValid() || !sameValue(got.MapIndex(key), other) {
				return false
			}
		}
		return true
	case reflect.Slice, reflect.Array:
		if got.Len() != want.Len() {
			return false
		}
		for i := range got.Len() {
			if !sameValue(got.Index(i), want.Index(i)) {
				return false
			}
		}
		return true
	default:
		return got.Equal(want)
	}
}

// sameNumber reports whether got, a json.Number or a float64, has want's
// value.
func sameNumber(got any, want json.Number) bool {
	wanted, err := want.Float64()
	if err != nil {
		return false
	}
	switch got := got.(type) {
	case json.Number:
		number, err := got.Float64()
		return err == nil && number == wanted
	case float64:
		return got == wanted
	}
	return false
}

// format is value as a test reports it: as JSON, so that what pointers
// point at is shown.
func format(value any) string {
	text, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%#v", value)
	}
	return string(text)
}

// wantSame fails t unless got is the same as want. Where the two read the
// same as JSON, which shows neither Go types nor the bytes of an ID
// apart, it shows them as Go values too.
func wantSame(t *testing.T, what string, got, want any) {
	t.Helper()
	if same(got, want) {
		return
	}
	gotText, wantText := format(got), format(want)
	if gotText == wantText {
		gotText, wantText = fmt.Sprintf("%#v", got), fmt.Sprintf("%#v", want)
	}
	t.Errorf("%s =\n%s\nwant\n%s", what, gotText, wantText)
}

// wantSameSet fails t unless got holds what want holds, in any order:
// both are sorted by key first.
func wantSameSet[T any](t *testing.T, what string, got, want []T, key func(T) string) {
	t.Helper()
	sorted := func(values []T) []T {
		values = slices.Clone(values)
		slices.SortFunc(values, func(left, right T) int { return strings.Compare(key(left), key(right)) })
		return values
	}
	wantSame(t, what, sorted(got), sorted(want))
}

// wantNone fails t unless a read answered nothing and no error.
func wantNone[T any](t *testing.T, what string, got []T, err error) {
	t.Helper()
	if len(got) != 0 || err != nil {
		t.Errorf("%s = (%s, %v), want none", what, format(got), err)
	}
}

// readPages reads the pages of a list, each by read, until one says no
// more follows, and returns their items in order. read is given the page's
// number, keeps the cursor itself, and answers the page's items and
// whether more follow. A list that does not end within limit pages fails
// t.
func readPages[T any](t *testing.T, limit int, read func(page int) ([]T, bool)) []T {
	t.Helper()
	var items []T
	for page := 0; page <= limit; page++ {
		got, more := read(page)
		items = append(items, got...)
		if !more {
			return items
		}
	}
	t.Fatalf("the list did not end within %d pages", limit)
	return nil
}

// wantPage fails t unless a page of a list of want rows read limit at a
// time is whole: it counts every page's rows in total, holds at most limit
// rows, and at least one while more follow. A page may hold fewer than
// limit with more after it: the contract states limit as the most a page
// holds, no more.
func wantPage(t *testing.T, what string, want, limit, rows int, total int64, more bool) {
	t.Helper()
	if total != int64(want) || rows > limit || (more && rows == 0) {
		t.Fatalf("%s by %d: a page has %d rows of total %d, more %t; want 1 to %d of %d while more follow", what, limit, rows, total, more, limit, want)
	}
}

// register registers path in id with input at now, in a write of its own,
// and returns the state the write left.
func (r *record) register(id extid.StorageID, path string, input storage.RegisterPathInput, now time.Time) storage.MetadataState {
	r.t.Helper()
	results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: path, Input: input}}, now)
	if err != nil {
		r.t.Fatalf("register %q = %v", path, err)
	}
	return results[0].State
}

// unregister unregisters path in id, whatever is written on it.
func (r *record) unregister(id extid.StorageID, path string) {
	r.t.Helper()
	if _, err := r.store.UnregisterPath(r.ctx(), storage.NamedStorage{ID: id}, path, true, func(storage.MetadataState) error { return nil }); err != nil {
		r.t.Fatalf("UnregisterPath(%q) = %v", path, err)
	}
}

// observe publishes seen as path's observation in id, replacing any it
// has, through a claim of its registration as it is now.
func (r *record) observe(id extid.StorageID, path string, seen storage.ObservationRecord) {
	r.t.Helper()
	claim, err := r.store.ClaimRegistrationObservation(r.ctx(), id, path, 0, true)
	if err != nil {
		r.t.Fatalf("ClaimRegistrationObservation(%q) = %v", path, err)
	}
	if published, err := r.store.PublishRegistrationObservation(r.ctx(), id, path, claim, seen, true); err != nil || !published {
		r.t.Fatalf("PublishRegistrationObservation(%q) = (%t, %v)", path, published, err)
	}
}

// observation reads path's observation in id, nil for none.
func (r *record) observation(id extid.StorageID, path string) *storage.ObservationRecord {
	r.t.Helper()
	record, err := r.store.GetRegisteredPath(r.ctx(), id.Owner(), path)
	if err != nil {
		r.t.Fatalf("GetRegisteredPath(%q) = %v", path, err)
	}
	return record.Observation
}

// use puts inventory, a completed inventory of id, in use at minutes, as
// useOf prepares it (PutInventoryInUse).
func (r *record) use(id extid.StorageID, inventory storage.InventoryRecord, minutes int) {
	r.t.Helper()
	result, err := r.store.PutInventoryInUse(r.ctx(), useOf(id, inventory, minutes), at(minutes))
	if err != nil || !result.Changed || result.Refusal != nil {
		r.t.Fatalf("PutInventoryInUse = (%s, %v), want it put in use", format(result), err)
	}
}

// useOf prepares putting inventory, a completed inventory of id, in use at
// minutes. Its listing found the top of what it lists, id's root or a
// prefix, as a Bucket's key prefix or a Filesystem's directory, and was
// asked of nothing else. A managed inventory, which has no location, is
// read from the listing's own files at "listing".
func useOf(id extid.StorageID, inventory storage.InventoryRecord, minutes int) storage.InventoryUse {
	run := inventory.Result.ManifestSHA256
	location := "listing"
	if inventory.Location != nil {
		location = *inventory.Location
	}
	top := ""
	if inventory.ScopePrefix != nil {
		top = *inventory.ScopePrefix
	}
	kind := observation.KindPrefix
	if id.Type == extid.Filesystem {
		kind = observation.KindDirectory
	}
	return storage.InventoryUse{
		StorageID:   id,
		InventoryID: inventory.ID,
		Handle: storage.InventoryHandleRecord{
			ScopePrefix:    top,
			Location:       location,
			ManifestSHA256: run,
			PublishedAt:    at(minutes),
			Snapshot:       []byte("{}"),
		},
		Read: storage.PathRead{
			StorageID:      id,
			Path:           top,
			Source:         storage.ObservationSourceInventory,
			InventoryID:    &inventory.ID,
			Run:            run,
			BeganAt:        at(minutes),
			EndedAt:        at(minutes),
			Captured:       map[string]bool{top: true},
			Found:          map[string]storage.ObservationRecord{top: subtree(kind, minutes, 1, 10, nil, 0)},
			KeepUncaptured: true,
		},
	}
}

// observed is a full live observation of kind that began and ended at
// minutes, with no figures, as a symlink, an entry of another kind or an
// absent path has.
func observed(kind observation.Kind, minutes int) storage.ObservationRecord {
	when := at(minutes)
	return storage.ObservationRecord{
		Kind:             kind,
		Coverage:         observation.CoverageFull,
		ObservedFrom:     new(when),
		ObservedAt:       when,
		CurrentThroughAt: storage.ComputeCurrentThrough(when, false),
		Source:           storage.ObservationSourceLive,
	}
}

// unstamped clears ObservedFrom on record so that PathRead.Settle derives its
// observation window from PathRead.BeganAt and PathRead.EndedAt.
func unstamped(record storage.ObservationRecord) storage.ObservationRecord {
	record.ObservedFrom = nil
	record.CurrentThroughAt = time.Time{}
	return record
}

// inWindow sets record's observation window to [from, ended], using a nil
// ObservedFrom when from is negative.
func inWindow(record storage.ObservationRecord, from, ended int) storage.ObservationRecord {
	if from < 0 {
		record.ObservedFrom = nil
	} else {
		record.ObservedFrom = new(at(from))
	}
	record.ObservedAt = at(ended)
	record.CurrentThroughAt = storage.ComputeCurrentThrough(at(ended), record.FromReport)
	return record
}

// subtree is an observation of a folder of kind that ended at minutes:
// count files whose lengths sum to size, taking allocated on disk, nil
// where the storage records none, the newest modified at modified
// minutes.
func subtree(kind observation.Kind, minutes int, count, size int64, allocated *int64, modified int) storage.ObservationRecord {
	record := observed(kind, minutes)
	record.Stats = &storage.StatsRecord{Count: count, Bytes: measure(size, allocated), SizeBytes: &size, AllocatedBytes: allocated, ModifiedAt: new(at(modified))}
	return record
}

// entry is an observation of a file or an object of kind that ended at
// minutes: size bytes long, taking allocated on disk, nil where the
// storage records none, modified at modified minutes.
func entry(kind observation.Kind, minutes int, size int64, allocated *int64, modified int) storage.ObservationRecord {
	record := observed(kind, minutes)
	record.Exact = &storage.ExactRecord{Bytes: measure(size, allocated), SizeBytes: &size, AllocatedBytes: allocated, ModifiedAt: new(at(modified))}
	return record
}

// measure is the Bytes of figures of size and allocated: the space on
// disk where there is one, else the length.
//
// That a store reads Bytes back so, whatever was written in it, is
// current behavior, not stated in the contract; the suite writes it so.
func measure(size int64, allocated *int64) int64 {
	if allocated != nil {
		return *allocated
	}
	return size
}

// state reads path's metadata state in id.
func (r *record) state(id extid.StorageID, path string) storage.MetadataState {
	r.t.Helper()
	state, err := r.store.GetMetadataState(r.ctx(), id.Owner(), path)
	if err != nil {
		r.t.Fatalf("GetMetadataState(%q) = %v", path, err)
	}
	return state
}

// registered reads the registered paths of id among paths, in their order.
func (r *record) registered(id extid.StorageID, paths ...string) []string {
	r.t.Helper()
	var found []string
	for _, path := range paths {
		_, err := r.store.GetRegisteredPath(r.ctx(), id.Owner(), path)
		switch {
		case err == nil:
			found = append(found, path)
		case !errors.Is(err, storage.ErrPathRecordNotFound):
			r.t.Fatalf("GetRegisteredPath(%q) = %v", path, err)
		}
	}
	return found
}

// tags is a tag map of key and value pairs, for a RegisterPathInput.
func tags(pairs ...string) map[string]string {
	if len(pairs)%2 != 0 {
		panic("testrecord: tags takes key and value pairs")
	}
	result := map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		result[pairs[i]] = pairs[i+1]
	}
	return result
}

// tagKey is a tag's path, key and value, by which a test sorts tags.
func tagKey(tag storage.TagRecord) string {
	return tag.Path + "\x00" + tag.Key + "\x00" + tag.Value
}

// invalidAttribute is an attribute value no store can keep: a write that
// carries it fails.
var invalidAttribute = map[string]storage.AttributeValue{"invalid": struct{}{}}
