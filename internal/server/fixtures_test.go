// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// The package's test fixtures. A test record is opened by
// openTestStore and composed here: testRecord (one Filesystem, work) and
// the records built on it (storageRecord, patchRecord, queryRecord),
// machineRecord (no storage yet, a made-up mount table) and diskRecord (a
// made-up mount table, with steps a test can run inside an add). Requests
// go through send or a client from clients, localClient or
// testLocalClient.

func TestMain(m *testing.M) {
	testtemp.Resolve()

	os.Exit(responsecheck.Main(m, false))
}

// openTestStore opens a new record in a temporary folder, closed when the
// test ends, and answers its store and its database file.
func openTestStore(t *testing.T) (*sqlite.Store, string) {
	t.Helper()
	database := filepath.Join(t.TempDir(), "db", "varve.db")
	store, err := sqlite.Open(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, database
}

// everyFolderIsAMount locates directory as the top of its own mount, so
// temporary test folders can be added as Filesystems.
func everyFolderIsAMount(_ context.Context, directory string) (mounts.Location, error) {
	return mounts.Location{Point: directory}, nil
}

// localMachine is the server's machine as the local disk shows it, with
// the host name hostname answers.
func localMachine(hostname func() (string, error)) storage.Machine {
	return storage.Machine{
		Files:     localfs.Inspector{},
		Locate:    everyFolderIsAMount,
		Markers:   localfs.MarkerDisk{Locate: localfs.PathMountLocator(everyFolderIsAMount)},
		MountTops: mounts.VisibleTops,
		Hostname:  hostname,
	}
}

func localExploreReaders() explore.Readers {
	return explore.Readers{
		Children: localfs.NewSource("test"),
		Roots:    localfs.MarkerDisk{Locate: localfs.PathMountLocator(everyFolderIsAMount)},
	}
}

// steppingClock is a clock for one test's requests, made one after
// another: each reading is a second after the one before, so each write
// is later than the last without waiting for the wall clock.
func steppingClock() func() time.Time {
	now := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	return func() time.Time {
		now = now.Add(time.Second)
		return now
	}
}

// testRecord is a real record in a temporary folder with one Filesystem,
// work, whose folder holds atlas/README.md and atlas/runs/42/result.txt.
type testRecord struct {
	backend Backend
	// store is the record's store, which backend reads, for writes the
	// API does not make.
	store    *sqlite.Store
	database string
	id       extid.StorageID
	root     string
	volumeID *storage.VolumeID
}

func newTestRecord(t *testing.T) testRecord {
	t.Helper()
	return newTestRecordWithClock(t, nil)
}

func newTestRecordWithClock(t *testing.T, now func() time.Time) testRecord {
	t.Helper()
	ctx := t.Context()

	store, database := openTestStore(t)
	service := teststorage.New(store, localMachine(os.Hostname), storage.Readers{}, now, nil)
	explorer := teststorage.NewExplore(store, localExploreReaders(), now)

	refresher := storage.NewRefresher(store, liveFilesystem{source: localfs.NewSource("test")}, service, nil)

	root := t.TempDir()
	for name, content := range map[string]string{
		"atlas/README.md":          "Atlas experiments.\n",
		"atlas/runs/42/result.txt": "recall 0.71\n",
	} {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	slug := "work"
	created, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: root, Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Resource.ID()

	return testRecord{
		backend:  Backend{Service: service, Explore: explorer, Store: store, Observer: refresher},
		store:    store,
		database: database,
		id:       id,
		root:     root,
		volumeID: created.Resource.Filesystem.VolumeID,
	}
}

// overSecret is a Backend over the record whose Service and Explore are
// given secret as their cursor secret, as a composer that configures the
// record's secret builds them, in place of the process's own.
func (record testRecord) overSecret(t *testing.T, secret []byte) Backend {
	t.Helper()
	service, err := storage.New(record.store, localMachine(os.Hostname), storage.Readers{Locations: storage.NoLocationLookup}, secret, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	readers := localExploreReaders()
	readers.Placement = service.Placement
	explorer, err := explore.New(record.store, readers, secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	return Backend{Service: service, Explore: explorer, Store: record.store}
}

// liveFilesystem reads a Filesystem live, as the candidate binary does.
type liveFilesystem struct {
	storage.RefreshResolver
	source *localfs.Source
}

func (resolver liveFilesystem) Resolve(_ context.Context, _ extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	locator, ok := binding.FilesystemLocator()
	if !ok {
		return nil, errors.New("not a Filesystem")
	}
	return resolver.source.Bind(locator)
}

func (liveFilesystem) ResolveInventory(context.Context, extid.StorageID, storage.RefreshBinding, storage.InventoryHandleRecord) (observation.MultiSource, error) {
	return nil, apierr.New(apierr.CodeCapabilityUnavailable, "inventory refresh is unavailable", nil)
}

// clients serves handler through the generated client in process and over
// a real HTTP listener.
func clients(t *testing.T, handler http.Handler) map[string]*apiv1.ClientWithResponses {
	t.Helper()

	handler = responsecheck.Handler(t, handler)
	local, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	listener := httptest.NewServer(handler)
	t.Cleanup(listener.Close)
	remote, err := apiclient.Remote(listener.URL+"/api/v1", listener.Client())
	if err != nil {
		t.Fatal(err)
	}

	return map[string]*apiv1.ClientWithResponses{"local": local, "http": remote}
}

func wantFailure(t *testing.T, err error, code apierr.Code, status int) *apierr.Error {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != code || failure.HTTPStatus() != status {
		t.Fatalf("want %d %s, got %v", status, code, err)
	}
	return failure
}

func sameJSON(t *testing.T, got, want any) bool {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	return string(gotJSON) == string(wantJSON)
}

func getPath(t *testing.T, client *apiv1.ClientWithResponses, path string) apiv1.Path {
	t.Helper()
	shown, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	return *shown.JSON200
}

// addTestBucket adds bucket through the v1 add, as createStorage does, and
// returns its ID.
func addTestBucket(t *testing.T, service *storage.Service, bucket storage.NewBucket) extid.StorageID {
	t.Helper()
	resource, _, err := service.AddBucket(t.Context(), bucket)
	if err != nil {
		t.Fatal(err)
	}

	return resource.ID()
}

// storageRecord is the test record with three Buckets beside work: the S3
// bucket archive of the cloud account lab-aws, the GCS bucket results and
// the Azure container images.
type storageRecord struct {
	testRecord
	account string
}

func newStorageRecord(t *testing.T) storageRecord {
	t.Helper()
	ctx := t.Context()
	record := newTestRecord(t)
	service := record.backend.Service

	accountSlug, profile := "lab-aws", "lab-readonly"
	account, _, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "Lab AWS", Slug: &accountSlug, Provider: storage.CloudProviderAWS, AWS: true, AWSProfile: &profile})
	if err != nil {
		t.Fatal(err)
	}
	archive, region := "archive", "eu-west-1"
	location, locationType := "us", "multi-region"
	eastus, kind, redundancy := "eastus", "StorageV2", "LRS"
	for _, bucket := range []storage.NewBucket{
		{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &archive, Options: map[string]string{storage.OptionRegion: region}, CloudAccount: &account.ID},
		{Provider: storage.BucketProviderGCS, Name: "results", Pricing: storage.BucketPricing{Location: &location, LocationType: &locationType}},
		{Provider: storage.BucketProviderAzure, Name: "images", Namespace: "mediastore", Pricing: storage.BucketPricing{Region: &eastus, AccountKind: &kind, Redundancy: &redundancy}},
	} {
		addTestBucket(t, service, bucket)
	}

	return storageRecord{testRecord: record, account: extid.ID{Type: extid.CloudAccount, Payload: account.ID}.String()}
}

// jsonText is value encoded as JSON.
func jsonText(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// wantJSON fails unless value encodes as want, compared as JSON values.
func wantJSON(t *testing.T, value any, want string) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var got, expected any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !sameJSON(t, got, expected) {
		t.Fatalf("got\n%s\nwant\n%s", data, want)
	}
}

// slugOf is a storage's slug, "" for a Filesystem that has none.
func slugOf(storage apiv1.Storage) string {
	if storage.Slug == nil {
		return ""
	}

	return *storage.Slug
}

func filesystemSettings(t *testing.T, st apiv1.Storage) apiv1.FilesystemSettings {
	t.Helper()
	if st.Filesystem == nil {
		t.Fatalf("storage %s has no filesystem settings", st.ID)
	}
	return *st.Filesystem
}

// patchRecord is the storage record of newStorageRecord, Filesystem work
// and Buckets archive, results and images, served by one handler.
type patchRecord struct {
	storageRecord
	handler http.Handler
}

func newPatchRecord(t *testing.T) patchRecord {
	t.Helper()
	record := newStorageRecord(t)

	return patchRecord{storageRecord: record, handler: NewHandler(record.backend)}
}

// serve sends one request and answers the status and the decoded body.
func (record patchRecord) serve(t *testing.T, method, target, body string) (int, map[string]any) {
	t.Helper()
	return serveJSON(t, record.handler, method, target, body)
}

func testLocalClient(t *testing.T, handler http.Handler) *apiv1.ClientWithResponses {
	t.Helper()
	client, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// queryRecord is a test record served by the real handler, with helpers
// that speak the wire.
type queryRecord struct {
	testRecord
	handler http.Handler
}

func newQueryRecord(t *testing.T) queryRecord {
	t.Helper()
	record := newTestRecord(t)
	return queryRecord{testRecord: record, handler: responsecheck.Handler(t, NewHandler(record.backend))}
}

// call sends one request and returns its status and body.
func (record queryRecord) call(t *testing.T, method, target, body string) (int, []byte) {
	t.Helper()
	response := send(t, record.handler, method, target, body)
	return response.Code, response.Body.Bytes()
}

// send serves one request through handler. A body is sent as JSON, and as
// a JSON merge patch to a PATCH; an empty body is no body.
func send(t *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), method, target, http.NoBody)
	if body != "" {
		request = httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if method == http.MethodPatch {
			request.Header.Set("Content-Type", "application/merge-patch+json")
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

// serveJSON is send, answering the status and the body decoded as a JSON
// object; it fails the test when the body is not one.
func serveJSON(t *testing.T, handler http.Handler, method, target, body string) (int, map[string]any) {
	t.Helper()
	response := send(t, handler, method, target, body)
	var decoded map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("%s %s: %s: %v", method, target, response.Body, err)
	}
	return response.Code, decoded
}

// register registers path in storageParam with body's other members.
func (record queryRecord) register(t *testing.T, storageParam, path, members string) {
	t.Helper()
	body := fmt.Sprintf(`{"path":%q%s}`, path, members)
	status, answer := record.call(t, http.MethodPost, "/api/v1/storage/"+storageParam+"/paths", body)
	if status != http.StatusCreated {
		t.Fatalf("register %s = %d %s", path, status, answer)
	}
}

// query answers a queryPaths body that must succeed.
func (record queryRecord) query(t *testing.T, body string) apiv1.PathQueryResult {
	t.Helper()
	status, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", body)
	var result apiv1.PathQueryResult
	if status != http.StatusOK || json.Unmarshal(answer, &result) != nil {
		t.Fatalf("query %s = %d %s", body, status, answer)
	}
	return result
}

// refused checks that a request fails with code and the details named.
func (record queryRecord) refused(t *testing.T, method, target, body string, code apierr.Code, details map[string]any) {
	t.Helper()
	status, answer := record.call(t, method, target, body)
	var envelope apiv1.Error
	if err := json.Unmarshal(answer, &envelope); err != nil || status != apierr.New(code, "", nil).HTTPStatus() || envelope.Error.Code != apiv1.ErrorCode(code) {
		t.Fatalf("%s = %d %s, want %s", body, status, answer, code)
	}
	for key, want := range details {
		if envelope.Error.Details[key] != want {
			t.Fatalf("%s details = %v, want %s=%v", body, envelope.Error.Details, key, want)
		}
	}
}

func paths(result apiv1.PathQueryResult) string {
	listed := []string{}
	for _, item := range result.Items {
		listed = append(listed, item.Path)
	}
	return strings.Join(listed, ",")
}

// testHome is the home the test record reports; nothing is written there.
const testHome = "/home/dana/.varveio"

// testBuild is the stamp of the test record's server, and wantTestServer
// the server member getRecord answers for it.
var testBuild = BuildStamp{Version: "1.4.2", Commit: "2f36aba415cc", Date: "2026-11-20T10:00:00+02:00"}

func wantTestServer(t *testing.T) string {
	t.Helper()
	return `{"name": "varve", "version": "1.4.2", "commit": "2f36aba415cc", "built_at": "2026-11-20T08:00:00.000000000Z", "api_version": "2.0.0", "features": ` + wantRecordFeatures(t) + `, "read_only": false, "default_bucket_reader": "server", "drop_offs": []}`
}

// machineRecord is a real record in a temporary folder with no machine
// yet, on a host named Lab-Box, whose mount table is entries.
type machineRecord struct {
	backend Backend
	// store is the record's store, which backend reads, for writes the
	// API does not make.
	store    *sqlite.Store
	database string
	entries  []mounts.Entry
}

func newMachineRecord(t *testing.T) *machineRecord {
	t.Helper()
	return newMachineRecordOn(t, "Lab-Box")
}

// newMachineRecordOn is newMachineRecord on a machine whose host name is
// host.
func newMachineRecordOn(t *testing.T, host string) *machineRecord {
	t.Helper()
	store, database := openTestStore(t)
	service := teststorage.New(store, localMachine(func() (string, error) { return host, nil }), storage.Readers{}, nil, nil)

	record := &machineRecord{store: store, database: database}
	record.backend = Backend{
		Build:   testBuild,
		Service: service,
		Explore: teststorage.NewExplore(store, explore.Readers{}, nil),
		Store:   store,
		Home:    testHome,
		Mounts:  func(context.Context) ([]mounts.Entry, error) { return record.entries, nil },
	}
	return record
}

// addFilesystem adds a Filesystem slug over a new temporary folder, which
// creates the record's machine when it has none.
func (record *machineRecord) addFilesystem(t *testing.T, slug string) (string, string) {
	t.Helper()
	root := t.TempDir()
	created, err := record.backend.Service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: root, Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	return created.Resource.ID().String(), filepath.ToSlash(root)
}

// exec writes the record directly, for a state no operation of the
// contract makes, such as one of Varve's own tags.
func (record *machineRecord) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", record.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// addOtherMachine records a machine slug that is not the server's, as
// addMachine does.
func (record *machineRecord) addOtherMachine(t *testing.T, slug string) {
	t.Helper()
	if _, _, err := record.backend.Service.AddMachine(t.Context(), storage.NewMachine{Slug: slug}); err != nil {
		t.Fatal(err)
	}
}

func (record *machineRecord) client(t *testing.T) *apiv1.ClientWithResponses {
	t.Helper()
	client := localClient(t, record.backend)
	return client
}

func wantRecordFeatures(t *testing.T) string {
	t.Helper()
	features := []string{"live.s3", "live.gcs", "live.azure_blob", "live.vercel_blob", "inventory.create", "query.groups"}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" || storagepath.NativeWindows {
		features = append(features, "live.filesystem")
	}
	return jsonText(t, features)
}

// localClient serves backend in process.
func localClient(t *testing.T, backend Backend) *apiv1.ClientWithResponses {
	t.Helper()
	client, err := apiclient.Local(responsecheck.Handler(t, NewHandler(backend)))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func wantDetails(t *testing.T, err error, code apierr.Code, status int, details string) {
	t.Helper()
	failure := wantFailure(t, err, code, status)
	wantJSON(t, failure.Details(), details)
}

func wantFailureDetails(t *testing.T, failure *apierr.Error, want map[string]any) {
	t.Helper()
	if !sameJSON(t, failure.Details(), want) {
		t.Fatalf("details = %v, want %v", failure.Details(), want)
	}
}

// diskRecord is a record on a machine whose mount table is made up: each
// folder in tops is the top of a mount, and any other folder is on the
// mount of the deepest top above it, or on / when none is. Markers are
// read and written on the real disk, by the server's own marker reader, so
// a test makes and inspects real .varveio-fs files at the tops.
type diskRecord struct {
	handler  http.Handler
	database string
	dir      string
	tops     map[string]bool
	creates  *markerCreates
	adds     *pausedAdds
}

// pausedAdds is the record's store with steps run during an add: after,
// once each Filesystem add has committed and before the add does anything
// more; ownFolders, as the server's registration of Varve's own folders
// after each add; and published, after each first observation the add's
// folder gets is published and before the add answers.
type pausedAdds struct {
	*sqlite.Store
	after      func()
	ownFolders func(context.Context, extid.StorageID)
	published  func()
}

func (store *pausedAdds) AddFilesystem(ctx context.Context, addition storage.FilesystemAddition) (storage.FilesystemAdded, error) {
	added, err := store.Store.AddFilesystem(ctx, addition)
	if err == nil && store.after != nil {
		store.after()
	}

	return added, err
}

func (store *pausedAdds) PublishRegistrationObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	published, err := store.Store.PublishRegistrationObservation(ctx, id, path, claim, record, replace)
	if err == nil && published && store.published != nil {
		store.published()
	}

	return published, err
}

// PublishPassedOverObservation runs published after a passed-over first
// observation writes, matching PublishRegistrationObservation.
func (store *pausedAdds) PublishPassedOverObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	published, err := store.Store.PublishPassedOverObservation(ctx, id, path, claim, record, replace)
	if err == nil && published && store.published != nil {
		store.published()
	}

	return published, err
}

// filesystemAdded runs ownFolders, when the test set it.
func (store *pausedAdds) filesystemAdded(ctx context.Context, id extid.StorageID) {
	if store.ownFolders != nil {
		store.ownFolders(ctx, id)
	}
}

// markerCreates stands in front of the marker reader and writer: fail
// refuses every creation with an error, as a read-only mount does, before
// runs just before one, and afterRead runs just after each read of the top
// of a mount.
type markerCreates struct {
	fail      error
	before    func(directory string)
	afterRead func(directory string)

	// volumeID substitutes a known identity for the host probe's result, and
	// noVolumeID none, as of a volume that has none.
	volumeID   *storage.VolumeID
	noVolumeID bool
}

// stagedDisk is the server's marker reader and writer with markerCreates in
// front of its writes.
type stagedDisk struct {
	localfs.MarkerDisk
	creates *markerCreates
}

func (disk stagedDisk) ReadTop(ctx context.Context, directory string) (storage.TopMarker, error) {
	top, err := disk.MarkerDisk.ReadTop(ctx, directory)
	if err == nil && top.Top() && (disk.creates.volumeID != nil || disk.creates.noVolumeID) {
		top.VolumeID = disk.creates.volumeID
	}
	if disk.creates.afterRead != nil {
		disk.creates.afterRead(directory)
	}

	return top, err
}

func (disk stagedDisk) CreateMarker(ctx context.Context, directory, mount, id string) (storage.TopMarker, error) {
	if disk.creates.fail != nil {
		return storage.TopMarker{}, disk.creates.fail
	}
	if disk.creates.before != nil {
		disk.creates.before(directory)
	}

	return disk.MarkerDisk.CreateMarker(ctx, directory, mount, id)
}

func newDiskRecord(t *testing.T, tops ...string) diskRecord {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, database := openTestStore(t)

	record := diskRecord{dir: dir, database: database, tops: map[string]bool{}, creates: &markerCreates{}, adds: &pausedAdds{Store: store}}
	for _, top := range tops {
		record.mount(t, top)
	}
	locate := func(_ context.Context, directory string) (mounts.Location, error) {
		return record.locate(directory), nil
	}
	markers := stagedDisk{
		MarkerDisk: localfs.MarkerDisk{Locate: func(ctx context.Context, _ *os.File, directory string) (mounts.Location, error) {
			return locate(ctx, directory)
		}},
		creates: record.creates,
	}
	service := teststorage.New(record.adds, storage.Machine{
		Files:   localfs.Inspector{},
		Locate:  locate,
		Markers: markers,
	}, storage.Readers{}, nil, nil)
	explorer := teststorage.NewExplore(record.adds, explore.Readers{Children: localfs.NewSource("test"), Roots: markers}, nil)

	refresher := storage.NewRefresher(record.adds, liveFilesystem{source: localfs.NewSource("test")}, service, nil)
	record.handler = responsecheck.Handler(t, NewHandler(Backend{Service: service, Explore: explorer, Store: store, Observer: refresher, FilesystemAdded: record.adds.filesystemAdded}))

	return record
}

// mount makes the folder name of the test directory, and the top of a
// mount.
func (record diskRecord) mount(t *testing.T, name string) string {
	t.Helper()
	top := record.path(t, name)
	record.tops[top] = true
	return top
}

// unmount makes a top an ordinary folder of the mount above it.
func (record diskRecord) unmount(name string) {
	delete(record.tops, filepath.Join(record.dir, name))
}

// path makes the folder name of the test directory and returns its
// absolute path.
func (record diskRecord) path(t *testing.T, name string) string {
	t.Helper()
	folder := filepath.Join(record.dir, name)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	return folder
}

// diskTestURI gives the expected URI of a local disk fixture.
func diskTestURI(path string) string {
	wirePath := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" {
		wirePath = "/" + wirePath
	}
	return (&url.URL{Scheme: "file", Path: wirePath}).String()
}

// locate is the made-up mount table's answer for directory: the root of
// its drive, "/" on Unix, unless a top holds it.
func (record diskRecord) locate(directory string) mounts.Location {
	point := filepath.VolumeName(directory) + string(filepath.Separator)
	for top := range record.tops {
		if (directory == top || strings.HasPrefix(directory, top+string(filepath.Separator))) && len(top) > len(point) {
			point = top
		}
	}
	inside := strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(directory, point)), "/")

	return mounts.Location{Point: point, Path: inside, Mount: "mount:" + point}
}

// serve sends one request and answers the status and the decoded body.
func (record diskRecord) serve(t *testing.T, method, target, body string) (int, map[string]any) {
	t.Helper()
	return serveJSON(t, record.handler, method, target, body)
}

func body(members string) string {
	return "{" + members + "}"
}

func folder(path string, more ...string) string {
	members := append([]string{`"path": ` + quote(path)}, more...)
	return `"filesystem": {` + strings.Join(members, ", ") + `}`
}

func quote(text string) string {
	data, _ := json.Marshal(text)
	return string(data)
}

// storageOf is the storage of an answer of createStorage.
func storageOf(answer map[string]any) map[string]any {
	stored, _ := answer["storage"].(map[string]any)
	return stored
}

func serveRequest(t *testing.T, method, target, body string) (*httptest.ResponseRecorder, apiv1.Error) {
	t.Helper()

	contentType := ""
	if body != "" {
		contentType = "application/json"
	}
	return serveTyped(t, method, target, contentType, body)
}

func serveTyped(t *testing.T, method, target, contentType, body string) (*httptest.ResponseRecorder, apiv1.Error) {
	t.Helper()

	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response := httptest.NewRecorder()
	NewHandler(Backend{}).ServeHTTP(response, request)

	var envelope apiv1.Error
	if response.Code >= 400 && method != http.MethodHead {
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s %s: error body: %v: %s", method, target, err, response.Body)
		}
	}

	return response, envelope
}

func values(pairs ...string) url.Values {
	query := url.Values{}
	for index := 0; index < len(pairs); index += 2 {
		query.Set(pairs[index], pairs[index+1])
	}
	return query
}

// writeTree writes each file under root with its content, making folders.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func entryNames(page *apiv1.EntryPage) []string {
	names := []string{}
	for _, item := range page.Items {
		names = append(names, item.DisplayName)
	}
	return names
}

// until waits for condition, checked under no lock of the test's own, for
// at most five seconds.
func until(t *testing.T, condition func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// applyBatch sends a batch body as the wire carries it.
func applyBatch(t *testing.T, client *apiv1.ClientWithResponses, storageParam, body string) (*apiv1.ApplyPathBatchResponse, error) {
	t.Helper()
	return client.ApplyPathBatchWithBodyWithResponse(t.Context(), storageParam, "application/json", strings.NewReader(body))
}

// applied answers a batch the handler accepted.
func applied(t *testing.T, client *apiv1.ClientWithResponses, storageParam, body string) apiv1.PathBatchResult {
	t.Helper()
	response, err := applyBatch(t, client, storageParam, body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusOK || response.JSON200 == nil {
		t.Fatalf("batch = %d %s", response.StatusCode(), response.Body)
	}
	return *response.JSON200
}

// statuses is each item's status and error code, in the answer's order.
func statuses(result apiv1.PathBatchResult) string {
	var got []string
	for _, item := range result.Items {
		status := item.Path + "=" + string(item.Status)
		if item.Error != nil {
			status += ":" + string(item.Error.Code)
		}
		got = append(got, status)
	}
	return strings.Join(got, " ")
}

// recordOf is every registered path of work as listPaths answers it: rows,
// tags, attributes, descriptions, observations and times.
func recordOf(t *testing.T, client *apiv1.ClientWithResponses) string {
	t.Helper()
	limit := 1000
	page, err := client.ListPathsWithResponse(t.Context(), "work", &apiv1.ListPathsParams{Limit: &limit})
	if err != nil || page.JSON200 == nil {
		t.Fatalf("listPaths = %v", err)
	}
	return string(page.Body)
}

func patchPath(t *testing.T, client *apiv1.ClientWithResponses, storageParam, path, body string) (*apiv1.UpdatePathResponse, error) {
	t.Helper()
	return client.UpdatePathWithBodyWithResponse(t.Context(), storageParam, &apiv1.UpdatePathParams{Path: path}, mergePatch, strings.NewReader(body))
}

// patched answers a patch the handler accepted.
func patched(t *testing.T, client *apiv1.ClientWithResponses, storageParam, path, body string) apiv1.PathWriteResult {
	t.Helper()
	response, err := patchPath(t, client, storageParam, path, body)
	return wantPatched(t, response, err)
}

func wantPatched(t *testing.T, response *apiv1.UpdatePathResponse, err error) apiv1.PathWriteResult {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusOK || response.JSON200 == nil {
		t.Fatalf("patch = %d %s", response.StatusCode(), response.Body)
	}
	return *response.JSON200
}

func denyMarkerCreation(t *testing.T, record diskRecord, directory string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		record.creates.fail = syscall.EROFS
		return
	}

	// Deny FILE_ADD_FILE on this scratch root while retaining traversal,
	// so the real marker adapter reaches the attempted write.
	run := func(args ...string) {
		t.Helper()
		if output, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
			t.Fatalf("icacls: %v: %s", err, output)
		}
	}
	const everyone = "*S-1-1-0"
	run(directory, "/deny", everyone+":(WD)")
	t.Cleanup(func() { run(directory, "/remove:d", everyone) })

	probe, err := os.OpenFile(filepath.Join(directory, "write-probe"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		probe.Close()
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("creating a file in the denied directory = %v, want permission denied", err)
	}
}
