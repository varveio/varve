// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"crypto/rand"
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
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// The swath datasets under testdata are written by swath-go (testdata/gen.sh):
// s3-objects is the "fixture-bucket" S3 listing in two parts, the first of
// two pages, cut inside bulk/; gcs-objects is the same keys listed from the
// "fixture-gcs" Cloud Storage bucket; local-entries and local-names are one
// local tree listed with every stat column and with --metadata names, each in
// three parts. Their expectations were derived by DuckDB from the written
// parts. s3-nul-key is a three-object "fixture-bucket" listing in which
// one key holds a NUL, which an import refuses.
const (
	s3Fixture         = "s3-objects"
	gcsFixture        = "gcs-objects"
	nulKeyFixture     = "s3-nul-key"
	localFixture      = "local-entries"
	localNamesFixture = "local-names"
)

// swathFixture returns the absolute directory of a committed dataset.
func swathFixture(t *testing.T, name string) string {
	t.Helper()
	directory, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

// fixtureExpectation is a dataset's DuckDB-derived content: its row and byte
// totals, every object outside bulk/, and the totals under some prefixes.
type fixtureExpectation struct {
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

func loadFixtureExpectation(t *testing.T, name string) fixtureExpectation {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name+".expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected fixtureExpectation
	if err := json.Unmarshal(data, &expected); err != nil {
		t.Fatal(err)
	}
	return expected
}

// prefixTotals returns the expected count and bytes under prefix.
func (expected fixtureExpectation) prefixTotals(t *testing.T, prefix string) (int64, int64) {
	t.Helper()
	for _, totals := range expected.Prefixes {
		if totals.Prefix == prefix {
			return totals.Count, totals.Bytes
		}
	}
	t.Fatalf("no expectation for prefix %q", prefix)
	return 0, 0
}

// fixturePublishedAt reads a dataset's publication time from its manifest.
func fixturePublishedAt(t *testing.T, directory string) time.Time {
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

// editManifest decodes a dataset's manifest, applies edit and writes it back.
func editManifest(t *testing.T, directory string, edit func(map[string]any)) {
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

// reencodeManifest appends a newline to a dataset's manifest, which keeps
// its content and changes its bytes.
func reencodeManifest(t *testing.T, directory string) {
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

// swathExtension returns the manifest's extensions.swath member, for an edit.
func swathExtension(manifest map[string]any) map[string]any {
	return manifest["extensions"].(map[string]any)["swath"].(map[string]any)
}

// setSwathSourceBucket names another bucket as the dataset's source.
func setSwathSourceBucket(t *testing.T, directory, bucket string) {
	t.Helper()
	editManifest(t, directory, func(manifest map[string]any) {
		source := swathExtension(manifest)["source"].(map[string]any)
		scheme, _, _ := strings.Cut(source["uri"].(string), "://")
		source["container"] = bucket
		source["uri"] = scheme + "://" + bucket
	})
}

// setSwathPublishedAt sets the dataset's publication time.
func setSwathPublishedAt(t *testing.T, directory string, published time.Time) {
	t.Helper()
	editManifest(t, directory, func(manifest map[string]any) {
		swathExtension(manifest)["published_at"] = published.UTC().Format(time.RFC3339Nano)
	})
}

// keepSwathParts keeps the manifest's first count parts, a dataset of their
// rows alone.
func keepSwathParts(t *testing.T, directory string, count int) {
	t.Helper()
	editManifest(t, directory, func(manifest map[string]any) {
		manifest["parts"] = manifest["parts"].([]any)[:count]
	})
}

func copySwathTestDataset(t *testing.T, source string) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.CopyFS(directory, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	return directory
}

// localDatasetAt copies a local fixture and records root as the root it
// lists, as swath list ROOT records it.
func localDatasetAt(t *testing.T, fixture, root string) string {
	t.Helper()
	directory := copySwathTestDataset(t, swathFixture(t, fixture))
	editManifest(t, directory, func(manifest map[string]any) {
		swathExtension(manifest)["source"].(map[string]any)["uri"] = root
	})
	return directory
}

// fixtureHandle admits a local dataset of "fixture-bucket" and returns the
// handle attachment would store for it.
func fixtureHandle(t *testing.T, directory string) storage.InventoryHandleRecord {
	t.Helper()
	listing, err := openSwathListing(context.Background(), directory, bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), datasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listing.Close() }()
	return storage.InventoryHandleRecord{Location: directory, PublishedAt: listing.published, ManifestSHA256: listing.manifest}
}

// dirSource reads a local dataset as a reader Source, so a test can wrap it.
type dirSource struct {
	root *os.Root
}

func (source dirSource) Open(_ context.Context, name string) (seekparquet.SourceFile, error) {
	file, err := source.root.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return sizedFile{File: file, size: info.Size()}, nil
}

type sizedFile struct {
	*os.File
	size int64
}

func (file sizedFile) Size() int64 {
	return file.size
}

// fakeS3 serves dataset files under a path-style bucket URL: HEAD with each
// file's ETag, whole and conditional ranged GETs, as objfile reads them.
type fakeS3 struct {
	mu       sync.Mutex
	files    map[string][]byte
	etags    map[string]string
	heads    int
	parts    int
	requests int

	// version, when set, is every object's S3 version id, as a bucket with
	// versioning suspended answers "null".
	version string

	// deny, when set, is the body of the 403 that answers every request,
	// or with denyParts every part read, as a store answers a caller its
	// policy refuses; drop, when set,
	// closes the connection of every request unanswered, as a store that
	// cannot be reached.
	deny      string
	denyParts bool
	drop      bool

	// block, when set, holds part reads until hold closes or the request
	// ends, and signals held once a part read waits.
	block bool
	held  chan struct{}
	hold  chan struct{}
	// connections counts the connections clients opened to it.
	connections int
}

// serveSwathFixture serves directory's files at s3://datasets/run/ and
// points the AWS SDK's environment at the server.
func serveSwathFixture(t *testing.T, directory string) *fakeS3 {
	t.Helper()
	store := &fakeS3{files: make(map[string][]byte), etags: make(map[string]string), held: make(chan struct{}, 1), hold: make(chan struct{})}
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

// replace stores data, when it is not nil, at name as the version etag.
func (store *fakeS3) replace(name string, data []byte, etag string) {
	store.replaceIn("run", name, data, etag)
}

// replaceIn is replace for the dataset at s3://datasets/prefix/.
func (store *fakeS3) replaceIn(prefix, name string, data []byte, etag string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	key := "/datasets/" + prefix + "/" + name
	if data != nil {
		store.files[key] = data
	}
	store.etags[key] = etag
}

// partReads is the number of GET requests for a part served so far.
func (store *fakeS3) partReads() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.parts
}

// requestCount is the number of requests of any kind served so far.
func (store *fakeS3) requestCount() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.requests
}

// connectionCount is the number of connections opened to it so far.
func (store *fakeS3) connectionCount() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.connections
}

// headCount is the number of HEAD requests served so far.
func (store *fakeS3) headCount() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.heads
}

// denyAll answers every later request 403 with body; with parts, only
// those of a part.
func (store *fakeS3) denyAll(body string, parts bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.deny, store.denyParts = body, parts
}

// dropAll closes the connection of every later request unanswered.
func (store *fakeS3) dropAll() {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.drop = true
}

func (store *fakeS3) setBlocking(block bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.block = block
}

func (store *fakeS3) serve(response http.ResponseWriter, request *http.Request) {
	store.mu.Lock()
	store.requests++
	if request.Method == http.MethodHead {
		store.heads++
	}
	if request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, ".parquet") {
		store.parts++
	}
	data, found := store.files[request.URL.Path]
	etag, block, version, deny, drop := store.etags[request.URL.Path], store.block, store.version, store.deny, store.drop
	if store.denyParts && !strings.HasSuffix(request.URL.Path, ".parquet") {
		deny = ""
	}
	store.mu.Unlock()
	if drop {
		if connection, _, err := http.NewResponseController(response).Hijack(); err == nil {
			_ = connection.Close()
		}
		return
	}
	if deny != "" {
		response.Header().Set("Content-Type", "application/xml")
		response.WriteHeader(http.StatusForbidden)
		_, _ = response.Write([]byte(deny))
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

// serveAlso serves directory's files at s3://datasets/prefix/ too.
func (store *fakeS3) serveAlso(t *testing.T, prefix, directory string) {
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

// fixtureObject is one object of a fixture dataset, copied out of a walk.
type fixtureObject struct {
	Key      []byte
	Size     int64
	Modified *time.Time
}

// openSnapshot is the version of the listing at location whose manifest
// digest names, as swath's reader opens it; "" names the version swath's
// own commands open (reader.OpenDir). The dataset closes when the test
// ends.
func openSnapshot(t *testing.T, location, digest string) *reader.Dataset {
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

// swathRootDevice is the device swath reads for the directory at the absolute
// path root, opened as a refresh opens a Filesystem's root; nil when it
// is not known.
func swathRootDevice(t *testing.T, root string) *uint64 {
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

// fixtureObjects returns every object of a current-object dataset, in key
// order, walked sequentially through swath's view, independently of the
// delimited listing and totals under test.
func fixtureObjects(t *testing.T, directory string) []fixtureObject {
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

	var objects []fixtureObject
	_, err = inventory.Walk(context.Background(), listing.WalkRequest{Workers: 1}, func(batch listing.WalkBatch) error {
		for _, entry := range batch.Entries {
			object := fixtureObject{Key: bytes.Clone(entry.Key), Size: *entry.Size}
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

	slices.SortFunc(objects, func(left, right fixtureObject) int { return bytes.Compare(left.Key, right.Key) })
	return objects
}

// checkInventory prepares a fixture handle without putting an inventory in use.
func checkInventory(ctx context.Context, binding storage.RefreshBinding, location string) (storage.InventoryHandleRecord, error) {
	source, err := bindingInventorySource(binding)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	listing, err := openSwathListing(ctx, location, source, datasetReads{})
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	defer func() { _ = listing.Close() }()

	snapshot, err := listing.snapshot()
	if err != nil {
		return storage.InventoryHandleRecord{}, swathOpenError(ctx, err)
	}

	handle := storage.InventoryHandleRecord{Location: location, PublishedAt: listing.published, ManifestSHA256: listing.manifest, Snapshot: snapshot}
	handle.Space, err = newRefreshObserverResolver("test", nil, resolverOptions{}).ListingSpace(ctx, handle)
	return handle, err
}

// attachBucketHandle records the dataset at location as an external
// inventory and puts it in use on id, returning the stored handle.
func attachBucketHandle(ctx context.Context, databasePath string, id extid.StorageID, location string) (storage.InventoryHandleRecord, error) {
	store, err := sqlite.Open(ctx, databasePath)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	defer func() { _ = store.Close() }()

	binding, err := store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	handle, err := checkInventory(ctx, binding, location)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	now := time.Now().UTC()
	if existing, found, err := store.FindExternalInventory(ctx, id, handle.Location, handle.ManifestSHA256); err != nil {
		return storage.InventoryHandleRecord{}, err
	} else if found {
		if existing.InUse {
			if _, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, now, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
				return current, nil
			}, storage.UpdateStorageOptions{Selection: &storage.InventorySelection{}}); err != nil {
				return storage.InventoryHandleRecord{}, err
			}
		}
		if _, _, err := store.DeleteInventory(ctx, existing.ID, ""); err != nil {
			return storage.InventoryHandleRecord{}, err
		}
	}
	inventory, err := extid.NewPayload(now, rand.Reader)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	recorded, _, err := store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventory, StorageID: id, Location: handle.Location, Snapshot: handle.Snapshot, ImportedAt: now,
		Result: storage.InventoryResult{
			Coverage: storage.InventoryCoverageFull, ListingFinishedAt: handle.PublishedAt, ManifestSHA256: handle.ManifestSHA256,
		},
	})
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	if err := putTestInventoryInUse(ctx, store, id, recorded.ID, handle, now); err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	stored, _, err := store.GetInventoryHandle(ctx, id)
	return stored, err
}

// putTestInventoryInUse puts an already-recorded inventory in use with an
// empty read settlement, as a test setup shortcut over PutInventoryInUse.
func putTestInventoryInUse(ctx context.Context, store *sqlite.Store, id extid.StorageID, inventory extid.Payload, handle storage.InventoryHandleRecord, now time.Time) error {
	handle.InventoryID = &inventory
	handle.AttachedAt = now
	result, err := store.PutInventoryInUse(ctx, storage.InventoryUse{
		StorageID:   id,
		InventoryID: inventory,
		Handle:      handle,
		Read: storage.PathRead{
			StorageID:   id,
			Source:      storage.ObservationSourceInventory,
			InventoryID: &inventory,
			Run:         handle.ManifestSHA256,
			BeganAt:     now,
			EndedAt:     now,
			Captured:    map[string]bool{},
		},
	}, now)
	if err != nil {
		return err
	}
	if result.Refusal != nil {
		return fmt.Errorf("put inventory in use refused: %+v", result.Refusal)
	}
	return nil
}

// v1Record is a record served through the handler the command line
// builds (NewAPIHandler over OpenBackend), with the v1 client over it, the
// backend behind it, the record's store, for writes the API does not make,
// and its home.
type v1Record struct {
	client  *apiv1.ClientWithResponses
	backend server.Backend
	store   *sqlite.Store
	home    Home
	// limits are the listingLimits of the record's composition, nil
	// for a backend opened elsewhere.
	limits *listingLimits
}

// openV1Record opens a new record in a temporary home.
func openV1Record(t *testing.T) *v1Record {
	t.Helper()
	return openV1RecordAt(t, Home(t.TempDir()))
}

// openV1RecordAt opens the record of home, creating it when it has none,
// with teststorage's cursor secret, so that a test may serve its Service
// beside an Explore of teststorage's. The record closes when the test ends.
func openV1RecordAt(t *testing.T, home Home) *v1Record {
	t.Helper()
	composed, backend, closeRecord, err := openComposition(context.Background(), home, "test", teststorage.CursorSecret())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	record := v1Over(t, backend, home)
	record.limits = composed.limits
	return record
}

// v1Over is the v1 record over a backend the caller opened and closes.
func v1Over(t *testing.T, backend server.Backend, home Home) *v1Record {
	t.Helper()
	client, err := apiclient.Local(responsecheck.Handler(t, NewAPIHandler(backend)))
	if err != nil {
		t.Fatal(err)
	}
	return &v1Record{client: client, backend: backend, store: recordStore(t, backend), home: home}
}

// recordStore is the record's SQLite store, which backend reads, for
// writes the API does not make.
func recordStore(t testing.TB, backend server.Backend) *sqlite.Store {
	t.Helper()
	store, ok := backend.Store.(*sqlite.Store)
	if !ok || store == nil {
		t.Fatalf("the backend reads %T, not the record's SQLite store", backend.Store)
	}
	return store
}

// unexpectedResponse is the error for a response with no body of the
// expected status.
func unexpectedResponse(status int, body []byte) error {
	return fmt.Errorf("unexpected response %d: %s", status, body)
}

// firstBody is the first of bodies that the response carried.
func firstBody[T any](status int, raw []byte, bodies ...*T) (T, error) {
	for _, body := range bodies {
		if body != nil {
			return *body, nil
		}
	}
	var zero T
	return zero, unexpectedResponse(status, raw)
}

func (record *v1Record) addStorage(ctx context.Context, request apiv1.CreateStorageRequest) (apiv1.CreateStorageResult, error) {
	response, err := record.client.AddStorageWithResponse(ctx, request)
	if err != nil {
		return apiv1.CreateStorageResult{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON201, response.JSON200)
}

// addFilesystem adds a Filesystem at directory.
func (record *v1Record) addFilesystem(t *testing.T, directory string) apiv1.Storage {
	t.Helper()
	created, err := record.addStorage(context.Background(), apiv1.CreateStorageRequest{Kind: apiv1.StorageKindFilesystem, Settings: newStorageSettings(apiv1.NewFilesystem{Path: directory})})
	if err != nil {
		t.Fatal(err)
	}
	return created.Storage
}

// inventoryFilesystem adds a new empty directory as a Filesystem and
// returns it with its root, the path the Filesystem records.
func (record *v1Record) inventoryFilesystem(t *testing.T) (apiv1.Storage, string) {
	t.Helper()
	created := record.addFilesystem(t, t.TempDir())
	return created, filesystemSettings(t, created).Path
}

// inventoryFilesystemID is inventoryFilesystem with the Filesystem's typed
// ID.
func (record *v1Record) inventoryFilesystemID(t *testing.T) (extid.StorageID, string) {
	t.Helper()
	created, root := record.inventoryFilesystem(t)
	return storageIDOf(t, created), root
}

// swathTestBucket adds the S3 Bucket name in us-east-1 with live listing
// on.
func (record *v1Record) swathTestBucket(t *testing.T, name string) apiv1.Storage {
	t.Helper()
	created, err := record.addStorage(context.Background(), apiv1.CreateStorageRequest{
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: newStorageSettings(apiv1.NewS3Bucket{Bucket: name, Region: "us-east-1"}),
		LiveListing: new(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	return created.Storage
}

func (record *v1Record) updateStorage(ctx context.Context, storage string, patch apiv1.StoragePatch) (apiv1.Storage, error) {
	response, err := record.client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, storage, nil, patch)
	if err != nil {
		return apiv1.Storage{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON200)
}

func (record *v1Record) getStorage(ctx context.Context, storage string) (apiv1.Storage, error) {
	response, err := record.client.GetStorageWithResponse(ctx, storage)
	if err != nil {
		return apiv1.Storage{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON200)
}

func (record *v1Record) register(ctx context.Context, storage string, request apiv1.CreatePathRequest) (apiv1.PathWriteResult, error) {
	response, err := record.client.RegisterPathWithResponse(ctx, storage, request)
	if err != nil {
		return apiv1.PathWriteResult{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON201, response.JSON200)
}

func (record *v1Record) path(ctx context.Context, storage, path string) (apiv1.Path, error) {
	response, err := record.client.GetPathWithResponse(ctx, storage, &apiv1.GetPathParams{Path: path})
	if err != nil {
		return apiv1.Path{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON200)
}

func (record *v1Record) updatePath(ctx context.Context, storage, path string, patch apiv1.PathPatch) (apiv1.PathWriteResult, error) {
	response, err := record.client.UpdatePathWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, storage, &apiv1.UpdatePathParams{Path: path}, patch)
	if err != nil {
		return apiv1.PathWriteResult{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON200)
}

// refresh refreshes path and answers the refresh published; a refresh
// that starts a listing instead (202) is an error here.
func (record *v1Record) refresh(ctx context.Context, storage, path string, request apiv1.RefreshRequest) (apiv1.RefreshResult, error) {
	response, err := record.client.RefreshPathWithResponse(ctx, storage, &apiv1.RefreshPathParams{Path: path}, request)
	if err != nil {
		return apiv1.RefreshResult{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON200)
}

func (record *v1Record) entries(ctx context.Context, storage string, params apiv1.ListEntriesParams) (apiv1.EntryPage, error) {
	response, err := record.client.ListEntriesWithResponse(ctx, storage, &params)
	if err != nil {
		return apiv1.EntryPage{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON200)
}

func (record *v1Record) usage(ctx context.Context, storage string, params apiv1.GetUsageParams) (apiv1.PathUsage, error) {
	response, err := record.client.GetUsageWithResponse(ctx, storage, &params)
	if err != nil {
		return apiv1.PathUsage{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON200)
}

func (record *v1Record) query(ctx context.Context, query apiv1.PathQuery) (apiv1.PathQueryResult, error) {
	response, err := record.client.QueryPathsWithResponse(ctx, query)
	if err != nil {
		return apiv1.PathQueryResult{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON200)
}

func (record *v1Record) importInventory(ctx context.Context, storage string, request apiv1.ImportInventoryRequest) (apiv1.CreateInventoryResult, error) {
	response, err := record.client.ImportInventoryWithResponse(ctx, storage, request)
	if err != nil {
		return apiv1.CreateInventoryResult{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON201, response.JSON200)
}

// importInUse imports the dataset at location as an inventory of storage
// and fails unless its result was put in use.
func (record *v1Record) importInUse(ctx context.Context, storage, location string) error {
	imported, err := record.importInventory(ctx, storage, apiv1.ImportInventoryRequest{Location: location})
	if err != nil {
		return err
	}
	if item := imported.Inventory; !item.InUse {
		return fmt.Errorf("imported inventory %s is not in use: %+v", item.ID, item.UseError)
	}
	return nil
}

func (record *v1Record) createInventory(ctx context.Context, storage string, request apiv1.CreateInventoryRequest) (apiv1.CreateInventoryResult, error) {
	response, err := record.client.CreateInventoryWithResponse(ctx, storage, request)
	if err != nil {
		return apiv1.CreateInventoryResult{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON201, response.JSON200)
}

func (record *v1Record) inventory(ctx context.Context, id string) (apiv1.Inventory, error) {
	response, err := record.client.GetInventoryWithResponse(ctx, id)
	if err != nil {
		return apiv1.Inventory{}, err
	}
	return firstBody(response.StatusCode(), response.Body, response.JSON200)
}

// storageIDOf is the typed ID of a storage resource the v1 API answered.
func storageIDOf(t *testing.T, resource apiv1.Storage) extid.StorageID {
	t.Helper()
	id, err := extid.ParseStorageID(resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// gcsTestBucket adds "fixture-gcs", the Cloud Storage bucket gcsFixture
// lists, with live listing as live says. The v1 API imports its listing
// where it imports no S3 listing (listsStorage); with live listing off,
// registering a path the inventory lacks reads nothing live.
func (record *v1Record) gcsTestBucket(t *testing.T, live bool) apiv1.Storage {
	t.Helper()
	created, err := record.addStorage(context.Background(), apiv1.CreateStorageRequest{
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: newStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"}),
		LiveListing: new(live),
	})
	if err != nil {
		t.Fatal(err)
	}
	return created.Storage
}

// listInventory starts listing storage as a new inventory and waits until
// the listing has ended, reading it as refresh_path_test's waitSettled
// does: the listing is a swath process the test does not hold.
func (record *v1Record) listInventory(t *testing.T, storage string) apiv1.Inventory {
	t.Helper()
	created, err := record.createInventory(t.Context(), storage, apiv1.CreateInventoryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return record.waitInventory(t, created.Inventory.ID)
}

func (record *v1Record) waitInventory(t *testing.T, id string) apiv1.Inventory {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		listed, err := record.inventory(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		switch listed.Status {
		case apiv1.InventoryStatusCompleted, apiv1.InventoryStatusFailed, apiv1.InventoryStatusCanceled, apiv1.InventoryStatusInterrupted:
			return listed
		}
		if time.Now().After(deadline) {
			t.Fatalf("inventory %s is still %s", listed.ID, listed.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newStorageSettings(value any) (settings apiv1.NewStorageSettings) {
	encodeFixtureSettings(value, &settings)
	return settings
}

func patchStorageSettings(value any) *apiv1.StorageSettingsPatch {
	settings := new(apiv1.StorageSettingsPatch)
	encodeFixtureSettings(value, settings)
	return settings
}

func encodeFixtureSettings(value any, settings json.Unmarshaler) {
	body, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	if err := settings.UnmarshalJSON(body); err != nil {
		panic(err)
	}
}

func filesystemSettings(t *testing.T, st apiv1.Storage) apiv1.FilesystemSettings {
	t.Helper()
	settings, err := st.Settings.AsFilesystemSettings()
	if err != nil {
		t.Fatalf("decode filesystem settings: %v", err)
	}
	return settings
}
