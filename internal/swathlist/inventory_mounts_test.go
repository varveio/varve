// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/swath/reader/listing"
)

// rowsLister is a listing of fixed rows in key order, as a local listing
// presents them: a page holds the rows directly under its prefix.
type rowsLister struct {
	rows []listing.Entry
}

func (lister *rowsLister) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	var page listing.Page
	for _, row := range lister.rows {
		key := string(row.Key)
		rest, found := strings.CutPrefix(key, string(request.Prefix))
		if !found || rest == "" || strings.Contains(strings.TrimSuffix(rest, "/"), "/") {
			continue
		}
		page.Entries = append(page.Entries, row)
	}
	return page, nil
}

func (lister *rowsLister) Lookup(context.Context, []byte) (listing.LookupResult, error) {
	return listing.LookupResult{}, errors.New("not looked up")
}

func (lister *rowsLister) Walk(_ context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	return listing.WalkSummary{}, emit(listing.WalkBatch{Entries: lister.rows})
}

func (lister *rowsLister) Close() error {
	return nil
}

// row is a listed entry of kind on device, nil for one the listing did not
// record.
func row(key string, kind listing.Kind, device *uint64) listing.Entry {
	return listing.Entry{Key: []byte(key), Kind: kind, Device: device}
}

// keptToOneFilesystem is a manifest of a local listing of /data/work kept
// to its root's filesystem, whose part commits rows rows, with coverage
// completed by coverage's members.
func keptToOneFilesystem(rows int, coverage string) string {
	return `{"parts":[{"rows":` + strconv.Itoa(rows) + `,"bytes":10}],"extensions":{"swath":{"version":1,"source":{"kind":"local","uri":"/data/work"},"scope":{"kind":"whole"},
"coverage":{` + coverage + `,"stop_reason":"end_of_scope","listing_started_at":"2026-11-19T12:00:00Z","listing_finished_at":"2026-11-19T12:00:02Z"}}}}`
}

// openRows is an OpenListing of rows, opened from a manifest whose SHA-256
// is digest, with the root opened on rootDevice; opened counts its calls.
func openRows(rows []listing.Entry, digest string, rootDevice *uint64, opened *int) OpenListing {
	return func(context.Context, string) (OpenedListing, error) {
		*opened++
		return OpenedListing{Rows: &rowsLister{rows: rows}, ManifestSHA256: digest, RootDevice: rootDevice, Release: func() {}}, nil
	}
}

// TestReadManifestVerifiesFilesystemRows checks scope and row integrity.
func TestReadManifestVerifiesFilesystemRows(t *testing.T) {
	folder := t.TempDir()
	coverage := `"complete":true,"unreadable":0,"exclusions":[],"filters":[{"filter":"one_file_system","value":null}]`
	root, other := uint64(7), uint64(8)
	source := ListedSource{Kind: "local", Root: "/data/work"}

	for _, test := range []struct {
		name           string
		rows           []listing.Entry
		committed      int
		otherDigest    bool
		rootDevice     *uint64
		nothingLeftOut bool
	}{
		{"every directory on the root's device", []listing.Entry{
			row("a.txt", listing.KindFile, &root), row("dir/", listing.KindDir, &root), row("dir/b.txt", listing.KindFile, &root), row("empty/", listing.KindDir, &root),
		}, 4, false, nil, true},
		{"a directory on another device", []listing.Entry{
			row("dir/", listing.KindDir, &root), row("dir/b.txt", listing.KindFile, &root), row("dir/mount/", listing.KindDir, &other),
		}, 3, false, nil, true},
		{"descendants contradict a claimed boundary", []listing.Entry{
			row("dir/", listing.KindDir, &root), row("dir/b.txt", listing.KindFile, &root), row("mount/", listing.KindDir, &other), row("mount/x", listing.KindFile, &other),
		}, 4, false, nil, false},
		{"a walk that stops after a verified boundary", []listing.Entry{
			row("dir/", listing.KindDir, &root), row("dir/b.txt", listing.KindFile, &root), row("mount/", listing.KindDir, &other),
		}, 4, false, nil, false},
		{"a walk that stops before the final mount top", []listing.Entry{
			row("dir/", listing.KindDir, &root), row("dir/b.txt", listing.KindFile, &root), row("empty/", listing.KindDir, &root),
		}, 4, false, nil, false},
		{"a directory on an unknown device", []listing.Entry{
			row("dir/", listing.KindDir, &root), row("dir/b.txt", listing.KindFile, &root), row("mount/", listing.KindDir, nil),
		}, 3, false, nil, false},
		{"a row of an unread kind", []listing.Entry{
			row("dir/", listing.KindDir, &root), row("dir/b.txt", listing.KindFile, &root), row("what", listing.KindUnknown, &root),
		}, 3, false, nil, false},
		{"no directory holding an entry, and no root opened", []listing.Entry{
			row("empty/", listing.KindDir, &root),
		}, 1, false, nil, false},
		{"an empty folder on the opened root's device", []listing.Entry{
			row("empty/", listing.KindDir, &root),
		}, 1, false, &root, true},
		{"an empty mount top off the opened root's device", []listing.Entry{
			row("empty/", listing.KindDir, &root), row("mount/", listing.KindDir, &other),
		}, 2, false, &root, true},
		{"another manifest's rows", []listing.Entry{
			row("dir/", listing.KindDir, &root), row("dir/b.txt", listing.KindFile, &root),
		}, 2, true, nil, false},
	} {
		content := keptToOneFilesystem(test.committed, coverage)
		writeFile(t, filepath.Join(folder, "manifest.json"), content)
		sum := sha256.Sum256([]byte(content))
		digest := hex.EncodeToString(sum[:])
		if test.otherDigest {
			digest = strings.Repeat("0", 64)
		}

		opened := 0
		manifest, err := ReadManifest(t.Context(), folder, source, openRows(test.rows, digest, test.rootDevice, &opened))
		if err != nil || manifest == nil || !manifest.Complete || manifest.UnacceptedFilter || opened != 1 {
			t.Fatalf("%s: ReadManifest = (%+v, %v), opened %d times", test.name, manifest, err, opened)
		}
		if manifest.NothingLeftOut != test.nothingLeftOut {
			t.Errorf("%s: nothing left out = %t, want %t", test.name, manifest.NothingLeftOut, test.nothingLeftOut)
		}
	}

	writeFile(t, filepath.Join(folder, "manifest.json"), keptToOneFilesystem(1, coverage))
	damaged := func(context.Context, string) (OpenedListing, error) {
		return OpenedListing{}, errors.New("damaged")
	}
	if manifest, err := ReadManifest(t.Context(), folder, source, damaged); err != nil || manifest.NothingLeftOut {
		t.Fatalf("rows that cannot be opened = (%+v, %v), want something left out", manifest, err)
	}
	manifest, err := ReadManifest(t.Context(), folder, source, nil)
	if err != nil || manifest.NothingLeftOut {
		t.Fatalf("without an opener = (%+v, %v), want something left out", manifest, err)
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	failing := func(ctx context.Context, _ string) (OpenedListing, error) {
		return OpenedListing{}, ctx.Err()
	}
	if manifest, err := ReadManifest(cancelled, folder, source, failing); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadManifest after the end of its context = (%+v, %v), want the context's error", manifest, err)
	}
}

// TestReadManifestLeftNothingOutOnlyByAnEmptyExclusionList reads the same
// complete listing, unfiltered and kept to one filesystem, with its
// exclusions omitted, null, empty and naming one: only the empty list
// shows that it excluded nothing.
func TestReadManifestLeftNothingOutOnlyByAnEmptyExclusionList(t *testing.T) {
	folder := t.TempDir()
	root := uint64(7)
	rows := []listing.Entry{row("dir/", listing.KindDir, &root), row("dir/b.txt", listing.KindFile, &root)}
	local := ListedSource{Kind: "local", Root: "/data/work"}

	for _, filters := range []string{`"filters":[]`, `"filters":[{"filter":"one_file_system","value":null}]`} {
		for _, test := range []struct {
			exclusions     string
			nothingLeftOut bool
		}{
			{``, false},
			{`"exclusions":null,`, false},
			{`"exclusions":[],`, true},
			{`"exclusions":["run/"],`, false},
		} {
			content := keptToOneFilesystem(len(rows), `"complete":true,"unreadable":0,`+test.exclusions+filters)
			writeFile(t, filepath.Join(folder, "manifest.json"), content)
			sum := sha256.Sum256([]byte(content))

			opened := 0
			manifest, err := ReadManifest(t.Context(), folder, local, openRows(rows, hex.EncodeToString(sum[:]), nil, &opened))
			if err != nil || manifest == nil || !manifest.Complete || manifest.NothingLeftOut != test.nothingLeftOut {
				t.Errorf("%s with %q: ReadManifest = (%+v, %v), want nothing left out %t", filters, test.exclusions, manifest, err, test.nothingLeftOut)
			}
		}
	}
	t.Run("own output key", func(t *testing.T) {
		root := t.TempDir()
		folder := filepath.Join(root, "run")
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		source := ListedSource{Kind: "local", Root: root}
		for _, test := range []struct {
			key  string
			full bool
		}{
			{"run/", true},
			{"other/", false},
		} {
			keys := "[" + strconv.Quote(test.key) + "]"
			coverage := `"complete":true,"unreadable":0,"filters":[],"exclusions":` + keys + `,"own_output_exclusions":` + keys
			content := strings.Replace(keptToOneFilesystem(0, coverage), `"/data/work"`, strconv.Quote(root), 1)
			writeFile(t, filepath.Join(folder, "manifest.json"), content)
			manifest, err := ReadManifest(t.Context(), folder, source, nil)
			if err != nil || manifest == nil || manifest.NothingLeftOut != test.full {
				t.Errorf("exclusion %q: ReadManifest = (%+v, %v), want nothing left out %t", test.key, manifest, err, test.full)
			}
		}
	})
}

// TestReadManifestLeftSomethingOutWithoutReadingRows reads listings whose
// manifest already shows that they left something out, or that they left
// nothing out: their rows are not read.
func TestReadManifestLeftSomethingOutWithoutReadingRows(t *testing.T) {
	folder := t.TempDir()
	oneFileSystem := `"filters":[{"filter":"one_file_system","value":null}]`
	local := ListedSource{Kind: "local", Root: "/data/work"}

	for _, test := range []struct {
		name           string
		coverage       string
		source         ListedSource
		nothingLeftOut bool
	}{
		{"early stop", `"complete":true,"unreadable":0,"exclusions":[],` + oneFileSystem, local, false},
		{"unreadable entries", `"complete":false,"unreadable":2,"exclusions":[],` + oneFileSystem, local, false},
		{"unreadable entries in a listing called complete", `"complete":true,"unreadable":2,"exclusions":[],` + oneFileSystem, local, false},
		{"a filter the Filesystem does not accept", `"complete":true,"unreadable":0,"exclusions":[],"filters":[{"filter":"one_file_system","value":null},{"filter":"no_dirs","value":null}]`, local, false},
		{"an exclusion", `"complete":true,"unreadable":0,"exclusions":["run/"],` + oneFileSystem, local, false},
		{"a filtered Bucket listing", `"complete":true,"unreadable":0,"exclusions":[],` + oneFileSystem, ListedSource{Kind: "s3", Container: "b"}, false},
		{"an unfiltered listing", `"complete":true,"unreadable":0,"exclusions":[],"filters":[]`, local, true},
	} {
		content := keptToOneFilesystem(5, test.coverage)
		if test.name == "early stop" {
			content = strings.Replace(content, "end_of_scope", "entry_limit", 1)
		}
		writeFile(t, filepath.Join(folder, "manifest.json"), content)
		open := func(context.Context, string) (OpenedListing, error) {
			t.Fatalf("%s: the listing's rows were read", test.name)
			return OpenedListing{}, nil
		}
		manifest, err := ReadManifest(t.Context(), folder, test.source, open)
		if err != nil || manifest == nil || manifest.NothingLeftOut != test.nothingLeftOut {
			t.Errorf("%s: ReadManifest = (%+v, %v), want nothing left out %t", test.name, manifest, err, test.nothingLeftOut)
		}
	}
}
