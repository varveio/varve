// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// TestAReadOnlyServerSettlesNothing serves read-only a record with an
// inventory that no process carries any more. The backend has none of the
// writers. The inventory is reported pending, as recorded, by
// getInventory and by listInventories, a write is refused, and every file
// of the home is the same, byte for byte, once the server has closed.
func TestAReadOnlyServerSettlesNothing(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}
	before := homeFiles(t, record.home)

	selected, err := OpenReadOnlyServer(t.Context(), record.home, server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	backend := selected.backend
	if !backend.ReadOnly || backend.Observer != nil || backend.Refresher != nil || backend.Lister != nil || backend.Inventories != nil || backend.InventoryDeleter != nil || backend.Mounts != nil || backend.FilesystemAdded != nil {
		t.Fatalf("a read-only backend has a writer: %+v", backend)
	}

	serve := wiredServer(t, backend)
	if status, got := serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusOK || got["status"] != "pending" {
		t.Errorf("getInventory = %d %v, want the inventory pending", status, got)
	}
	status, list := serve(http.MethodGet, "/api/v1/inventories", "")
	items, _ := list["items"].([]any)
	if status != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["status"] != "pending" {
		t.Errorf("listInventories = %d %v, want the inventory pending", status, list)
	}
	if status, got := serve(http.MethodPost, "/api/v1/inventories/"+id+"/cancel", ""); status != http.StatusForbidden || got["error"].(map[string]any)["code"] != "READ_ONLY" {
		t.Errorf("cancelInventory = %d %v, want READ_ONLY", status, got)
	}

	runErr := selected.Run(t.Context(), func(context.Context, http.Handler) error { return nil })
	if err := errors.Join(runErr, selected.Close()); err != nil {
		t.Fatal(err)
	}
	// Reading a record in WAL mode, SQLite leaves an empty log and its
	// index beside it; the record is unchanged.
	after := homeFiles(t, record.home)
	database := record.home.DatabasePath()
	if after[database+"-wal"] == sha256.Sum256(nil) {
		delete(after, database+"-wal")
	}
	delete(after, database+"-shm")
	if !maps.Equal(after, before) {
		t.Errorf("the home's files changed: before %v, after %v", before, after)
	}
}

// homeFiles is the digest of each file under home, by its path.
func homeFiles(t *testing.T, home Home) map[string][sha256.Size]byte {
	t.Helper()
	files := map[string][sha256.Size]byte{}
	err := filepath.WalkDir(string(home), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = sha256.Sum256(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// served is a server's API handler and the API path of the storage a test
// reads.
type served struct {
	handler http.Handler
	base    string
}

// call answers one request, from any goroutine: its status and body.
func (served served) call(method, target, body string) (int, string) {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	served.handler.ServeHTTP(response, request)
	return response.Code, response.Body.String()
}

// listen serves the handler over HTTP, so that a client that gives up
// ends its request as a visitor's browser does, and returns its address.
func (served served) listen(t *testing.T) string {
	t.Helper()
	listener := httptest.NewServer(served.handler)
	t.Cleanup(listener.Close)
	return listener.URL
}

// get asks the listener at address for target with ctx: the status, or 0
// when the request failed, and the body.
func get(ctx context.Context, address, target string) (int, string) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address+target, nil)
	if err != nil {
		return 0, err.Error()
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

// newRemoteRecord records, in a home of its own, a Bucket whose inventory
// in use is kept in the fake object store at s3://datasets/run/, with a/
// and deep/ registered and its figures counted, and closes the record: the
// home, the Bucket and the store.
func newRemoteRecord(t *testing.T) (Home, extid.StorageID, *fakeS3) {
	t.Helper()
	ctx := t.Context()
	// A CA bundle in the environment makes the AWS SDK refuse the fake
	// store's client before it sends anything.
	t.Setenv("AWS_CA_BUNDLE", "")
	remote := serveSwathFixture(t, swathFixture(t, s3Fixture))
	home := Home(t.TempDir())
	backend, closeRecord, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	opened := v1Over(t, backend, home)
	created := opened.swathTestBucket(t, "fixture-bucket")
	for _, path := range []string{"a/", "deep/"} {
		if _, err := opened.register(ctx, created.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	id := storageIDOf(t, created)
	seedGroupInventory(t, backend, id, "s3://datasets/run/")
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}
	return home, id, remote
}

// remoteServer is a server over the record newRemoteRecord makes: the
// Bucket, the store, and the requests it had served before the server was
// opened.
type remoteServer struct {
	served
	id       extid.StorageID
	remote   *fakeS3
	unopened int
}

// newRemoteServer serves such a record, read-only or not.
func newRemoteServer(t *testing.T, readOnly bool) remoteServer {
	t.Helper()
	ctx := t.Context()
	home, id, remote := newRemoteRecord(t)
	unopened := remote.requestCount()
	var backend server.Backend
	if readOnly {
		selected, err := OpenReadOnlyServer(ctx, home, server.BuildStamp{Version: "test"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = selected.Close() })
		backend = selected.backend
	} else {
		opened, closeRecord, err := OpenBackend(ctx, home, "test")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = closeRecord() })
		backend = opened
	}
	return remoteServer{served: served{handler: responsecheck.Handler(t, NewAPIHandler(backend)), base: "/api/v1/storage/" + id.String()}, id: id, remote: remote, unopened: unopened}
}

// refusedRemote reports what is wrong with an answer, status and body,
// that a read-only server gives a read of inventory, the one id has in use
// kept in an object store, or "" when nothing is: it must be READ_ONLY
// with the reason remote_inventory, the storage and the inventory, and
// name neither where the inventory is kept nor a Go type.
func refusedRemote(status int, body string, id extid.StorageID, inventory string) string {
	var answer struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		return err.Error()
	}
	want := map[string]any{"reason": "remote_inventory", "storage_id": id.String(), "inventory_id": inventory}
	if status != http.StatusForbidden || answer.Error.Code != "READ_ONLY" || !maps.Equal(answer.Error.Details, want) {
		return fmt.Sprintf("want READ_ONLY with details %v", want)
	}
	for _, shown := range []string{"datasets", "s3:", "apierr", "service.", "*"} {
		if strings.Contains(body, shown) {
			return fmt.Sprintf("it says %q", shown)
		}
	}
	return ""
}

// TestAReadOnlyServerReadsNoObjectStore serves read-only a record whose
// Bucket uses an inventory kept in an object store, with a/ and deep/
// registered and its figures counted. What the record holds is answered:
// the storage, a path, the inventories, a grouped query of the paths, and
// the usage and patterns of the root and of each registered path, from what
// the count stored. Every read that would read the inventory is refused
// READ_ONLY for the reason remote_inventory, twice over: entries, the
// usage and patterns of a folder the count stored nothing for, and the
// decision of a key given without its final slash, an object's (a) or not
// (deep), which exact reads as given. A live read and a change of the
// record are refused as before. The store serves no request, from the
// server's start on.
func TestAReadOnlyServerReadsNoObjectStore(t *testing.T) {
	served := newRemoteServer(t, true)
	_, stored := served.call(http.MethodGet, served.base, "")
	var bucket struct {
		InventoryID string `json:"inventory_id"`
	}
	if err := json.Unmarshal([]byte(stored), &bucket); err != nil || bucket.InventoryID == "" {
		t.Fatalf("getStorage = %s, %v", stored, err)
	}
	inventory := bucket.InventoryID

	query := `{"include":["items","groups","summary"],"filter":{"under_path":"a/"},"group_by":["team"]}`
	for _, read := range []struct{ method, target, body string }{
		{http.MethodGet, "/api/v1/record", ""},
		{http.MethodGet, served.base + "/path?path=a/", ""},
		{http.MethodGet, "/api/v1/inventories", ""},
		{http.MethodGet, "/api/v1/inventories/" + inventory, ""},
		{http.MethodPost, "/api/v1/paths/query", query},
		{http.MethodGet, served.base + "/usage", ""},
		{http.MethodGet, served.base + "/usage?path=a/", ""},
		{http.MethodGet, served.base + "/usage?path=deep/", ""},
		{http.MethodGet, served.base + "/path-patterns", ""},
		{http.MethodGet, served.base + "/path-patterns?path=a/", ""},
		{http.MethodGet, served.base + "/path-patterns?path=deep/", ""},
	} {
		if status, body := served.call(read.method, read.target, read.body); status != http.StatusOK {
			t.Errorf("%s %s = %d %s, want it answered from the record", read.method, read.target, status, body)
		}
	}
	if status, body := served.call(http.MethodGet, served.base+"/path?path=deep&exact=true", ""); status != http.StatusNotFound || !strings.Contains(body, `"code":"PATH_NOT_REGISTERED"`) || !strings.Contains(body, `"path":"deep"`) {
		t.Errorf("getPath of deep, exact = %d %s, want PATH_NOT_REGISTERED from the record", status, body)
	}

	for range 2 {
		for _, target := range []string{
			served.base + "/entries?path=a/",
			served.base + "/entries?path=bulk/&sort=size",
			served.base + "/usage?path=bulk/",
			served.base + "/usage?path=deep/&depth=2",
			served.base + "/path-patterns?path=bulk/",
			served.base + "/path-patterns?path=bulk/&read_large=true",
			served.base + "/path?path=a",
			served.base + "/path?path=deep",
			served.base + "/entries?path=deep",
			served.base + "/usage?path=deep",
			served.base + "/path-patterns?path=deep",
		} {
			status, body := served.call(http.MethodGet, target, "")
			if wrong := refusedRemote(status, body, served.id, inventory); wrong != "" {
				t.Errorf("GET %s = %d %s: %s", target, status, body, wrong)
			}
		}
	}

	for _, refusal := range []struct{ method, target, body, reason string }{
		{http.MethodGet, served.base + "/entries?path=a/&source=live", "", "live_read"},
		{http.MethodGet, served.base + "/usage?path=a/&source=live", "", "live_read"},
		{http.MethodGet, served.base + "/path-patterns?path=a/&source=live", "", "live_read"},
		{http.MethodPost, served.base + "/paths", `{"path": "bulk/", "refresh": false}`, "operation"},
		{http.MethodPost, served.base + "/inventories", `{}`, "operation"},
		{http.MethodPost, served.base + "/analysis", `{}`, "operation"},
	} {
		status, body := served.call(refusal.method, refusal.target, refusal.body)
		if status != http.StatusForbidden || !strings.Contains(body, `"code":"READ_ONLY"`) || !strings.Contains(body, `"reason":"`+refusal.reason+`"`) {
			t.Errorf("%s %s = %d %s, want READ_ONLY for the reason %s", refusal.method, refusal.target, status, body, refusal.reason)
		}
	}
	if requests := served.remote.requestCount() - served.unopened; requests != 0 {
		t.Errorf("a read-only server made %d requests of the object store, want none", requests)
	}
}

// TestAServerReadsAnObjectStore serves the same record from a server that
// is not read-only: each read the read-only server refuses reads the
// inventory in the store, and a key given without its final slash is
// decided there.
func TestAServerReadsAnObjectStore(t *testing.T) {
	served := newRemoteServer(t, false)
	for _, target := range []string{
		served.base + "/entries?path=a/",
		served.base + "/usage?path=bulk/",
		served.base + "/path-patterns?path=bulk/",
		served.base + "/path?path=deep",
	} {
		before := served.remote.requestCount()
		status, body := served.call(http.MethodGet, target, "")
		if status != http.StatusOK {
			t.Errorf("GET %s = %d %s, want it answered", target, status, body)
		}
		if served.remote.requestCount() == before {
			t.Errorf("GET %s made no request of the object store", target)
		}
		if strings.HasSuffix(target, "path=deep") && !strings.Contains(body, `"path":"deep/"`) {
			t.Errorf("GET %s = %s, want deep/ decided from the inventory", target, body)
		}
	}
}

// TestAReadOnlyServerGroupsNoFilesystemFromAnObjectStore groups the paths
// of a Filesystem whose inventory in use is kept in an object store: a
// server that is not read-only reads it there, and a read-only server
// refuses READ_ONLY for the reason remote_inventory, asking the store
// nothing, and answers the same query from the record's figures alone.
func TestAReadOnlyServerGroupsNoFilesystemFromAnObjectStore(t *testing.T) {
	ctx := t.Context()
	t.Setenv("AWS_CA_BUNDLE", "")
	home := Home(t.TempDir())
	backend, closeRecord, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	opened := v1Over(t, backend, home)
	created, root := opened.inventoryFilesystem(t)
	remote := serveSwathFixture(t, localDatasetAt(t, localFixture, root))
	if _, err := opened.register(ctx, created.ID, apiv1.CreatePathRequest{Path: "a.txt", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	id := storageIDOf(t, created)
	seedGroupInventory(t, backend, id, "s3://datasets/run/")
	query := fmt.Sprintf(`{"include":["groups"],"filter":{"storage_ids":[%q]},"group_by":["team"]}`, created.ID)
	before := remote.requestCount()
	if status, body := (served{handler: NewAPIHandler(backend)}).call(http.MethodPost, "/api/v1/paths/query", query); status != http.StatusOK || remote.requestCount() == before {
		t.Errorf("a grouped query on a server that is not read-only = %d %s, want it read from the store", status, body)
	}
	stored, err := opened.getStorage(ctx, created.ID)
	if err != nil || stored.InventoryID == nil {
		t.Fatalf("getStorage = %+v, %v", stored, err)
	}
	inventory := *stored.InventoryID
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}

	selected, err := OpenReadOnlyServer(ctx, home, server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = selected.Close() }()
	readOnly := served{handler: responsecheck.Handler(t, NewAPIHandler(selected.backend))}
	before = remote.requestCount()
	status, body := readOnly.call(http.MethodPost, "/api/v1/paths/query", query)
	if wrong := refusedRemote(status, body, id, inventory); wrong != "" {
		t.Errorf("a grouped query on a read-only server = %d %s: %s", status, body, wrong)
	}
	recorded := fmt.Sprintf(`{"include":["groups"],"filter":{"storage_ids":[%q]},"group_by":["team"],"group_figures":"record"}`, created.ID)
	if status, body := readOnly.call(http.MethodPost, "/api/v1/paths/query", recorded); status != http.StatusOK {
		t.Errorf("a grouped query of the record's figures = %d %s, want it answered", status, body)
	}
	if requests := remote.requestCount() - before; requests != 0 {
		t.Errorf("a read-only server made %d requests of the object store, want none", requests)
	}
}

// TestAReadOnlyBrowserAsksNoObjectStore asks the inventory browser of a
// read-only composition for a Bucket's inventory kept in an object store:
// acquiring it, rechecking it, and rechecking the listing a level cached
// from it, each refused READ_ONLY with the store asked nothing. With the
// inventory already open, as a browser that reads it would hold it, each
// is refused so too, before the store is asked whether it is still there.
func TestAReadOnlyBrowserAsksNoObjectStore(t *testing.T) {
	ctx := t.Context()
	home, id, remote := newRemoteRecord(t)
	store, _, err := sqlite.OpenReadOnly(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	record := composeReadOnly(store, home, "test", nil)
	defer func() { _ = record.close() }()
	browser := record.bucketChildren.inventories
	handle, attached, err := browser.handle(ctx, id)
	if err != nil || !attached {
		t.Fatalf("handle = %t, %v", attached, err)
	}
	source := bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket")

	refused := func(when string) {
		t.Helper()
		before := remote.requestCount()
		_, acquireErr := browser.acquire(ctx, source, id, handle)
		for _, err := range []error{acquireErr, browser.recheck(ctx, id, handle), record.bucketChildren.CheckInventoryListing(ctx, id, handle)} {
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeReadOnly || refusal.Details()["reason"] != "remote_inventory" {
				t.Errorf("%s: %v, want READ_ONLY for the reason remote_inventory", when, err)
			}
		}
		if requests := remote.requestCount() - before; requests != 0 {
			t.Errorf("%s: the store was asked %d requests, want none", when, requests)
		}
	}
	refused("nothing open")

	browser.localOnly = false
	lease, err := browser.acquire(ctx, source, id, handle)
	if err != nil {
		t.Fatal(err)
	}
	lease.release()
	browser.localOnly = true
	refused("the inventory open")
}

// TestAServerSaysNothingOfAStoreItCannotRead serves a record whose
// inventory is kept in an object store that refuses every request, saying
// why, then one that cannot be reached. Each read of the inventory fails as
// expected, and its answer names neither the inventory's location nor
// anything the store said; the record is still answered.
func TestAServerSaysNothingOfAStoreItCannotRead(t *testing.T) {
	served := newRemoteServer(t, false)
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	const denial = `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code>` +
		`<Message>User: arn:aws:iam::123456789012:user/fixture-reader is not authorized to perform: s3:GetObject on resource: arn:aws:s3:::datasets/run/manifest.json</Message>` +
		`<RequestId>FIXTUREREQUEST</RequestId></Error>`
	secrets := []string{"datasets", "123456789012", "arn:", "AccessDenied", "fixture-reader", "FIXTUREREQUEST", "fixture-access", "X-Amz", "127.0.0.1", "GetObject", "HeadObject", "operation error", "*"}
	unavailable := `"code":"UNAVAILABLE"`
	check := func(store string, reads map[string]string) {
		t.Helper()
		for target, want := range reads {
			status, body := served.call(http.MethodGet, served.base+target, "")
			if !strings.Contains(body, want) || (want == unavailable) != (status == http.StatusServiceUnavailable) {
				t.Errorf("%s: GET %s = %d %s, want %s", store, target, status, body, want)
			}
			for _, secret := range secrets {
				if strings.Contains(body, secret) {
					t.Errorf("%s: GET %s says %q: %s", store, target, secret, body)
				}
			}
		}
		if status, body := served.call(http.MethodGet, served.base, ""); status != http.StatusOK {
			t.Errorf("%s: getStorage = %d %s, want it answered from the record", store, status, body)
		}
	}
	cold := map[string]string{
		"/entries?path=a/":          unavailable,
		"/entries?path=a":           `"code":"INVALID_PATH"`,
		"/usage?path=bulk/":         unavailable,
		"/path-patterns?path=bulk/": unavailable,
	}

	served.remote.denyAll(denial, false)
	check("a store that refuses", cold)
	served.remote.denyAll("", false)
	served.remote.dropAll()
	check("a store that cannot be reached", cold)
}

// TestAServerSaysNothingOfAPartItCannotRead opens a remote inventory with
// a read, then has its store refuse every part, saying why: a usage
// report, which reads parts past the byte cache, fails UNAVAILABLE and
// names nothing the store said.
func TestAServerSaysNothingOfAPartItCannotRead(t *testing.T) {
	served := newRemoteServer(t, false)
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	if status, body := served.call(http.MethodGet, served.base+"/entries?path=a/", ""); status != http.StatusOK {
		t.Fatalf("entries = %d %s", status, body)
	}
	served.remote.denyAll(`<Error><Code>AccessDenied</Code><Message>arn:aws:iam::123456789012:user/fixture-reader on datasets/run/data/part.parquet</Message></Error>`, true)
	status, body := served.call(http.MethodGet, served.base+"/usage?path=bulk/&depth=2", "")
	if status != http.StatusServiceUnavailable || !strings.Contains(body, `"code":"UNAVAILABLE"`) {
		t.Errorf("usage with its parts refused = %d %s, want UNAVAILABLE", status, body)
	}
	for _, secret := range []string{"datasets", "123456789012", "arn:", "AccessDenied", "fixture-reader", "part.parquet", "*"} {
		if strings.Contains(body, secret) {
			t.Errorf("usage with its parts refused says %q: %s", secret, body)
		}
	}
}

// TestUnsupportedFeatureNamesNothingOfTheStore reports a feature the reader
// does not read, found under an error that quotes the store's request: the
// answer names the feature and the part, and nothing of the request.
func TestUnsupportedFeatureNamesNothingOfTheStore(t *testing.T) {
	cause := fmt.Errorf("GET https://datasets.s3.amazonaws.com/run/data/part-00000.parquet?X-Amz-Signature=abc for 123456789012: %w",
		&seekparquet.UnsupportedError{Code: "unsupported_encoding", Detail: "codec LZO in part data/part-00000.parquet"})
	unsupported, ok := unsupportedFeature(cause)
	if !ok {
		t.Fatal("the feature was not found")
	}
	message := unsupportedInventoryHandle(unsupported).Error()
	if !strings.Contains(message, "codec LZO") {
		t.Errorf("message = %q, want the feature named", message)
	}
	for _, secret := range []string{"datasets", "amazonaws", "X-Amz", "123456789012", "https://"} {
		if strings.Contains(message, secret) {
			t.Errorf("message says %q: %s", secret, message)
		}
	}
}

// heldPages holds, while hold is set, each page read of an inventory until
// release closes or the read ends: waiting counts the pages held now, and
// abandoned those whose read ended while held.
type heldPages struct {
	mu        sync.Mutex
	hold      bool
	release   chan struct{}
	waiting   int
	abandoned int
}

func (held *heldPages) setHolding(hold bool) {
	held.mu.Lock()
	defer held.mu.Unlock()
	held.hold = hold
}

func (held *heldPages) counts() (waiting, abandoned int) {
	held.mu.Lock()
	defer held.mu.Unlock()
	return held.waiting, held.abandoned
}

// wait holds one page read, while hold is set, until release closes or
// ctx ends, and then returns ctx's error.
func (held *heldPages) wait(ctx context.Context) error {
	held.mu.Lock()
	if !held.hold {
		held.mu.Unlock()
		return nil
	}
	held.waiting++
	held.mu.Unlock()
	defer func() {
		held.mu.Lock()
		held.waiting--
		held.mu.Unlock()
	}()

	select {
	case <-held.release:
		return nil
	case <-ctx.Done():
		held.mu.Lock()
		held.abandoned++
		held.mu.Unlock()
		return ctx.Err()
	}
}

// heldInventory is an inventory whose pages held holds.
type heldInventory struct {
	swathsource.Inventory
	held *heldPages
}

func (inventory heldInventory) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	if err := inventory.held.wait(ctx); err != nil {
		return listing.Page{}, err
	}
	return inventory.Inventory.Page(ctx, request)
}

// newLocalReadOnly serves read-only, as OpenReadOnlyServer does, a record
// whose Bucket uses an inventory kept on this machine, each page of which
// it reads through the heldPages it returns.
func newLocalReadOnly(t *testing.T) (served, *heldPages) {
	t.Helper()
	ctx := t.Context()
	home := Home(t.TempDir())
	backend, closeRecord, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	created := v1Over(t, backend, home).swathTestBucket(t, "fixture-bucket")
	seedGroupInventory(t, backend, storageIDOf(t, created), copySwathTestDataset(t, swathFixture(t, s3Fixture)))
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}

	store, _, err := sqlite.OpenReadOnly(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	record := composeReadOnly(store, home, "test", nil)
	held := &heldPages{release: make(chan struct{})}
	record.bucketChildren.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return heldInventory{Inventory: inventory, held: held}, err
	}
	selected := readOnlyServer(server.BuildStamp{Version: "test"}, record)
	t.Cleanup(func() { _ = selected.Close() })
	return served{handler: responsecheck.Handler(t, NewAPIHandler(selected.backend)), base: "/api/v1/storage/" + created.ID}, held
}

// TestAReadOnlyServerReadsInventoriesTwoAtATime holds every page read of
// an inventory and asks for twenty different pages of its entries at once:
// two read, sixteen wait for a turn and two are answered UNAVAILABLE at
// once, long before a wait for a turn would end. Once the reads go on,
// the eighteen that read or waited are answered.
func TestAReadOnlyServerReadsInventoriesTwoAtATime(t *testing.T) {
	served, held := newLocalReadOnly(t)
	held.setHolding(true)
	type answer struct {
		status int
		body   string
	}
	answers := make(chan answer)
	const asked = 20
	start := time.Now()
	for limit := range asked {
		go func() {
			status, body := served.call(http.MethodGet, fmt.Sprintf("%s/entries?path=a/&limit=%d", served.base, limit+1), "")
			answers <- answer{status, body}
		}()
	}

	timeout := time.After(30 * time.Second)
	for range asked - 2 - 16 {
		select {
		case got := <-answers:
			if got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, `"code":"UNAVAILABLE"`) {
				t.Errorf("a page past the bounds = %d %s, want UNAVAILABLE", got.status, got.body)
			}
		case <-timeout:
			t.Fatal("no page was refused while two read and sixteen waited")
		}
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("the pages past the bounds were refused after %v, want at once", waited)
	}
	untilTrue(t, func() bool { waiting, _ := held.counts(); return waiting == 2 }, "two pages held")

	held.setHolding(false)
	close(held.release)
	for range 2 + 16 {
		select {
		case got := <-answers:
			if got.status != http.StatusOK {
				t.Errorf("a page that read or waited = %d %s, want it answered", got.status, got.body)
			}
		case <-timeout:
			t.Fatal("the pages that read or waited were not answered")
		}
	}
}

// untilTrue waits for condition for at most ten seconds.
func untilTrue(t *testing.T, condition func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestAReadOnlyServerEndsAReadThatStalls serves, over HTTP, an inventory
// whose page reads stall, and asks for two pages, answers the server
// keeps, that hold both turns: once both are reading, each is ended at
// the server's read limit and answered UNAVAILABLE for it, every stalled
// read is given up, and a read asked then is admitted and answered.
func TestAReadOnlyServerEndsAReadThatStalls(t *testing.T) {
	previous := server.InventoryReadLimit
	server.InventoryReadLimit = 2 * time.Second
	t.Cleanup(func() { server.InventoryReadLimit = previous })
	served, held := newLocalReadOnly(t)
	address := served.listen(t)
	held.setHolding(true)

	type answer struct {
		status int
		body   string
	}
	answers := make(chan answer, 2)
	for _, path := range []string{"a/", "deep/"} {
		go func() {
			status, body := get(t.Context(), address, served.base+"/entries?path="+path)
			answers <- answer{status, body}
		}()
	}
	untilTrue(t, func() bool { waiting, _ := held.counts(); return waiting == 2 }, "both pages reading")
	for range 2 {
		select {
		case got := <-answers:
			if got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, "took longer than the 2 seconds") {
				t.Errorf("a stalled page = %d %s, want UNAVAILABLE for the read limit", got.status, got.body)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("a stalled read held its turn past the server's limit")
		}
	}
	untilTrue(t, func() bool {
		waiting, abandoned := held.counts()
		return waiting == 0 && abandoned >= 2
	}, "every stalled read given up")

	held.setHolding(false)
	if status, body := get(t.Context(), address, served.base+"/entries?path=a/&limit=3"); status != http.StatusOK {
		t.Errorf("a page asked once the stalled reads ended = %d %s, want it answered", status, body)
	}
}

// TestAReadOnlyServerEndsReadsNoOneWaitsFor serves, over HTTP, an
// inventory whose page reads are held, and has the clients of two reads
// give up once both are reading, holding both turns: each read they began
// is given up, and two reads asked then are admitted at once and answered.
func TestAReadOnlyServerEndsReadsNoOneWaitsFor(t *testing.T) {
	served, held := newLocalReadOnly(t)
	address := served.listen(t)
	held.setHolding(true)

	ctx, giveUp := context.WithCancel(t.Context())
	done := make(chan struct{}, 2)
	for _, path := range []string{"a/", "deep/"} {
		go func() {
			get(ctx, address, served.base+"/entries?path="+path)
			done <- struct{}{}
		}()
	}
	untilTrue(t, func() bool { waiting, _ := held.counts(); return waiting == 2 }, "both reads reading")
	giveUp()
	<-done
	<-done
	untilTrue(t, func() bool {
		waiting, abandoned := held.counts()
		return waiting == 0 && abandoned >= 2
	}, "every read given up")

	held.setHolding(false)
	start := time.Now()
	answered := make(chan int, 2)
	for _, path := range []string{"a/", "deep/"} {
		go func() {
			status, _ := get(t.Context(), address, served.base+"/entries?limit=4&path="+path)
			answered <- status
		}()
	}
	for range 2 {
		if status := <-answered; status != http.StatusOK {
			t.Errorf("a read asked once the others were given up = %d, want it answered", status)
		}
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("the reads asked then were answered after %v, want at once", waited)
	}
}

// TestAReadOnlyServiceReadsNothingLive asks the service of a read-only
// composition, below the handler that refuses such requests, for live
// reads of a Filesystem and a Bucket whose live listing is on: each is
// refused before a Bucket is opened, and so is a live refresh of a path
// of each by the composition's refresher, which reads them as the service
// does, with live listing off. Its Bucket children, asked for a page of
// the provider's listing, open none either.
func TestAReadOnlyServiceReadsNothingLive(t *testing.T) {
	ctx := t.Context()
	home := Home(t.TempDir())
	backend, closeRecord, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	opened := v1Over(t, backend, home)
	filesystem, _ := opened.inventoryFilesystemID(t)
	bucket := storageIDOf(t, opened.swathTestBucket(t, "fixture-bucket"))
	registered := map[extid.StorageID]string{filesystem: "a", bucket: "a/"}
	for id, path := range registered {
		if _, err := opened.register(ctx, id.String(), apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}

	store, _, err := sqlite.OpenRead(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	record := composeReadOnly(store, home, "test", nil)
	defer func() { _ = record.close() }()
	opens := 0
	openLive := record.bucketChildren.openLive
	record.reads().setOpenLive(func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error) {
		opens++
		return openLive(ctx, bucket, anonymous)
	})

	live := storage.EntrySourceLive
	for _, id := range []extid.StorageID{filesystem, bucket} {
		if _, err := record.explore.ListEntries(ctx, id, "", explore.EntriesRequest{Source: &live, Limit: 10}); err == nil {
			t.Errorf("a live page of %s was read", id)
		}
		if _, err := record.explore.SummarizeLive(ctx, id, "", explore.UsageQuery{}, time.Minute, false); err == nil {
			t.Errorf("the live usage of %s was read", id)
		}
		if _, _, err := record.explore.LivePathPatterns(ctx, id, "", time.Minute, false); err == nil {
			t.Errorf("the live patterns of %s were read", id)
		}
		var refusal *apierr.Error
		if _, err := record.refresher.RefreshPath(ctx, id, registered[id], storage.PathRefreshRequest{Source: &live}); !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryRequired || refusal.Details()["reason"] != "live_listing_off" {
			t.Errorf("a live refresh of %s = %v, want INVENTORY_REQUIRED for live_listing_off", id, err)
		}
	}
	if opens != 0 {
		t.Errorf("the service opened a Bucket live %d times, want none", opens)
	}

	stored, err := store.GetBucketByID(ctx, bucket.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openLive(ctx, stored, false); !errors.Is(err, server.ErrLiveReadOnly) {
		t.Errorf("opening the Bucket live = %v, want it refused", err)
	}
	if _, err := record.bucketChildren.ListBucketChildren(ctx, stored, explore.BucketChildrenRequest{ID: bucket, Limit: 10, Live: true}); err == nil {
		t.Error("the provider's listing of the Bucket was read")
	}
}

// TestAReadOnlyServerShowsNoHome serves read-only a record whose home
// holds the inventory a Filesystem has in use and which has an S3 Bucket
// read with an AWS profile, and asks it every GET of the contract, with
// the record's own IDs, its status view and a grouped query of its paths:
// no answer names the home or the profile, or has a member a read-only
// server shows as null (shownByAReadOnlyServer). A server that is not
// read-only shows the profile and the inventory's location for the same
// record.
func TestAReadOnlyServerShowsNoHome(t *testing.T) {
	record := newListerRecord(t)
	inventory, _ := record.completedListing(t)
	const profile = "lab-readonly-profile"
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region, AWSProfile: new(profile)})
	for _, target := range []string{"/api/v1/storage", "/api/v1/storage/archive", "/api/v1/storage/work", "/api/v1/inventories/" + inventory, "/api/v1/record"} {
		_, shown := record.serve(http.MethodGet, target, "")
		if len(shownByAReadOnlyServer(shown, profile)) == 0 {
			t.Fatalf("%s on a server that is not read-only shows nothing a read-only server leaves out: %v", target, shown)
		}
	}
	if status, got := record.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path": "data", "tags": {"team": "atlas"}, "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("register data = %d %v", status, got)
	}
	_, got := record.serve(http.MethodGet, "/api/v1/record", "")
	machine := got["own_machine"].(map[string]any)["slug"].(string)
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}

	selected, err := OpenReadOnlyServer(t.Context(), record.home, server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = selected.Close() }()
	handler := responsecheck.Handler(t, NewAPIHandler(selected.backend))
	answers := func(method, target, body string) {
		t.Helper()
		request := httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK && !strings.Contains(response.Body.String(), `"code":"READ_ONLY"`) {
			t.Errorf("%s %s = %d %s, want it answered or refused READ_ONLY", method, target, response.Code, response.Body)
		}
		if strings.Contains(response.Body.String(), string(record.home)) {
			t.Errorf("%s %s names the home: %s", method, target, response.Body)
		}
		var answer any
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatalf("%s %s: %v: %s", method, target, err, response.Body)
		}
		for _, shown := range shownByAReadOnlyServer(answer, profile) {
			t.Errorf("%s %s shows %s: %s", method, target, shown, response.Body)
		}
	}

	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"storage": "work", "inventory": inventory, "machine": machine, "cloud_account": "ca_none", "tag_key": "team", "path": "data", "uri": "s3://example-public/"}
	for path, item := range doc.Paths.Map() {
		if item.Get == nil {
			continue
		}
		target, query := path, url.Values{}
		for _, param := range append(append(openapi3.Parameters{}, item.Parameters...), item.Get.Parameters...) {
			p := param.Value
			if p.In != "path" && (p.In != "query" || !p.Required) {
				continue
			}
			value, known := values[p.Name]
			if !known {
				t.Fatalf("%s takes %s, which this test gives no value", item.Get.OperationID, p.Name)
			}
			if p.In == "path" {
				target = strings.ReplaceAll(target, "{"+p.Name+"}", value)
			} else {
				query.Set(p.Name, value)
			}
		}
		answers(http.MethodGet, "/api/v1"+target+"?"+query.Encode(), "")
	}
	answers(http.MethodGet, "/api/v1/record?view=status", "")
	answers(http.MethodGet, "/api/v1/storage/archive", "")
	answers(http.MethodGet, "/api/v1/storage/work/entries?path=data", "")
	answers(http.MethodPost, "/api/v1/paths/query", `{"include": ["items", "groups", "summary"], "filter": {"include_varve": true}, "group_by": ["team"]}`)
}

// shownByAReadOnlyServer names what answer, a decoded JSON answer, shows
// that a read-only server does not: a home_path or default_machine_slug
// that is not null, the AWS profile of a storage's settings, the location
// of an inventory, which is a path or a URI where the location of a GCS
// bucket is one word, and profile, the name of an AWS profile, anywhere.
func shownByAReadOnlyServer(answer any, profile string) []string {
	var shown []string
	switch answer := answer.(type) {
	case map[string]any:
		for name, value := range answer {
			text, isText := value.(string)
			switch {
			case value == nil:
			case name == "home_path" || name == "default_machine_slug" || name == "profile":
				shown = append(shown, fmt.Sprintf("%s %v", name, value))
			case name == "location" && isText && strings.ContainsAny(text, `/\`):
				shown = append(shown, "location "+text)
			}
			shown = append(shown, shownByAReadOnlyServer(value, profile)...)
		}
	case []any:
		for _, value := range answer {
			shown = append(shown, shownByAReadOnlyServer(value, profile)...)
		}
	case string:
		if strings.Contains(answer, profile) {
			shown = append(shown, "the profile "+profile)
		}
	}

	return shown
}

// TestAReadOnlyServerOpensNoRecordItWouldChange serves read-only a home
// whose record is an empty file, at schema version 0. The server refuses
// to open it, and the home is left as it was: no schema is created and no
// migration lock is taken.
func TestAReadOnlyServerOpensNoRecordItWouldChange(t *testing.T) {
	home := Home(t.TempDir())
	path := home.DatabasePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := homeFiles(t, home)

	selected, err := OpenReadOnlyServer(t.Context(), home, server.BuildStamp{Version: "test"}, nil)
	if err == nil {
		_ = selected.Close()
		t.Fatal("a read-only server opened a record at schema version 0")
	}
	if !strings.Contains(err.Error(), "without --read-only") {
		t.Errorf("error = %v, want it to say how to bring the record up to date", err)
	}
	if after := homeFiles(t, home); !maps.Equal(after, before) {
		t.Errorf("home files = %v, want them unchanged: %v", after, before)
	}
}
