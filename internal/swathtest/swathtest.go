// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package swathtest holds the swath datasets that the tests of listing
// readers share, the expectations derived from them and a stand-in S3
// store that serves them, so that the tests of the read engine, of the
// runner and of their composition read one copy. It also holds the
// fixtures and checks those tests share, such as RefuseDependencies.
package swathtest

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/reader/view"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/localfs"
)

// committed is the committed datasets, embedded so that a test finds
// them whatever its working directory and however it was built (go test
// -trimpath).
//
//go:embed testdata
var committed embed.FS

// written is the folder, for each test running, its datasets were
// written to (testdata).
var written sync.Map

// testdata is a folder holding the committed datasets, written once for
// t, so that every dataset a test opens is in one place and no test can
// change the committed files.
func testdata(t *testing.T) string {
	t.Helper()
	if folder, ok := written.Load(t); ok {
		return folder.(string)
	}
	root := t.TempDir()
	if err := os.CopyFS(root, committed); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "testdata")
	written.Store(t, folder)
	t.Cleanup(func() { written.Delete(t) })
	return folder
}

// The swath datasets under testdata are written by swath-go (testdata/gen.sh):
// s3-objects is the "fixture-bucket" S3 listing in two parts, the first of
// two pages, cut inside bulk/; gcs-objects is the same keys listed from the
// "fixture-gcs" Cloud Storage bucket; local-entries and local-names are one
// local tree listed with every stat column and with --metadata names, each in
// three parts. Their expectations were derived by DuckDB from the written
// parts. s3-nul-key is a three-object "fixture-bucket" listing in which
// one key holds a NUL, which an import refuses. azure-objects is a whole,
// complete swath/azure-objects/v1 listing of the Azure container
// "fixture-container" in the storage account "fixtureacct", written with
// SeekParquet's writer to the columns swath's schema registry declares: a/b
// 10 bytes Hot, a/c/d 5 Cool, a/x 100 Hot, disks/os.vhd 512 with no access
// tier, logs/2026/01.log 1000 Archive, logs/2026/02.log 2000 Cold and z 7
// Hot.
const (
	S3Objects       = "s3-objects"
	AzureObjects    = "azure-objects"
	GCSObjects      = "gcs-objects"
	NULKey          = "s3-nul-key"
	LocalEntries    = "local-entries"
	LocalNames      = "local-names"
	ExternalEntries = "external-entries"
	HDFSEntries     = "hdfs-entries"
)

// Dataset returns the absolute directory of a committed dataset, written
// for t (testdata).
func Dataset(t *testing.T, name string) string {
	t.Helper()
	directory, err := filepath.Abs(filepath.Join(testdata(t), name))
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

// Expectation is a dataset's DuckDB-derived content: its row and byte
// totals, every object outside bulk/, and the totals under some prefixes.
type Expectation struct {
	Rows    int64 `json:"rows"`
	Bytes   int64 `json:"bytes"`
	Objects []struct {
		Key          string  `json:"key"`
		Size         int64   `json:"size"`
		LastModified *string `json:"last_modified"`
		ETag         *string `json:"etag"`
		StorageClass *string `json:"storage_class"`
	} `json:"objects"`
	Prefixes []struct {
		Prefix string `json:"prefix"`
		Count  int64  `json:"count"`
		Bytes  int64  `json:"bytes"`
	} `json:"prefixes"`
}

// LoadExpectation reads the expectation committed beside the dataset name.
func LoadExpectation(t *testing.T, name string) Expectation {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(testdata(t), name+".expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected Expectation
	if err := json.Unmarshal(data, &expected); err != nil {
		t.Fatal(err)
	}
	return expected
}

// PrefixTotals returns the expected count and bytes under prefix.
func (expected Expectation) PrefixTotals(t *testing.T, prefix string) (int64, int64) {
	t.Helper()
	for _, totals := range expected.Prefixes {
		if totals.Prefix == prefix {
			return totals.Count, totals.Bytes
		}
	}
	t.Fatalf("no expectation for prefix %q", prefix)
	return 0, 0
}

// PublishedAt reads a dataset's publication time from its manifest.
func PublishedAt(t *testing.T, directory string) time.Time {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(directory, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Extensions struct {
			Swath struct {
				PublishedAt time.Time `json:"published_at"`
			} `json:"swath"`
		} `json:"extensions"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest.Extensions.Swath.PublishedAt
}

// EditManifest decodes a dataset's manifest, applies edit and writes it back.
func EditManifest(t *testing.T, directory string, edit func(map[string]any)) {
	t.Helper()
	path := filepath.Join(directory, "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	edit(manifest)
	data, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// ReencodeManifest appends a newline to a dataset's manifest, which keeps
// its content and changes its bytes.
func ReencodeManifest(t *testing.T, directory string) {
	t.Helper()
	path := filepath.Join(directory, "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Extension returns the manifest's extensions.swath member, for an edit.
func Extension(manifest map[string]any) map[string]any {
	return manifest["extensions"].(map[string]any)["swath"].(map[string]any)
}

// MakeReport makes the dataset one converted from a store's own report of the
// kind format, which states the time at, "" for none.
func MakeReport(t *testing.T, directory, format, at string) {
	t.Helper()
	EditManifest(t, directory, func(manifest map[string]any) {
		extension := Extension(manifest)
		coverage := extension["coverage"].(map[string]any)
		delete(coverage, "listing_started_at")
		delete(coverage, "listing_finished_at")
		coverage["consistency"] = "eventual"
		extension["origin"] = map[string]any{"kind": format}
		if at != "" {
			extension["source_time"] = map[string]any{"basis": "report", "at": at}
		}
	})
}

// SetSourceBucket names another bucket as the dataset's source.
func SetSourceBucket(t *testing.T, directory, bucket string) {
	t.Helper()
	EditManifest(t, directory, func(manifest map[string]any) {
		source := Extension(manifest)["source"].(map[string]any)
		scheme, _, _ := strings.Cut(source["uri"].(string), "://")
		source["container"] = bucket
		source["uri"] = scheme + "://" + bucket
	})
}

// SetPublishedAt sets the dataset's publication time.
func SetPublishedAt(t *testing.T, directory string, published time.Time) {
	t.Helper()
	EditManifest(t, directory, func(manifest map[string]any) {
		Extension(manifest)["published_at"] = published.UTC().Format(time.RFC3339Nano)
	})
}

// KeepParts keeps the manifest's first count parts, a dataset of their
// rows alone.
func KeepParts(t *testing.T, directory string, count int) {
	t.Helper()
	EditManifest(t, directory, func(manifest map[string]any) {
		manifest["parts"] = manifest["parts"].([]any)[:count]
	})
}

// Copy copies the dataset at source into a new temporary folder and
// returns that folder.
func Copy(t *testing.T, source string) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.CopyFS(directory, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	return directory
}

// LocalAt copies a local fixture and records root as the root it
// lists, as swath list ROOT records it.
func LocalAt(t *testing.T, fixture, root string) string {
	t.Helper()
	directory := Copy(t, Dataset(t, fixture))
	EditManifest(t, directory, func(manifest map[string]any) {
		Extension(manifest)["source"].(map[string]any)["uri"] = root
	})
	return directory
}

// FakeS3 serves dataset files under a path-style bucket URL: HEAD with each
// file's ETag, whole and conditional ranged GETs, as objfile reads them.
type FakeS3 struct {
	mu       sync.Mutex
	files    map[string][]byte
	etags    map[string]string
	heads    int
	parts    int
	requests int

	// Version, when set, is every object's S3 version id, as a bucket with
	// versioning suspended answers "null".
	Version string

	// failure, when set, is the status that answers every request, with the
	// body failureBody, or with failParts every part read, or with failPart
	// every read of the part at that name. drop, when set,
	// closes the connection of every request unanswered, as a store that
	// cannot be reached.
	failure     int
	failureBody string
	failParts   bool
	failPart    string
	drop        bool

	// block, when set, holds part reads until hold closes or the request
	// ends, and signals held once a part read waits.
	// With blockPart only the reads of the part at that name wait.
	block     bool
	blockPart string
	held      chan struct{}
	hold      chan struct{}
	// connections counts the connections clients opened to it.
	connections int
}

// ServeS3 serves directory's files at s3://datasets/run/ and
// points the AWS SDK's environment at the server.
func ServeS3(t *testing.T, directory string) *FakeS3 {
	t.Helper()
	store := &FakeS3{files: make(map[string][]byte), etags: make(map[string]string), held: make(chan struct{}, 1), hold: make(chan struct{})}
	if err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(directory, path)
		if err != nil {
			return err
		}
		key := "/datasets/run/" + filepath.ToSlash(name)
		store.files[key], err = os.ReadFile(path)
		store.etags[key] = `"original"`
		return err
	}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(store.serve))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			store.mu.Lock()
			store.connections++
			store.mu.Unlock()
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	t.Setenv("AWS_ENDPOINT_URL_S3", server.URL)
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	return store
}

// Replace stores data, when it is not nil, at name as the version etag.
func (store *FakeS3) Replace(name string, data []byte, etag string) {
	store.ReplaceIn("run", name, data, etag)
}

// ReplaceIn is replace for the dataset at s3://datasets/prefix/.
func (store *FakeS3) ReplaceIn(prefix, name string, data []byte, etag string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	key := "/datasets/" + prefix + "/" + name
	if data != nil {
		store.files[key] = data
	}
	store.etags[key] = etag
}

// PartReads is the number of GET requests for a part served so far.
func (store *FakeS3) PartReads() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.parts
}

// RequestCount is the number of requests of any kind served so far.
func (store *FakeS3) RequestCount() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.requests
}

// ConnectionCount is the number of connections opened to it so far.
func (store *FakeS3) ConnectionCount() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.connections
}

// HeadCount is the number of HEAD requests served so far.
func (store *FakeS3) HeadCount() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.heads
}

// DenyAll answers every later request 403 with body; with parts, only
// those of a part.
func (store *FakeS3) DenyAll(body string, parts bool) {
	store.FailAll(http.StatusForbidden, body, parts)
}

// FailAll is DenyAll with another status than 403. Status 0 answers requests
// again.
func (store *FakeS3) FailAll(status int, body string, parts bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.failure, store.failureBody, store.failParts, store.failPart = status, body, parts, ""
}

// FailPart is FailAll for the requests of the part name alone, with no body.
func (store *FakeS3) FailPart(name string, status int) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.failure, store.failureBody, store.failParts, store.failPart = status, "", false, name
}

// DropAll closes the connection of every later request unanswered.
func (store *FakeS3) DropAll() {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.drop = true
}

// SetBlocking holds every later part read until the request ends while
// block, signaling Held once one waits.
func (store *FakeS3) SetBlocking(block bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.block = block
}

// HoldPart is SetBlocking of the part name alone.
func (store *FakeS3) HoldPart(name string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.block, store.blockPart = true, name
}

// Release lets every part read held while blocking go on (SetBlocking).
func (store *FakeS3) Release() {
	close(store.hold)
}

// Held receives once a part read waits while blocking (SetBlocking).
func (store *FakeS3) Held() <-chan struct{} {
	return store.held
}

func (store *FakeS3) serve(response http.ResponseWriter, request *http.Request) {
	store.mu.Lock()
	store.requests++
	if request.Method == http.MethodHead {
		store.heads++
	}
	if request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, ".parquet") {
		store.parts++
	}
	data, found := store.files[request.URL.Path]
	etag, block, version, drop := store.etags[request.URL.Path], store.block, store.Version, store.drop
	failure, failureBody := store.failure, store.failureBody
	if store.blockPart != "" && !strings.HasSuffix(request.URL.Path, "/"+store.blockPart) {
		block = false
	}
	if store.failParts && !strings.HasSuffix(request.URL.Path, ".parquet") {
		failure = 0
	}
	if store.failPart != "" && !strings.HasSuffix(request.URL.Path, "/"+store.failPart) {
		failure = 0
	}
	store.mu.Unlock()
	if drop {
		if connection, _, err := http.NewResponseController(response).Hijack(); err == nil {
			_ = connection.Close()
		}
		return
	}
	if failure != 0 {
		response.Header().Set("Content-Type", "application/xml")
		response.WriteHeader(failure)
		_, _ = response.Write([]byte(failureBody))
		return
	}
	if !found {
		http.NotFound(response, request)
		return
	}
	response.Header().Set("ETag", etag)
	if version != "" {
		response.Header().Set("x-amz-version-id", version)
	}
	if request.Method == http.MethodHead {
		response.Header().Set("Content-Length", strconv.Itoa(len(data)))
		return
	}
	if block && strings.HasSuffix(request.URL.Path, ".parquet") {
		select {
		case store.held <- struct{}{}:
		default:
		}
		select {
		case <-store.hold:
		case <-request.Context().Done():
			return
		}
	}
	if match := request.Header.Get("If-Match"); match != "" && match != etag {
		response.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	if request.Header.Get("Range") == "" {
		response.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = response.Write(data)
		return
	}
	var first, last int64
	if _, err := fmt.Sscanf(request.Header.Get("Range"), "bytes=%d-%d", &first, &last); err != nil || first < 0 || last < first || first >= int64(len(data)) {
		response.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	last = min(last, int64(len(data))-1)
	response.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, last, len(data)))
	response.Header().Set("Content-Length", fmt.Sprint(last-first+1))
	response.WriteHeader(http.StatusPartialContent)
	_, _ = response.Write(data[first : last+1])
}

// ServeAlso serves directory's files at s3://datasets/prefix/ too.
func (store *FakeS3) ServeAlso(t *testing.T, prefix, directory string) {
	t.Helper()
	store.mu.Lock()
	defer store.mu.Unlock()
	if err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(directory, path)
		if err != nil {
			return err
		}
		key := "/datasets/" + prefix + "/" + filepath.ToSlash(name)
		store.files[key], err = os.ReadFile(path)
		store.etags[key] = `"original"`
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// Object is one object of a fixture dataset, copied out of a walk.
type Object struct {
	Key      []byte
	Size     int64
	Modified *time.Time
}

// OpenSnapshot is the version of the listing at location whose manifest
// digest names, as swath's reader opens it; "" names the version swath's
// own commands open (reader.OpenDir). The dataset closes when the test
// ends.
func OpenSnapshot(t *testing.T, location, digest string) *reader.Dataset {
	t.Helper()
	var dataset *reader.Dataset
	var err error
	if digest == "" {
		dataset, err = reader.OpenDir(t.Context(), location, seekparquet.OpenOptions{})
	} else {
		dataset, err = reader.OpenDirSnapshot(t.Context(), location, digest, seekparquet.OpenOptions{})
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataset.Close() })
	return dataset
}

// RootDevice is the device swath reads for the directory at the absolute
// path root, opened as a refresh opens a Filesystem's root; nil when it
// is not known.
func RootDevice(t *testing.T, root string) *uint64 {
	t.Helper()
	opened, err := localfs.OpenDirectory(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opened.Close() }()
	facts, err := swathlocal.ReadRootFacts(t.Context(), opened)
	if err != nil {
		t.Fatal(err)
	}
	return facts.Device
}

// Objects returns every object of a current-object dataset, in key
// order, walked sequentially through swath's view, independently of the
// delimited listing and totals under test.
func Objects(t *testing.T, directory string) []Object {
	t.Helper()
	dataset, err := reader.OpenDir(context.Background(), directory, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dataset.Close() }()
	inventory, err := view.Open(dataset)
	if err != nil {
		t.Fatal(err)
	}

	var objects []Object
	_, err = inventory.Walk(context.Background(), listing.WalkRequest{Workers: 1}, func(batch listing.WalkBatch) error {
		for _, entry := range batch.Entries {
			object := Object{Key: bytes.Clone(entry.Key), Size: *entry.Size}
			if entry.LastModified != nil {
				modified := *entry.LastModified
				object.Modified = &modified
			}
			objects = append(objects, object)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	slices.SortFunc(objects, func(left, right Object) int { return bytes.Compare(left.Key, right.Key) })
	return objects
}
