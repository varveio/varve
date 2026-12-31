// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"encoding/binary"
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
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestImportRemoteBucketReadsFooters imports a whole Bucket listing from
// an object store: the import reads each part at its end and at its first
// and last keys, pins the manifest and every part, and records the rows
// the parts commit as its files, their size unknown and none counted
// unsized until an analysis sums them, with the coverage a walk would give.
func TestImportRemoteBucketReadsFooters(t *testing.T) {
	ctx := t.Context()
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	remote := swathtest.ServeS3(t, directory)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	local, err := importListings{}.readReceived(ctx, folderAt(directory), binding, anyManifest)
	if err != nil {
		t.Fatal(err)
	}

	read, err := importListings{}.ReadListing(ctx, "s3://datasets/run/", binding, anyManifest)
	if err != nil {
		t.Fatalf("remote import: %v", err)
	}
	if read.FileCount != local.FileCount || read.SizeBytes != nil || read.LeftOut != (storage.LeftOut{}) {
		t.Errorf("figures = %d files, size %v, left out %+v; want %d files, size unknown, none unsized", read.FileCount, read.SizeBytes, read.LeftOut, local.FileCount)
	}
	if !read.Full || !local.Full || !read.Whole || !read.OfStorage {
		t.Errorf("full %t (local %t), whole %t, of storage %t; want all true", read.Full, local.Full, read.Whole, read.OfStorage)
	}
	if parts := remote.PartReads(); parts > 2*4 {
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

// TestImportRemoteBucketChecksEveryPart refuses a remote whole Bucket
// listing whose last part is not the file its manifest names, though no
// row of the listing is read.
func TestImportRemoteBucketChecksEveryPart(t *testing.T) {
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	remote := swathtest.ServeS3(t, directory)
	data, err := os.ReadFile(filepath.Join(directory, "data", "part-00001.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	remote.Replace("data/part-00001.parquet", data[:len(data)-1], `"shorter"`)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}

	_, err = importListings{}.ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest)
	wantPartRefused(t, err, "part_mismatch", "data/part-00001.parquet")
}

// editFooters replaces each old text of oldnew, pairs as strings.NewReplacer
// takes them, in the footer of every part of the listing at directory, and
// states the parts' new sizes in its manifest. Several parts can be ranges of
// one file.
func editFooters(t *testing.T, directory string, oldnew ...string) {
	t.Helper()
	sizes := map[string]int{}
	swathtest.EditManifest(t, directory, func(manifest map[string]any) {
		for _, entry := range manifest["parts"].([]any) {
			part := entry.(map[string]any)
			delete(part, "sha256")
			path := filepath.Join(directory, part["path"].(string))
			if size, edited := sizes[path]; edited {
				part["bytes"] = size
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// A Parquet file ends in its footer, the footer's length and PAR1.
			end := len(data) - 8
			start := end - int(binary.LittleEndian.Uint32(data[end:]))
			footer := string(data[start:end])
			for i := 0; i < len(oldnew); i += 2 {
				if !strings.Contains(footer, oldnew[i]) {
					t.Fatalf("the footer of %s has no %q", path, oldnew[i])
				}
			}
			footer = strings.NewReplacer(oldnew...).Replace(footer)

			data = append(data[:start], footer...)
			data = binary.LittleEndian.AppendUint32(data, uint32(len(footer)))
			data = append(data, "PAR1"...)
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			sizes[path] = len(data)
			part["bytes"] = len(data)
		}
	})
}

// repeatKeys makes the listing at directory one whose manifest and parts all
// declare that its keys may repeat.
func repeatKeys(t *testing.T, directory string) {
	t.Helper()
	editFooters(t, directory, "seekparquet.key_unique\x18\x04true", "seekparquet.key_unique\x18\x05false")
	swathtest.EditManifest(t, directory, func(manifest map[string]any) { manifest["key"].(map[string]any)["unique"] = false })
}

// The bytes of the s3 fixture's footers that say how a column is stored, in
// Thrift's compact encoding: a schema element's repetition and name, then its
// converted and logical types. A group is an element more, which the list's
// header counts, and a step more in the column's path.
const (
	sizeElement     = "\x15\x02\x18\x04size%$L\xac\x13@\x11\x00\x00\x00"
	modifiedElement = "\x15\x02\x18\rlast_modified%\x14L\x8c\x11\x1c,\x00\x00\x00\x00\x00"
	etagElement     = "\x15\x0c%\x02\x18\x04etag%\x00L\x1c\x00\x00\x00"
)

// TestImportRemoteBucketChecksColumns imports remote whole Bucket listings
// whose parts all store a column in the same other way, which no read of
// their keys shows.
func TestImportRemoteBucketChecksColumns(t *testing.T) {
	for _, test := range []struct {
		name   string
		footer []string
		want   error
	}{
		{"a missing column", []string{"\x18\x04etag", "\x18\x04gate"}, storage.ErrNotAListing},
		{"a string for an integer", []string{"\x18\x04etag", "\x18\x04size", "\x18\x04size", "\x18\x04etag"}, storage.ErrNotAListing},
		{"milliseconds for microseconds", []string{modifiedElement, "\x15\x02\x18\rlast_modified%\x12L\x8c\x11\x1c\x1c\x00\x00\x00\x00\x00"}, storage.ErrNotAListing},
		{"an unsigned integer for a signed one", []string{sizeElement, "\x15\x02\x18\x04size%\x1cL\xac\x13@\x12\x00\x00\x00"}, storage.ErrNotAListing},
		{"an integer with no annotation", []string{sizeElement, "\x15\x02\x18\x04size\x00"}, nil},
		{"binary for a string", []string{etagElement, "\x15\x0c%\x02\x18\x04etag\x00"}, storage.ErrNotAListing},
		{"a repeated column", []string{etagElement, "\x15\x0c%\x04\x18\x04etag%\x00L\x1c\x00\x00\x00"}, storage.ErrNotAListing},
		{"a column inside a group", []string{"\x19\xacH", "\x19\xbcH", etagElement, "5\x02\x18\x04etag\x15\x02\x00" + etagElement, "\x19\x18\x04etag", "\x19\x28\x04etag\x04etag"}, storage.ErrNotAListing},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
			editFooters(t, directory, test.footer...)
			swathtest.ServeS3(t, directory)

			if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", s3FixtureBinding(t), anyManifest); !errors.Is(err, test.want) {
				t.Errorf("import = %v, want %v", err, test.want)
			}
		})
	}
}

// TestImportRemoteBucketChecksRequiredColumns imports the s3 fixture as a
// listing of a Vercel Blob store, whose schema requires a size and a
// modification time and has none of the fixture's six columns after etag: it
// is refused while those two are optional, and taken with the six once they
// are required.
func TestImportRemoteBucketChecksRequiredColumns(t *testing.T) {
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: "vercel_blob", Namespace: "vercel_blob", Name: "store_a1B2"})
	if err != nil {
		t.Fatal(err)
	}
	directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	editFooters(t, directory, "\x18\x13swath/s3-objects/v1", "\x18\x17swath/vercel-objects/v1")
	swathtest.EditManifest(t, directory, func(manifest map[string]any) {
		manifest["schema_id"] = "swath/vercel-objects/v1"
		swathtest.Extension(manifest)["source"] = map[string]any{"kind": "vercel", "uri": "vercel://store_a1B2", "container": "store_a1B2"}
	})

	swathtest.ServeS3(t, directory)
	if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest); !errors.Is(err, storage.ErrNotAListing) {
		t.Errorf("import with optional columns = %v, want ErrNotAListing", err)
	}

	editFooters(t, directory, "\x15\x02\x18\x04size", "\x15\x00\x18\x04size", "\x15\x02\x18\rlast_modified", "\x15\x00\x18\rlast_modified")
	swathtest.ServeS3(t, directory)
	read, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest)
	if err != nil || read.FileCount != 1109 {
		t.Errorf("import with required and extra columns = %d files, %v; want 1109 files", read.FileCount, err)
	}
}

// TestImportRemoteFilesystemChecksUnsignedColumns imports a remote listing of
// a Filesystem, and refuses it once the inodes, unsigned, are stored as
// integers with no annotation, which are signed.
func TestImportRemoteFilesystemChecksUnsignedColumns(t *testing.T) {
	root := t.TempDir()
	binding, err := storage.NewFilesystemRefreshBinding(storage.FormatFilesystemLocator(root))
	if err != nil {
		t.Fatal(err)
	}
	directory := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	swathtest.ServeS3(t, directory)
	if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest); err != nil {
		t.Fatal(err)
	}

	editFooters(t, directory, "\x18\x05inode%\x1cL\xac\x13@\x12\x00\x00\x00", "\x18\x05inode\x00")
	swathtest.ServeS3(t, directory)
	if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest); !errors.Is(err, storage.ErrNotAListing) {
		t.Errorf("import = %v, want ErrNotAListing", err)
	}
}

// TestImportRemoteBucketChecksTheKeyFirst imports remote listings of current
// objects with a part that cannot be read. One whose keys may repeat is
// refused for that before any request for a part.
func TestImportRemoteBucketChecksTheKeyFirst(t *testing.T) {
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	const first, last = "part-00000.parquet", "part-00001.parquet"
	whole := func(t *testing.T) string { return swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)) }
	for _, test := range []struct {
		name    string
		listing func(*testing.T) string
		part    string
		status  int
		index   int64

		// unique is the answer when the listing declares its keys unique.
		unique error
	}{
		{"every part read", whole, last, 0, 0, nil},
		{"the first part unavailable", whole, first, http.StatusServiceUnavailable, 0, storage.ErrListingUnreachable},
		{"the last part unavailable", whole, last, http.StatusServiceUnavailable, 0, storage.ErrListingUnreachable},
		{"a part missing", whole, last, http.StatusNotFound, 0, &storage.ListingRefusal{Reason: "part_missing", Part: "data/part-00001.parquet"}},
		{"a part denied", whole, last, http.StatusForbidden, 0, &storage.ListingRefusal{Reason: "location_unreadable"}},
		// Measured: the check of the first range of the fixture's rows keeps
		// 192 bytes of key index, and of each later one 201.
		{"later parts past the index limit", func(t *testing.T) string { return slicedListing(t, nil) }, last, 0, partChecks * 195, storage.ErrIndexLimit},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := test.listing(t)
			read := func() (*swathtest.FakeS3, error) {
				remote := swathtest.ServeS3(t, directory)
				remote.FailPart(test.part, test.status)
				_, err := (importListings{limits: &settings{importIndex: test.index}}).ReadListing(t.Context(), "s3://datasets/run/", s3FixtureBinding(t), anyManifest)
				return remote, err
			}
			if _, err := read(); !reflect.DeepEqual(err, test.unique) {
				t.Errorf("import with unique keys = %v, want %v", err, test.unique)
			}

			repeatKeys(t, directory)
			remote, err := read()
			if !errors.Is(err, storage.ErrNotAListing) {
				t.Errorf("import = %v, want ErrNotAListing", err)
			}
			if requests := remote.RequestCount(); requests != 1 {
				t.Errorf("requests = %d (%d for a part), want 1, for the manifest", requests, remote.PartReads())
			}
		})
	}
}

// TestImportRemoteBucketChecksTheManifestsKey refuses, from the manifest
// alone, a remote listing whose manifest names another key column, and one of
// no parts whose keys may repeat.
func TestImportRemoteBucketChecksTheManifestsKey(t *testing.T) {
	for name, edit := range map[string]func(manifest map[string]any){
		"another column": func(manifest map[string]any) {
			manifest["key"] = map[string]any{"column": "etag", "unique": true}
		},
		"repeated keys and no parts": func(manifest map[string]any) {
			manifest["key"] = map[string]any{"column": "key", "unique": false}
			manifest["parts"] = []any{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
			swathtest.EditManifest(t, directory, edit)
			remote := swathtest.ServeS3(t, directory)

			if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", s3FixtureBinding(t), anyManifest); !errors.Is(err, storage.ErrNotAListing) {
				t.Errorf("import = %v, want ErrNotAListing", err)
			}
			if requests := remote.RequestCount(); requests != 1 {
				t.Errorf("requests = %d (%d for a part), want 1, for the manifest", requests, remote.PartReads())
			}
		})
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
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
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
		directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
		swathtest.EditManifest(t, directory, func(manifest map[string]any) { edit(manifest["parts"].([]any)) })
		swathtest.ServeS3(t, directory)

		if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest); !errors.Is(err, storage.ErrNotAListing) {
			t.Errorf("%s: import = %v, want ErrNotAListing", name, err)
		}
	}
}

// slicedListing is the s3 fixture with its first file named by 70 entries
// of 15 rows each, 71 parts in all, more than the parts checked at once;
// edit, when not nil, changes the entries before they are written.
func slicedListing(t *testing.T, edit func([]seekparquet.PartEntry)) string {
	t.Helper()
	directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	objects := swathtest.Objects(t, directory)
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
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}

	swathtest.ServeS3(t, slicedListing(t, nil))
	read, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest)
	if err != nil || read.FileCount != 1109 || !read.Full {
		t.Fatalf("import of 71 parts = %d files, full %t, %v; want 1109 files, full", read.FileCount, read.Full, err)
	}

	swathtest.ServeS3(t, slicedListing(t, func(parts []seekparquet.PartEntry) { parts[40].MaxKey = parts[40].MinKey }))
	if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest); !errors.Is(err, storage.ErrNotAListing) {
		t.Errorf("import with the bounds of part 40 wrong = %v, want ErrNotAListing", err)
	}

	remote := swathtest.ServeS3(t, slicedListing(t, nil))
	remote.SetBlocking(true)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := (importListings{}).ReadListing(ctx, "s3://datasets/run/", binding, anyManifest)
		done <- err
	}()
	<-remote.Held()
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
	swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}

	least := int64(partChecks * fixtureS3PartIndexBytes)
	if _, err := (importListings{limits: &settings{importIndex: least}}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest); err != nil {
		t.Errorf("import within %d bytes: %v", least, err)
	}
	if _, err := (importListings{limits: &settings{importIndex: least - 1}}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest); !errors.Is(err, storage.ErrIndexLimit) {
		t.Errorf("import within %d bytes = %v, want ErrIndexLimit", least-1, err)
	}
}

// TestImportRemoteBucketChecksColumnsAcrossParts refuses a remote listing
// whose parts each pass the schema but store a column differently: the
// second part's size column is REQUIRED, the first's OPTIONAL, which a
// read of both refuses (COL-5).
func TestImportRemoteBucketChecksColumnsAcrossParts(t *testing.T) {
	directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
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
	swathtest.ServeS3(t, directory)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := (importListings{}).ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest); !errors.Is(err, storage.ErrNotAListing) {
		t.Errorf("import of parts storing size differently = %v, want ErrNotAListing", err)
	}
}

// TestImportRemoteFilesystemFolderMeetsTheIndexLimit imports, from an
// object store, a listing of a Filesystem scoped to one folder, whose
// placement walks the listing: past the import's index allowance, that
// walk is the index limit, not a listing Varve cannot read.
func TestImportRemoteFilesystemFolderMeetsTheIndexLimit(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	folder := filepath.Join(root, "lab")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "a"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(ctx, command.ListOptions{Source: root, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true}); err != nil {
		t.Fatal(err)
	}
	swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
		swathtest.Extension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": "lab/"}
	})
	swathtest.ServeS3(t, dataset)
	binding, err := storage.NewFilesystemRefreshBinding(storage.FormatFilesystemLocator(root))
	if err != nil {
		t.Fatal(err)
	}
	source, err := bindingInventorySource(binding)
	if err != nil {
		t.Fatal(err)
	}

	// The listing's own dataset keeps one byte of key indexes; its part
	// checks, the import's default.
	opened, release, err := openImportListing(ctx, "s3://datasets/run/", seekparquet.Limits{IndexMemory: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := readOpenedListing(ctx, opened, source, "", binding.OnThisMachine(), nil, maxLinkedFiles); !errors.Is(err, storage.ErrIndexLimit) {
		t.Errorf("import of the folder = %v, want ErrIndexLimit", err)
	}
}

// TestRemotePartChecksReportTheFirstFault reports, of two parts that fail
// their checks, the one the contract's checks meet first, however their
// reads end: a part that is not the file named before one whose rows are at
// fault, and else the first in manifest order.
func TestRemotePartChecksReportTheFirstFault(t *testing.T) {
	const first, second = "data/part-00000.parquet", "data/part-00001.parquet"
	shorten := func(t *testing.T, remote *swathtest.FakeS3, directory, name string) {
		data, err := os.ReadFile(filepath.Join(directory, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		remote.Replace(name, data[:len(data)-1], `"shorter"`)
	}
	for _, test := range []struct {
		name   string
		bounds bool // The first part's last key is not its manifest entry's.
		short  []string
		part   string
	}{
		{"two of another size", false, []string{first, second}, first},
		{"rows at fault before another size", true, []string{second}, second},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
			if test.bounds {
				swathtest.EditManifest(t, directory, func(manifest map[string]any) {
					part := manifest["parts"].([]any)[0].(map[string]any)
					part["max_key_base64"] = part["min_key_base64"]
				})
			}
			remote := swathtest.ServeS3(t, directory)
			for _, name := range test.short {
				shorten(t, remote, directory, name)
			}

			for range 10 {
				_, err := importListings{}.ReadListing(t.Context(), "s3://datasets/run/", s3FixtureBinding(t), anyManifest)
				wantPartRefused(t, err, "part_mismatch", test.part)
			}
		})
	}
}

// TestImportRemotePartFailures imports listings whose part cannot be read
// from an object store as the manifest names it.
func TestImportRemotePartFailures(t *testing.T) {
	const part = "data/part-00001.parquet"
	t.Run("missing", func(t *testing.T) {
		directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
		if err := os.Remove(filepath.Join(directory, filepath.FromSlash(part))); err != nil {
			t.Fatal(err)
		}
		swathtest.ServeS3(t, directory)
		_, err := importListings{}.ReadListing(t.Context(), "s3://datasets/run/", s3FixtureBinding(t), anyManifest)
		wantPartRefused(t, err, "part_missing", part)
	})
	t.Run("denied", func(t *testing.T) {
		swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects)).DenyAll("<Error><Code>AccessDenied</Code></Error>", true)
		_, err := importListings{}.ReadListing(t.Context(), "s3://datasets/run/", s3FixtureBinding(t), anyManifest)
		wantPartRefused(t, err, "location_unreadable", "")
	})
	t.Run("not answered now", func(t *testing.T) {
		t.Setenv("AWS_MAX_ATTEMPTS", "1")
		swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects)).FailAll(http.StatusInternalServerError, "<Error><Code>InternalError</Code></Error>", true)
		_, err := importListings{}.ReadListing(t.Context(), "s3://datasets/run/", s3FixtureBinding(t), anyManifest)
		if !errors.Is(err, storage.ErrListingUnreachable) {
			t.Errorf("ReadListing = %v, want ErrListingUnreachable", err)
		}
	})
	t.Run("replaced while it is read", func(t *testing.T) {
		directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
		swathtest.KeepParts(t, directory, 1)
		remote := swathtest.ServeS3(t, directory)
		remote.SetBlocking(true)
		binding := s3FixtureBinding(t)
		done := make(chan error, 1)
		go func() {
			_, err := importListings{}.ReadListing(t.Context(), "s3://datasets/run/", binding, anyManifest)
			done <- err
		}()
		// The read held answers with the version there before, which pins it.
		<-remote.Held()
		remote.Replace("data/part-00000.parquet", nil, `"replaced"`)
		remote.Release()
		wantPartRefused(t, <-done, "part_mismatch", "data/part-00000.parquet")
	})
}

// s3FixtureBinding is the Bucket the s3 fixture lists.
func s3FixtureBinding(t *testing.T) storage.RefreshBinding {
	t.Helper()
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	return binding
}

// wantPartRefused requires err to refuse a listing for reason, at part.
func wantPartRefused(t *testing.T, err error, reason storage.InvalidInventoryReason, part string) {
	t.Helper()
	refused, ok := errors.AsType[*storage.ListingRefusal](err)
	if want := (storage.ListingRefusal{Reason: reason, Part: part}); !ok || *refused != want {
		t.Errorf("import = %v (%+v), want %+v", err, refused, want)
	}
}

// anyManifest is a check that takes every manifest, for a test of what the
// parts and their rows show.
func anyManifest(storage.ImportedListing) error { return nil }
