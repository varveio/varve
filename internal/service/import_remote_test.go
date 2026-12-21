// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestImportRemoteBucketReadsFooters imports a whole Bucket listing from
// an object store: the import reads each part at its end and at its first
// and last keys, pins the manifest and every part, and records the rows
// the parts commit as its files, their size unknown and none counted
// unsized until an analysis sums them, with the coverage a walk would give.
func TestImportRemoteBucketReadsFooters(t *testing.T) {
	ctx := t.Context()
	directory := swathFixture(t, s3Fixture)
	remote := serveSwathFixture(t, directory)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "fixture-bucket", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false)})
	if err != nil {
		t.Fatal(err)
	}
	local, err := importListings{}.ReadListing(ctx, copySwathTestDataset(t, directory), binding)
	if err != nil {
		t.Fatal(err)
	}

	read, err := importListings{}.ReadListing(ctx, "s3://datasets/run/", binding)
	if err != nil {
		t.Fatalf("remote import: %v", err)
	}
	if read.FileCount != local.FileCount || read.SizeBytes != nil || read.LeftOut != (storage.LeftOut{}) {
		t.Errorf("figures = %d files, size %v, left out %+v; want %d files, size unknown, none unsized", read.FileCount, read.SizeBytes, read.LeftOut, local.FileCount)
	}
	if !read.Full || !local.Full || !read.Whole || !read.OfStorage {
		t.Errorf("full %t (local %t), whole %t, of storage %t; want all true", read.Full, local.Full, read.Whole, read.OfStorage)
	}
	if parts := remote.partReads(); parts > 2*4 {
		t.Errorf("part reads = %d, want at most four for each of the 2 parts: its end, twice, and the key pages of its first and last keys", parts)
	}

	var snapshot struct {
		Objects map[string]json.RawMessage `json:"objects"`
	}
	if err := json.Unmarshal(read.Snapshot, &snapshot); err != nil {
		t.Fatal(err)
	}
	pinned := slices.Sorted(func(yield func(string) bool) {
		for name := range snapshot.Objects {
			if !yield(name) {
				return
			}
		}
	})
	if !reflect.DeepEqual(pinned, []string{"data/part-00000.parquet", "data/part-00001.parquet", "manifest.json"}) {
		t.Errorf("pinned files = %q, want the manifest and every part", pinned)
	}
}

// TestRemoteBucketImportSizesWaitForAnAnalysis imports a whole Bucket
// listing from an object store, which counts its objects without summing
// their lengths: its result's size_bytes and unsized_files are null, as
// neither is known yet, until an inventory analysis sums them.
func TestRemoteBucketImportSizesWaitForAnAnalysis(t *testing.T) {
	t.Setenv("AWS_CA_BUNDLE", "")
	serveSwathFixture(t, swathFixture(t, s3Fixture))
	expected := loadFixtureExpectation(t, s3Fixture)
	record := newWiredRecord(t)
	status, created := record.call(t, http.MethodPost, "/api/v1/storage", `{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "fixture-bucket", "region": "us-east-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	bucket := at(created, "storage.id").(string)

	status, imported := record.importing(t, bucket, map[string]any{"location": "s3://datasets/run/"})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	result := at(imported, "inventory.result").(map[string]any)
	if unsized, ok := result["unsized_files"]; result["file_count"] != float64(expected.Rows) || result["size_bytes"] != nil || !ok || unsized != nil {
		t.Errorf("imported result = %v, want %d files, size_bytes and unsized_files null", result, expected.Rows)
	}

	if status, answer := record.call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/analysis", ""); status != http.StatusOK {
		t.Fatalf("analyzeInventory = %d %v", status, answer)
	}
	status, shown := record.call(t, http.MethodGet, "/api/v1/inventories/"+at(imported, "inventory.id").(string), "")
	if status != http.StatusOK {
		t.Fatalf("getInventory = %d %v", status, shown)
	}
	if result := at(shown, "result").(map[string]any); result["file_count"] != float64(expected.Rows) || result["size_bytes"] != float64(expected.Bytes) || result["unsized_files"] != float64(0) {
		t.Errorf("analyzed result = %v, want %d files of %d bytes, none unsized", result, expected.Rows, expected.Bytes)
	}
}

// TestImportRemoteBucketChecksEveryPart refuses a remote whole Bucket
// listing whose last part is not the file its manifest names, though no
// row of the listing is read.
func TestImportRemoteBucketChecksEveryPart(t *testing.T) {
	directory := swathFixture(t, s3Fixture)
	remote := serveSwathFixture(t, directory)
	data, err := os.ReadFile(filepath.Join(directory, "data", "part-00001.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	remote.replace("data/part-00001.parquet", data[:len(data)-1], `"shorter"`)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "fixture-bucket", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false)})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding); !errors.Is(err, storage.ErrNotAListing) {
		t.Errorf("import with a part of another size = %v, want ErrNotAListing", err)
	}
}

// TestColumnMatchesTheSchema checks a part's column against the schema's
// type, as swath's schema check does, logical annotation included.
func TestColumnMatchesTheSchema(t *testing.T) {
	timestamp := seekparquet.Logical{Kind: seekparquet.LogicalTimestamp, AdjustedToUTC: true, Unit: seekparquet.TimeUnitMicros}
	millis := timestamp
	millis.Unit = seekparquet.TimeUnitMillis
	required := seekparquet.RepetitionRequired
	optional := seekparquet.RepetitionOptional
	for name, test := range map[string]struct {
		column *seekparquet.Column
		spec   reader.ColumnSpec
		ok     bool
	}{
		"micro timestamps":         {&seekparquet.Column{Type: seekparquet.KindInt64, Logical: timestamp, Repetition: optional}, reader.ColumnSpec{Type: reader.TypeTimestampMicros}, true},
		"milli timestamps":         {&seekparquet.Column{Type: seekparquet.KindInt64, Logical: millis, Repetition: optional}, reader.ColumnSpec{Type: reader.TypeTimestampMicros}, false},
		"an unannotated int64":     {&seekparquet.Column{Type: seekparquet.KindInt64, Repetition: required}, reader.ColumnSpec{Type: reader.TypeInt64, Required: true}, true},
		"an unannotated uint64":    {&seekparquet.Column{Type: seekparquet.KindInt64, Repetition: required}, reader.ColumnSpec{Type: reader.TypeUint64, Required: true}, false},
		"an optional required one": {&seekparquet.Column{Type: seekparquet.KindInt64, Repetition: optional}, reader.ColumnSpec{Type: reader.TypeInt64, Required: true}, false},
		"binary for a string":      {&seekparquet.Column{Type: seekparquet.KindByteArray, Repetition: required}, reader.ColumnSpec{Type: reader.TypeString}, false},
		"an absent column":         {nil, reader.ColumnSpec{Type: reader.TypeString}, false},
	} {
		if err := columnMatches(test.column, test.spec); (err == nil) != test.ok {
			t.Errorf("%s: %v, want a match %t", name, err, test.ok)
		}
	}
}

// TestIndexLimitOfARecordedListing reports a recorded listing whose key
// indexes need more memory than a read keeps as such, not as unreadable
// or unavailable.
func TestIndexLimitOfARecordedListing(t *testing.T) {
	ctx := context.Background()
	limit := &seekparquet.LimitError{Limit: seekparquet.LimitIndexMemory, Value: 2, Max: 1}

	if err := inventoryRefreshError(ctx, limit); !errors.Is(err, storage.ErrIndexLimit) {
		t.Errorf("refresh error = %v, want it marked ErrIndexLimit", err)
	}

	inventory := extid.Payload{7}
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	err := inventoryListingRefusal(id, storage.InventoryHandleRecord{InventoryID: &inventory}, limit)
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || refusal.Details()["reason"] != "index_too_large" {
		t.Errorf("listing refusal = %v, want INVENTORY_NOT_USABLE with reason index_too_large", err)
	}

	other := &seekparquet.LimitError{Limit: seekparquet.LimitPageBytes, Value: 2, Max: 1}
	if err := inventoryRefreshError(ctx, other); errors.Is(err, storage.ErrIndexLimit) {
		t.Errorf("refresh error of another limit = %v, want it unmarked", err)
	}
}

// TestImportRemoteBucketChecksPartBounds refuses a remote whole Bucket
// listing whose manifest gives a part bounds other than its first and last
// keys, which would route a read of a key past the part that holds it.
func TestImportRemoteBucketChecksPartBounds(t *testing.T) {
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "fixture-bucket", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false)})
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(parts []any){
		"a last key below the part's": func(parts []any) {
			first := parts[0].(map[string]any)
			first["max_key_base64"] = first["min_key_base64"]
		},
		"a first key above the part's": func(parts []any) {
			second := parts[1].(map[string]any)
			second["min_key_base64"] = second["max_key_base64"]
		},
	} {
		directory := copySwathTestDataset(t, swathFixture(t, s3Fixture))
		editManifest(t, directory, func(manifest map[string]any) { edit(manifest["parts"].([]any)) })
		serveSwathFixture(t, directory)

		if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding); !errors.Is(err, storage.ErrNotAListing) {
			t.Errorf("%s: import = %v, want ErrNotAListing", name, err)
		}
	}
}

// slicedListing is the s3 fixture with its first file named by 70 entries
// of 15 rows each, 71 parts in all, more than the parts checked at once;
// edit, when not nil, changes the entries before they are written.
func slicedListing(t *testing.T, edit func([]seekparquet.PartEntry)) string {
	t.Helper()
	directory := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	objects := fixtureObjects(t, directory)
	path := filepath.Join(directory, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := seekparquet.ParseManifest(raw, seekparquet.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	whole := manifest.Parts[0]
	var parts []seekparquet.PartEntry
	for start := int64(0); start < whole.Rows; start += 15 {
		slice := whole
		slice.FirstRow, slice.Rows = start, 15
		slice.MinKey, slice.MaxKey = objects[start].Key, objects[start+14].Key
		parts = append(parts, slice)
	}
	if len(parts) <= partChecks {
		t.Fatalf("%d parts, want more than %d", len(parts), partChecks)
	}
	if edit != nil {
		edit(parts)
	}
	manifest.Parts = append(parts, manifest.Parts[1:]...)
	manifest.Version.DraftRevision = 2 // the first that names a range of a file's rows
	if raw, err = seekparquet.MarshalManifest(manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return directory
}

// TestImportRemoteBucketChecksManyParts imports a remote listing of more
// parts than are checked at once, refuses it when one of them in the
// middle has bounds other than its keys, and stops when it is canceled
// while parts are being read.
func TestImportRemoteBucketChecksManyParts(t *testing.T) {
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "fixture-bucket", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false)})
	if err != nil {
		t.Fatal(err)
	}

	serveSwathFixture(t, slicedListing(t, nil))
	read, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding)
	if err != nil || read.FileCount != 1109 || !read.Full {
		t.Fatalf("import of 71 parts = %d files, full %t, %v; want 1109 files, full", read.FileCount, read.Full, err)
	}

	serveSwathFixture(t, slicedListing(t, func(parts []seekparquet.PartEntry) { parts[40].MaxKey = parts[40].MinKey }))
	if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding); !errors.Is(err, storage.ErrNotAListing) {
		t.Errorf("import with the bounds of part 40 wrong = %v, want ErrNotAListing", err)
	}

	remote := serveSwathFixture(t, slicedListing(t, nil))
	remote.setBlocking(true)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := (importListings{}).ReadListing(ctx, "s3://datasets/run/", binding)
		done <- err
	}()
	<-remote.held
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("import canceled while reading parts = %v, want context.Canceled", err)
	}
}

// fixtureS3PartIndexBytes is the least key index, measured, that the
// check of either part of the s3 fixture keeps.
const fixtureS3PartIndexBytes = 192

// TestImportRemotePartChecksShareTheAllowance imports the s3 fixture from
// an object store within the least index allowance that holds the checks
// of as many parts as run at once, and refuses it one byte below, as a
// listing whose key indexes need more than the import keeps: the part
// checks under way keep the import's allowance together.
func TestImportRemotePartChecksShareTheAllowance(t *testing.T) {
	serveSwathFixture(t, swathFixture(t, s3Fixture))
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "fixture-bucket", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false)})
	if err != nil {
		t.Fatal(err)
	}

	least := int64(partChecks * fixtureS3PartIndexBytes)
	if _, err := (importListings{limits: &listingLimits{importIndex: least}}).ReadListing(t.Context(), "s3://datasets/run/", binding); err != nil {
		t.Errorf("import within %d bytes: %v", least, err)
	}
	if _, err := (importListings{limits: &listingLimits{importIndex: least - 1}}).ReadListing(t.Context(), "s3://datasets/run/", binding); !errors.Is(err, storage.ErrIndexLimit) {
		t.Errorf("import within %d bytes = %v, want ErrIndexLimit", least-1, err)
	}
}

// TestImportRemoteBucketChecksColumnsAcrossParts refuses a remote listing
// whose parts each pass the schema but store a column differently: the
// second part's size column is REQUIRED, the first's OPTIONAL, which a
// read of both refuses (COL-5).
func TestImportRemoteBucketChecksColumnsAcrossParts(t *testing.T) {
	directory := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	path := filepath.Join(directory, "data", "part-00001.parquet")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The end of the footer's schema element of size, in Thrift's compact
	// encoding: repetition OPTIONAL, then the name "size".
	optional := []byte{0x15, 0x02, 0x18, 0x04, 's', 'i', 'z', 'e'}
	if bytes.Count(data, optional) != 1 {
		t.Fatalf("%s holds the schema element of size %d times, want once", path, bytes.Count(data, optional))
	}
	at := bytes.Index(data, optional)
	data[at+1] = 0x00 // REQUIRED
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	serveSwathFixture(t, directory)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "fixture-bucket", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false)})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding); !errors.Is(err, storage.ErrNotAListing) {
		t.Errorf("import of parts storing size differently = %v, want ErrNotAListing", err)
	}
}

// TestImportRemoteFilesystemFolderMeetsTheIndexLimit imports, from an
// object store, a listing of a Filesystem scoped to one folder, whose
// placement walks the listing: past the import's index allowance, that
// walk is the index limit, not a listing Varve cannot read.
func TestImportRemoteFilesystemFolderMeetsTheIndexLimit(t *testing.T) {
	ctx := t.Context()
	record := openV1Record(t)
	root := t.TempDir()
	folder := filepath.Join(root, "lab")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "a"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	disk := record.addFilesystem(t, root)
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(ctx, command.ListOptions{Source: root, Output: dataset, Metadata: filesystemListingTier(), OneFileSystem: true}); err != nil {
		t.Fatal(err)
	}
	editManifest(t, dataset, func(manifest map[string]any) {
		swathExtension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": "lab/"}
	})
	serveSwathFixture(t, dataset)
	binding, err := record.store.InventoryAttachmentBinding(ctx, storageIDOf(t, disk))
	if err != nil {
		t.Fatal(err)
	}
	source, err := bindingInventorySource(binding)
	if err != nil {
		t.Fatal(err)
	}

	// The listing's own dataset keeps one byte of key indexes; its part
	// checks, the import's default.
	opened, release, err := openImportListing(ctx, "s3://datasets/run/", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := readOpenedListing(ctx, opened, source, "", binding.OnThisMachine(), nil, maxLinkedFiles); !errors.Is(err, storage.ErrIndexLimit) {
		t.Errorf("import of the folder = %v, want ErrIndexLimit", err)
	}
}

// TestRemotePartChecksReportTheFirstPart reports, of two parts that fail
// their checks, the first in manifest order, however their reads end.
func TestRemotePartChecksReportTheFirstPart(t *testing.T) {
	directory := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	editManifest(t, directory, func(manifest map[string]any) {
		first := manifest["parts"].([]any)[0].(map[string]any)
		first["max_key_base64"] = first["min_key_base64"]
	})
	remote := serveSwathFixture(t, directory)
	data, err := os.ReadFile(filepath.Join(directory, "data", "part-00001.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	remote.replace("data/part-00001.parquet", data[:len(data)-1], `"shorter"`)

	for range 10 {
		opened, release, err := openImportListing(t.Context(), "s3://datasets/run/", 0)
		if err != nil {
			t.Fatal(err)
		}
		err = opened.checkParts(t.Context())
		release()
		if err == nil || !strings.Contains(err.Error(), "part-00000") {
			t.Fatalf("check of two failing parts = %v, want the failure of part-00000", err)
		}
	}
}
