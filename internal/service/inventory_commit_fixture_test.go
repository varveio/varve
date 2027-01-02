// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
)

// commitFixture is a record served in this process that has the Filesystem
// scratch of the machine sandbox, whose disk is a folder on this machine that
// the server never reads.
type commitFixture struct {
	sendFixture

	// listings reads what a location names, nil for the server's own reader.
	listings storage.ListingReader

	// uses prepares the use of an inventory, nil for the server's own.
	uses storage.InventoryUsePreparer

	// inPlace makes listing name a location, and no drop-off.
	inPlace bool
}

func newCommitFixture(t *testing.T) commitFixture {
	t.Helper()
	record := newWiredRecord(t)
	disk := t.TempDir()
	writeFile(t, filepath.Join(disk, "a", "f"), "hello")
	writeFile(t, filepath.Join(disk, "b"), "abc")
	added := mustCall(t, record.Handler, http.MethodPost, "/api/v1/machines", `{"slug": "sandbox"}`, http.StatusCreated)
	machine := added["machine"].(map[string]any)["id"].(string)
	added = mustCall(t, record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "scratch", "filesystem": {"path": `+swathtest.JSONFilesystemPath(disk)+`, "machine_id": "`+machine+`"}}`, http.StatusCreated)
	return commitFixture{sendFixture: sendFixture{record: record, disk: disk, id: added["storage"].(map[string]any)["id"].(string)}}
}

// call sends one request to handler, and answers the status and the body.
func call(ctx context.Context, t *testing.T, handler http.Handler, method, target, media, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if media != "" {
		request.Header.Set("Content-Type", media)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response.Code, swathtest.Decoded(t, response.Body.Bytes())
}

func mustCall(t *testing.T, handler http.Handler, method, target, body string, want int) map[string]any {
	t.Helper()
	media := "application/json"
	if method == http.MethodPatch {
		media = "application/merge-patch+json"
	}
	if body == "" {
		media = ""
	}
	status, answer := call(t.Context(), t, handler, method, target, media, body)
	if status != want {
		t.Fatalf("%s %s = %d %v, want %d", method, target, status, answer, want)
	}
	return answer
}

// namedListing is a listing as a commit names it: by the handle of a drop-off of
// a storage, or by location.
type namedListing struct {
	storage, handle, digest, location string

	// folder is where the files are when the client puts them there itself.
	folder string
}

// drop reserves a drop-off of the storage slug and puts the listing in folder
// there.
func (fixture commitFixture) drop(t *testing.T, slug, kind, origin, folder string) namedListing {
	t.Helper()
	made := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage/"+slug+"/drop-offs", `{"kind": "`+kind+`", "origin": "`+origin+`"}`, http.StatusCreated)
	at := namedListing{storage: slug, handle: made["handle"].(string)}
	at.folder, _ = made["put_at"].(string)
	if _, err := os.Stat(filepath.Join(folder, "manifest.json")); err == nil {
		at.digest = manifestDigest(t, folder)
	}
	for path, content := range folderBytes(t, folder) {
		name, err := filepath.Rel(folder, path)
		if err != nil {
			t.Fatal(err)
		}
		fixture.put(t, at, filepath.ToSlash(name), content)
	}
	return at
}

func (fixture commitFixture) put(t *testing.T, at namedListing, name, content string) {
	t.Helper()
	if at.folder != "" {
		writeFile(t, filepath.Join(at.folder, filepath.FromSlash(name)), content)
		return
	}
	status, answer := upload(t, fixture.record.Handler, at, name, content)
	if status != http.StatusOK {
		t.Fatalf("uploadDropOffFile %s = %d %v", name, status, answer)
	}
}

func upload(t *testing.T, handler http.Handler, at namedListing, name, content string) (int, map[string]any) {
	t.Helper()
	query := url.Values{"name": {name}}.Encode()
	return call(t.Context(), t, handler, http.MethodPut, "/api/v1/storage/"+at.storage+"/drop-offs/"+url.PathEscape(at.handle)+"/files?"+query, "application/octet-stream", content)
}

// commit asks handler to commit the listing at, with more members.
func commit(ctx context.Context, t *testing.T, handler http.Handler, at namedListing, more map[string]any) (int, map[string]any) {
	t.Helper()
	members := map[string]any{}
	for name, value := range map[string]string{"handle": at.handle, "location": at.location, "manifest_digest": at.digest} {
		if value != "" {
			members[name] = value
		}
	}
	maps.Copy(members, more)
	body, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	return call(ctx, t, handler, http.MethodPost, "/api/v1/storage/"+at.storage+"/inventories/commit", "application/json", string(body))
}

// committed is the inventory that handler answers, with created, to a commit. One
// that the commit created is waited for, and must complete.
func committed(t *testing.T, handler http.Handler, at namedListing, more map[string]any, created bool) map[string]any {
	t.Helper()
	inventory := started(t, handler, at, more, created)
	if !created {
		return inventory
	}
	inventory = ended(t, handler, inventory["id"].(string))
	if inventory["status"] != "completed" {
		t.Fatalf("the inventory committed ended as %v, want it completed", inventory)
	}
	return inventory
}

// started is the inventory that handler answers, with created, to a commit, as
// it is then.
func started(t *testing.T, handler http.Handler, at namedListing, more map[string]any, created bool) map[string]any {
	t.Helper()
	status, answer := commit(t.Context(), t, handler, at, more)
	want := http.StatusOK
	if created {
		want = http.StatusCreated
	}
	if status != want || answer["created"] != created {
		t.Fatalf("commitInventory = %d %v, want %d", status, answer, want)
	}
	return answer["inventory"].(map[string]any)
}

// ended reads the inventory id until its commit has ended.
func ended(t *testing.T, handler http.Handler, id string) map[string]any {
	t.Helper()
	return swathtest.WaitEnded(t, func(method, target, body string) (int, map[string]any) {
		return call(t.Context(), t, handler, method, target, "application/json", body)
	}, id)
}

// failed commits at with more members, checks that its inventory fails with the
// error code, of the whole details, and returns it. Nil details are any.
func failed(t *testing.T, handler http.Handler, at namedListing, more map[string]any, code string, details map[string]any) map[string]any {
	t.Helper()
	inventory := ended(t, handler, started(t, handler, at, more, true)["id"].(string))
	failure, _ := inventory["error"].(map[string]any)
	got, _ := failure["details"].(map[string]any)
	if inventory["status"] != "failed" || inventory["result"] != nil || inventory["in_use"] != false || failure["code"] != code || details != nil && !reflect.DeepEqual(got, details) {
		t.Fatalf("the inventory committed ended as %v, want it failed for %s %v", inventory, code, details)
	}
	return inventory
}

// wantRefusal checks a refusal's status, code and whole details.
func wantRefusal(t *testing.T, status int, answer map[string]any, wantStatus int, code string, details map[string]any) {
	t.Helper()
	failure, _ := answer["error"].(map[string]any)
	got, _ := failure["details"].(map[string]any)
	if status != wantStatus || failure["code"] != code || !maps.EqualFunc(got, details, func(a, b any) bool { return reflect.DeepEqual(a, b) }) {
		t.Fatalf("answer = %d %v, want %d %s %v", status, answer, wantStatus, code, details)
	}
}

// refused checks how handler refuses a commit of at, with more members.
func refused(t *testing.T, handler http.Handler, at namedListing, more map[string]any, wantStatus int, code string, details map[string]any) {
	t.Helper()
	status, answer := commit(t.Context(), t, handler, at, more)
	wantRefusal(t, status, answer, wantStatus, code, details)
}

// unused are the members of a commit that puts nothing in use.
var unused = map[string]any{"use": false}

var badHandleDetails = map[string]any{"field": "handle", "reason": "handle_not_valid"}

// useErrorOf is the reason of an inventory's use_error, "" for null.
func useErrorOf(inventory map[string]any) string {
	failure, _ := inventory["use_error"].(map[string]any)
	details, _ := failure["details"].(map[string]any)
	reason, _ := details["reason"].(string)
	return reason
}

// inventories are the IDs of those of the storage slug.
func (fixture commitFixture) inventories(t *testing.T, slug string) []string {
	t.Helper()
	page := mustCall(t, fixture.record.Handler, http.MethodGet, "/api/v1/inventories?storage="+slug, "", http.StatusOK)
	var ids []string
	for _, item := range page["items"].([]any) {
		ids = append(ids, item.(map[string]any)["id"].(string))
	}
	return ids
}

// dropOffFiles are the names of the files at the drop-offs, once what a
// request had removed is gone.
func (fixture commitFixture) dropOffFiles(t *testing.T) []string {
	t.Helper()
	if err := fixture.record.backend.DropOffs.(*dropoff.DropOffs).Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	var names []string
	top := filepath.Join(string(fixture.record.home), dropoff.FolderName)
	err := filepath.WalkDir(top, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if _, name, found := strings.Cut(filepath.ToSlash(path), "/files/"); found {
			names = append(names, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// left is every name in the folder of inventories of the storage id.
func (fixture commitFixture) left(t *testing.T, id string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(fixture.record.home.InventoriesDirectory(), id))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// folderReader reads the listing in folder for any location, as an object
// store's is read. The listing was made just now.
type folderReader struct{ folder string }

func (reader folderReader) ReadListing(ctx context.Context, _ string, binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error) {
	anyManifest := func(storage.ImportedListing) error { return nil }
	open := func() (*os.Root, error) { return os.OpenRoot(reader.folder) }
	read, err := listingread.New(nil, listingread.Options{}).ReadReceived(ctx, open, binding, anyManifest)
	if err != nil {
		return read, err
	}
	now := time.Now()
	read.Snapshot = []byte("pins")
	read.ListingStartedAt, read.ListingFinishedAt, read.PublishedAt = &now, &now, &now
	return read, check(read)
}

// pausedReader calls during as it reads a listing whose manifest passes check, so
// not in the read before a commit's answer.
type pausedReader struct {
	storage.ListingReader
	during func(ctx context.Context)
}

func (reader pausedReader) ReadListing(ctx context.Context, location string, binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error) {
	read, err := reader.ListingReader.ReadListing(ctx, location, binding, check)
	if err == nil {
		reader.during(ctx)
	}
	return read, err
}

// bothWays runs test for each way that a commit names a listing, over a record
// whose storage takes it.
func bothWays(t *testing.T, test func(t *testing.T, fixture commitFixture)) {
	t.Helper()
	t.Run("handle", func(t *testing.T) { test(t, newCommitFixture(t)) })
	t.Run("location", func(t *testing.T) {
		swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
		test(t, newLocationFixture(t))
	})
}

// listing is a listing to commit in the fixture's own way: put at a new
// drop-off, or at the location of that name.
func (fixture commitFixture) listing(t *testing.T, name string) namedListing {
	t.Helper()
	if fixture.inPlace {
		return inArchive("s3://datasets/" + name + "/")
	}
	return fixture.drop(t, "scratch", "upload", "client", fixture.list(t))
}

// whileRead is the fixture's API, which calls during as a commit reads its
// listing, after its answer.
func (fixture commitFixture) whileRead(t *testing.T, during func(ctx context.Context)) http.Handler {
	t.Helper()
	if fixture.inPlace {
		fixture.listings = pausedReader{listingread.New(fixture.record.store, listingread.Options{RecordHome: fixture.record.backend.Home}).Importer(), during}
	}
	return fixture.over(t, fixture.record.store, func(inbox storage.ListingInbox) storage.ListingInbox {
		return faultInbox{ListingInbox: inbox, copying: during}
	})
}

// wantNoCopy checks that commits left no file in the folder of the storage id.
func (fixture commitFixture) wantNoCopy(t *testing.T, id string) {
	t.Helper()
	if left := fixture.left(t, id); len(left) != 0 {
		t.Errorf("there are the files %q, want none", left)
	}
}

// wantNothing checks that a commit left no inventory of the storage slug, whose
// ID is id, and no copy.
func (fixture commitFixture) wantNothing(t *testing.T, slug, id string) {
	t.Helper()
	if ids, left := fixture.inventories(t, slug), fixture.left(t, id); len(ids)+len(left) != 0 {
		t.Errorf("there are the inventories %q and the files %q, want none", ids, left)
	}
}

// over is the fixture's API with its receiver writing to store, and with the
// inbox that shape makes of its own, when it is not nil.
func (fixture commitFixture) over(t *testing.T, store storage.InventoryReceiveStore, shape func(storage.ListingInbox) storage.ListingInbox) http.Handler {
	t.Helper()
	backend := fixture.record.backend
	backend.Receiver = fixture.receiver(store, shape)
	return responsecheck.Handler(t, NewAPIHandler(backend))
}

// receiver is the receiver of over.
func (fixture commitFixture) receiver(store storage.InventoryReceiveStore, shape func(storage.ListingInbox) storage.ListingInbox) *storage.InventoryReceiver {
	backend := fixture.record.backend
	reads := listingread.New(fixture.record.store, listingread.Options{RecordHome: backend.Home})
	inbox := reads.Inbox(backend.ListingHome, inventoriesDirectoryName)
	if shape != nil {
		inbox = shape(inbox)
	}
	files := swathlist.ListingFiles{InventoriesDirectory: Home(backend.ListingHome).InventoriesDirectory()}
	listings := fixture.listings
	if listings == nil {
		listings = reads.Importer()
	}
	uses := fixture.uses
	if uses == nil {
		uses = backend.Refresher
	}
	importer := storage.NewInventoryImporter(store, listings, uses, nil, nil)
	return storage.NewInventoryReceiver(importer, store, inbox, files, backend.Lister.(*storage.InventoryLister), backend.ListingHome, backend.Home)
}

// unprepared prepares no use of an inventory.
type unprepared struct{ storage.InventoryUsePreparer }

func (unprepared) PrepareAutomaticUse(context.Context, storage.UsableInventory, string) (storage.InventoryUse, error) {
	return storage.InventoryUse{}, errors.New("the listing could not be read then")
}

// usesAfter calls before as it prepares a use.
type usesAfter struct {
	storage.InventoryUsePreparer
	before func()
}

func (uses usesAfter) PrepareAutomaticUse(ctx context.Context, inventory storage.UsableInventory, location string) (storage.InventoryUse, error) {
	uses.before()
	return uses.InventoryUsePreparer.PrepareAutomaticUse(ctx, inventory, location)
}

// eventStore is the record of a commit during which other things happen. insert
// and settle run before the write they are named after, get before an inventory
// is read by its ID, and find before one is looked for by its handle or place.
// The error of each is the call's.
type eventStore struct {
	*sqlite.Store
	insert, settle, get, find func(ctx context.Context) error

	// lost is what the write of a row fails with once the row is written, and
	// settleLost the same of a settlement.
	lost, settleLost error

	// settled runs once a settlement is written.
	settled func()
}

// errLostAcknowledgement is the failure of a write whose commit was not
// acknowledged.
var errLostAcknowledgement = errors.New("the connection was lost before the commit was acknowledged")

// before is the error of event, which runs when there is one.
func before(ctx context.Context, event func(ctx context.Context) error) error {
	if event == nil {
		return nil
	}
	return event(ctx)
}

func (store eventStore) InsertCommit(ctx context.Context, row storage.PendingCommit) (storage.InventoryRecord, bool, error) {
	if err := before(ctx, store.insert); err != nil {
		return storage.InventoryRecord{}, false, err
	}
	recorded, created, err := store.Store.InsertCommit(ctx, row)
	if err == nil && store.lost != nil {
		return storage.InventoryRecord{}, false, store.lost
	}
	return recorded, created, err
}

func (store eventStore) SettleCommit(ctx context.Context, settlement storage.CommitSettlement, home string) (bool, []storage.ListingFiles, error) {
	if err := before(ctx, store.settle); err != nil {
		return false, nil, err
	}
	settled, dropped, err := store.Store.SettleCommit(ctx, settlement, home)
	if store.settled != nil {
		store.settled()
	}
	if err == nil && store.settleLost != nil {
		return false, nil, store.settleLost
	}
	return settled, dropped, err
}

func (store eventStore) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	if err := before(ctx, store.get); err != nil {
		return storage.InventoryRecord{}, err
	}
	return store.Store.GetInventoryRecord(ctx, id)
}

func (store eventStore) FindCommittedInventory(ctx context.Context, id extid.StorageID, commitKey string) (storage.InventoryRecord, bool, error) {
	if err := before(ctx, store.find); err != nil {
		return storage.InventoryRecord{}, false, err
	}
	return store.Store.FindCommittedInventory(ctx, id, commitKey)
}

func (store eventStore) FindExternalInventory(ctx context.Context, id extid.StorageID, location, manifestSHA256 string) (storage.InventoryRecord, bool, error) {
	if err := before(ctx, store.find); err != nil {
		return storage.InventoryRecord{}, false, err
	}
	return store.Store.FindExternalInventory(ctx, id, location, manifestSHA256)
}

// faultInbox gives each copy the functions that stand in for its reads and
// for its publication, and runs copying before its parts are copied. A nil one
// leaves the copy's own.
type faultInbox struct {
	storage.ListingInbox
	copying func(ctx context.Context)
	read    func(read func() (storage.ImportedListing, error)) (storage.ImportedListing, error)
	keep    func(id extid.Payload, keep func() error) error
}

func (inbox faultInbox) Copy(ctx context.Context, id extid.StorageID, drop storage.DropOff) (storage.CopiedListing, error) {
	copied, err := inbox.ListingInbox.Copy(ctx, id, drop)
	if err != nil {
		return nil, err
	}
	return faultCopy{CopiedListing: copied, inbox: inbox}, nil
}

type faultCopy struct {
	storage.CopiedListing
	inbox faultInbox
}

func (copied faultCopy) Read(ctx context.Context, binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error) {
	read := func() (storage.ImportedListing, error) { return copied.CopiedListing.Read(ctx, binding, check) }
	if copied.inbox.read == nil {
		return read()
	}
	return copied.inbox.read(read)
}

func (copied faultCopy) CopyParts(ctx context.Context, files []storage.ListedFile) error {
	if copied.inbox.copying != nil {
		copied.inbox.copying(ctx)
	}
	return copied.CopiedListing.CopyParts(ctx, files)
}

func (copied faultCopy) Keep(ctx context.Context, id extid.Payload) error {
	keep := func() error { return copied.CopiedListing.Keep(ctx, id) }
	if copied.inbox.keep == nil {
		return keep()
	}
	return copied.inbox.keep(id, keep)
}

// staged is the path of the one staging folder of the fixture's storage.
func (fixture commitFixture) staged(t *testing.T) string {
	t.Helper()
	for _, name := range fixture.left(t, fixture.id) {
		if strings.HasPrefix(name, ".received-") && !strings.HasSuffix(name, ".lock") {
			return filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id, name)
		}
	}
	t.Fatal("there is no staging folder")
	return ""
}

// putAside moves the one copy being made away, and returns the path it had.
func (fixture commitFixture) putAside(t *testing.T) string {
	t.Helper()
	copied := fixture.staged(t)
	if err := os.Rename(copied, copied+".aside"); err != nil {
		t.Error(err)
	}
	return copied
}

// holds checks that the storage scratch has the inventories ids, and that its
// folder has their copies, and no others.
func (fixture commitFixture) holds(t *testing.T, when string, ids ...string) {
	t.Helper()
	want := sortedFolders(ids)
	if recorded, copies := sortedFolders(fixture.inventories(t, "scratch")), sortedFolders(fixture.folders(t)); !slices.Equal(recorded, want) || !slices.Equal(copies, want) {
		t.Errorf("%s there are the inventories %q and the copies %q, want %q", when, recorded, copies, want)
	}
}
