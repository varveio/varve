// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// faultyListing is a listing of the bucket fixture-bucket in a folder, of
// two parts, as the faults of a test leave it.
type faultyListing struct {
	directory string

	// digest is the one the request gives, empty for none.
	digest string

	// index is the most memory the import keeps for key indexes, 0 for the
	// default.
	index int64
}

// extension edits the listing's extensions.swath.
func (listing *faultyListing) extension(t *testing.T, edit func(map[string]any)) {
	t.Helper()
	swathtest.EditManifest(t, listing.directory, func(manifest map[string]any) { edit(swathtest.Extension(manifest)) })
}

// listingFault is one way a listing is refused: the number of the check that
// refuses it in *Check the listing*
// (api/v1/spec/api/commitInventory-checks.md), and the refusal's details.
type listingFault struct {
	check  int
	name   string
	fault  func(t *testing.T, listing *faultyListing)
	reason string

	// more are the details beside the storage, the location and the reason.
	more map[string]any
}

// listingFaults has a fault for each check, in the order an import of a
// folder meets them.
var listingFaults = []listingFault{
	{2, "no manifest", func(t *testing.T, listing *faultyListing) {
		if err := os.Remove(filepath.Join(listing.directory, "manifest.json")); err != nil {
			t.Fatal(err)
		}
	}, "not_a_listing", nil},
	{2, "a manifest over 16 MiB", func(t *testing.T, listing *faultyListing) {
		path := filepath.Join(listing.directory, "manifest.json")
		manifest, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		padding := bytes.Repeat([]byte(" "), 16_777_217-len(manifest))
		if err := os.WriteFile(path, append(manifest, padding...), 0o600); err != nil {
			t.Fatal(err)
		}
	}, "not_a_listing", nil},
	{3, "a manifest that is a link", func(t *testing.T, listing *faultyListing) {
		linkAside(t, listing.directory, "manifest.json")
	}, "not_a_regular_file", nil},
	{4, "another digest", func(_ *testing.T, listing *faultyListing) {
		listing.digest = "sha256:" + strings.Repeat("0", 64)
	}, "digest_mismatch", nil},
	{5, "began after it ended", func(t *testing.T, listing *faultyListing) {
		listing.extension(t, func(extension map[string]any) {
			coverage := extension["coverage"].(map[string]any)
			coverage["listing_started_at"] = "2026-01-01T00:05:01Z"
			coverage["listing_finished_at"] = "2026-01-01T00:00:00Z"
		})
	}, "not_a_listing", nil},
	{6, "a listing of versions", func(t *testing.T, listing *faultyListing) {
		swathtest.EditManifest(t, listing.directory, func(manifest map[string]any) {
			manifest["schema_id"] = "swath/s3-versions/v1"
			manifest["key"].(map[string]any)["unique"] = false
		})
	}, "versions_unsupported", nil},
	{7, "over 64 GiB", func(t *testing.T, listing *faultyListing) {
		stateListingBytes(t, listing.directory, 68_719_476_737)
	}, "too_large", map[string]any{"limit_bytes": 68_719_476_736.0}},
	{8, "another bucket", func(t *testing.T, listing *faultyListing) {
		swathtest.SetSourceBucket(t, listing.directory, "other-bucket")
	}, "other_storage", nil},
	{9, "a prefix with no final slash", func(t *testing.T, listing *faultyListing) {
		listing.extension(t, func(extension map[string]any) {
			extension["scope"] = map[string]any{"kind": "prefix", "prefix": "a"}
		})
	}, "scoped", nil},
	{10, "published in the future", func(t *testing.T, listing *faultyListing) {
		listing.extension(t, func(extension map[string]any) { extension["published_at"] = "2099-01-01T00:00:00Z" })
	}, "ends_in_future", nil},
	{11, "a part that is missing", func(t *testing.T, listing *faultyListing) {
		if err := os.Remove(filepath.Join(listing.directory, "data", "part-00001.parquet")); err != nil {
			t.Fatal(err)
		}
	}, "part_missing", map[string]any{"part": "data/part-00001.parquet"}},
	{12, "a part that is a link", func(t *testing.T, listing *faultyListing) {
		linkAside(t, listing.directory, filepath.Join("data", "part-00001.parquet"))
	}, "not_a_regular_file", map[string]any{"part": "data/part-00001.parquet"}},
	{13, "a part of another size", func(t *testing.T, listing *faultyListing) {
		if err := os.Truncate(filepath.Join(listing.directory, "data", "part-00001.parquet"), 1); err != nil {
			t.Fatal(err)
		}
	}, "part_mismatch", map[string]any{"part": "data/part-00001.parquet"}},
	// Every footer of a listing in a folder is read before any key index.
	{15, "a part that is no Parquet file", func(t *testing.T, listing *faultyListing) {
		path := filepath.Join(listing.directory, "data", "part-00000.parquet")
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		content := make([]byte, info.Size())
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		swathtest.EditManifest(t, listing.directory, func(manifest map[string]any) {
			manifest["parts"].([]any)[0].(map[string]any)["sha256"] = hex.EncodeToString(sum[:])
		})
	}, "not_a_listing", nil},
	{14, "key indexes past the memory", func(_ *testing.T, listing *faultyListing) {
		listing.index = 1
	}, "index_too_large", nil},
	{15, "a part with another first key", func(t *testing.T, listing *faultyListing) {
		swathtest.EditManifest(t, listing.directory, func(manifest map[string]any) {
			second := manifest["parts"].([]any)[1].(map[string]any)
			second["min_key_base64"] = second["max_key_base64"]
		})
	}, "not_a_listing", nil},
}

// linkAside renames name in directory and puts a link to it at name.
func linkAside(t *testing.T, directory, name string) {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.Rename(path, path+".real"); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, filepath.Base(path)+".real", path)
}

// stateListingBytes makes the manifest give its first part the size with which
// the listing holds total bytes, its manifest and its parts together.
func stateListingBytes(t *testing.T, directory string, total int64) {
	t.Helper()
	var second int64
	state := func(size int64) {
		swathtest.EditManifest(t, directory, func(manifest map[string]any) {
			parts := manifest["parts"].([]any)
			parts[0].(map[string]any)["bytes"] = size
			second = int64(parts[1].(map[string]any)["bytes"].(float64))
		})
	}
	// The size has as many digits before as after, so that the manifest keeps
	// its length.
	state(total)
	manifest, err := os.Stat(filepath.Join(directory, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	state(total - manifest.Size() - second)
}

// wantFaultRefused imports a listing with faults, made in the order given,
// and requires the refusal want gives.
func wantFaultRefused(t *testing.T, want listingFault, faults ...listingFault) {
	t.Helper()
	record := openV1Record(t)
	bucket := record.SwathTestBucket(t, "fixture-bucket")
	listing := &faultyListing{directory: swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))}
	for _, made := range faults {
		made.fault(t, listing)
	}

	record.limits.datasets.IndexMemory = listing.index
	request := swathtest.Import{Location: listing.directory, Use: new(false)}
	if listing.digest != "" {
		request.ManifestDigest = &listing.digest
	}
	_, err := record.ImportListing(t.Context(), bucket.ID, request)
	refused := requireRefusal(t, err, apierr.CodeInvalidInventory)
	details := map[string]any{"storage_id": bucket.ID, "location": nil, "reason": want.reason}
	maps.Copy(details, want.more)
	if !reflect.DeepEqual(refused.Details(), details) {
		t.Errorf("refused by %v (%s), want %v by check %d", refused.Details(), refused.Message(), details, want.check)
	}
}

func TestImportGivesTheReasonOfEachCheck(t *testing.T) {
	for _, fault := range listingFaults {
		t.Run(fault.name, func(t *testing.T) { wantFaultRefused(t, fault, fault) })
	}
}

// TestImportRefusesForTheEarlierCheck imports listings wrong in two ways,
// each pair of the faults.
func TestImportRefusesForTheEarlierCheck(t *testing.T) {
	for i, earlier := range listingFaults {
		for _, later := range listingFaults[i+1:] {
			t.Run(earlier.name+" and "+later.name, func(t *testing.T) { wantFaultRefused(t, earlier, later, earlier) })
		}
	}
}

// TestImportGivesTheFaultItMeetsFirst imports a listing whose key indexes are
// all past the memory and one of whose parts has no footer: a folder has
// every footer read before any index, and an object store each part's own.
func TestImportGivesTheFaultItMeetsFirst(t *testing.T) {
	for _, test := range []struct {
		name   string
		part   string
		remote bool
		want   error
	}{
		{"folder, first part", "part-00000.parquet", false, storage.ErrNotAListing},
		{"folder, second part", "part-00001.parquet", false, storage.ErrNotAListing},
		{"object store, first part", "part-00000.parquet", true, storage.ErrNotAListing},
		{"object store, second part", "part-00001.parquet", true, storage.ErrIndexLimit},
	} {
		t.Run(test.name, func(t *testing.T) {
			location := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
			path := filepath.Join(location, "data", test.part)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, make([]byte, info.Size()), 0o600); err != nil {
				t.Fatal(err)
			}
			if test.remote {
				swathtest.ServeS3(t, location)
				location = "s3://datasets/run/"
			}

			reader := importListings{limits: &settings{importIndex: 1}}
			if _, err := reader.ReadListing(t.Context(), location, s3FixtureBinding(t), anyManifest); !errors.Is(err, test.want) {
				t.Errorf("import = %v, want %v", err, test.want)
			}
		})
	}
}

// TestImportRefusesTheEarlierPart imports a listing whose first part is of
// another size and whose second is missing: each part has all its checks
// before the next, in the order the manifest names them.
func TestImportRefusesTheEarlierPart(t *testing.T) {
	first := listingFault{13, "", func(t *testing.T, listing *faultyListing) {
		if err := os.Truncate(filepath.Join(listing.directory, "data", "part-00000.parquet"), 1); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(listing.directory, "data", "part-00001.parquet")); err != nil {
			t.Fatal(err)
		}
	}, "part_mismatch", map[string]any{"part": "data/part-00000.parquet"}}
	wantFaultRefused(t, first, first)
}

// TestImportTakesAListingOf64GiB passes the byte limit with a listing of
// exactly it, and is refused for the part whose stated size is not its own.
func TestImportTakesAListingOf64GiB(t *testing.T) {
	exact := listingFault{13, "", func(t *testing.T, listing *faultyListing) {
		stateListingBytes(t, listing.directory, 68_719_476_736)
	}, "part_mismatch", map[string]any{"part": "data/part-00000.parquet"}}
	wantFaultRefused(t, exact, exact)
}

// TestImportFollowsNoLinkToAPart imports a listing whose folder of parts is
// a link to that same folder under another name.
func TestImportFollowsNoLinkToAPart(t *testing.T) {
	linked := listingFault{12, "", func(t *testing.T, listing *faultyListing) {
		path := filepath.Join(listing.directory, "data")
		if err := os.Rename(path, path+".real"); err != nil {
			t.Fatal(err)
		}
		testtemp.DirectoryLink(t, "data.real", path)
	}, "not_a_regular_file", map[string]any{"part": "data/part-00000.parquet"}}
	wantFaultRefused(t, linked, linked)
}

// TestImportOfAnotherStorageReadsNoPart imports a listing of another bucket
// from an object store, which each read of a part would bill.
func TestImportOfAnotherStorageReadsNoPart(t *testing.T) {
	record := openV1Record(t)
	bucket := record.SwathTestBucket(t, "other-bucket")
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))

	_, err := record.ImportListing(t.Context(), bucket.ID, swathtest.Import{Location: "s3://datasets/run/", Use: new(false)})
	refused := requireRefusal(t, err, apierr.CodeInvalidInventory)
	if refused.Details()["reason"] != "other_storage" || remote.PartReads() != 0 {
		t.Errorf("refused by %v after %d reads of a part, want other_storage after none", refused.Details(), remote.PartReads())
	}
}

// TestImportOfAPlaceThatCannotBeRead imports from an object store that
// refuses the credentials and from one that cannot be reached. The digest
// given is another too, which is checked later.
func TestImportOfAPlaceThatCannotBeRead(t *testing.T) {
	record := openV1Record(t)
	bucket := record.SwathTestBucket(t, "fixture-bucket")
	for name, fail := range map[string]func(*swathtest.FakeS3){
		"denied":      func(store *swathtest.FakeS3) { store.DenyAll("<Error><Code>AccessDenied</Code></Error>", false) },
		"unreachable": (*swathtest.FakeS3).DropAll,
	} {
		t.Run(name, func(t *testing.T) {
			fail(swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects)))
			digest := "sha256:" + strings.Repeat("0", 64)
			_, err := record.ImportListing(t.Context(), bucket.ID, swathtest.Import{Location: "s3://datasets/run/", ManifestDigest: &digest})
			refused := requireRefusal(t, err, apierr.CodeInvalidInventory)
			if refused.Details()["reason"] != "location_unreadable" || refused.Message() != "the listing at s3://datasets/run/ cannot be read" {
				t.Errorf("refused by %v: %q, want location_unreadable", refused.Details(), refused.Message())
			}
		})
	}
}

// TestImportOfAFolderTheSystemCannotRead fails the open of a manifest with
// an error of the system, which says nothing of the listing.
func TestImportOfAFolderTheSystemCannotRead(t *testing.T) {
	folder, err := OpenImportFolder(t.Context(), swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)))
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()

	for _, failure := range []syscall.Errno{syscall.EACCES, syscall.EIO, syscall.EMFILE} {
		_, err := folder.readManifest(&failingOpen{Context: t.Context(), failure: failure}, 1<<20)
		refused, ok := errors.AsType[*storage.ListingRefusal](unopenedPlace(t.Context(), err))
		if !ok || refused.Reason != "location_unreadable" {
			t.Errorf("%v: %v, want location_unreadable", failure, unopenedPlace(t.Context(), err))
		}
	}
}

// requireRefusal is err, which has to be a refusal of code.
func requireRefusal(t *testing.T, err error, code apierr.Code) *apierr.Error {
	t.Helper()
	refused, ok := errors.AsType[*apierr.Error](err)
	if !ok || refused.Code() != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
	return refused
}
