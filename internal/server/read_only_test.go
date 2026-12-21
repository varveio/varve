// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/wire"
)

// TestReadOnlyClassifiesEveryOperation holds readOnlyAnswers to the
// contract: each operation is on it, answered or refused, and it names
// no operation the contract does not have. Each operation answered is a
// GET, but for the queries named that read with a POST.
func TestReadOnlyClassifiesEveryOperation(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	inContract := map[string]bool{}
	posts := map[string]string{}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			inContract[op.OperationID] = true
			answered, ok := readOnlyAnswers[op.OperationID]
			if !ok {
				t.Errorf("%s is neither answered nor refused by a read-only server: add it to readOnlyAnswers", op.OperationID)
			}
			if !answered || method == http.MethodGet {
				continue
			}
			if method == http.MethodPost && readOnlyPosts["POST /api/v1"+path] == op.OperationID {
				posts["POST /api/v1"+path] = op.OperationID
				continue
			}
			t.Errorf("a read-only server answers %s, a %s that is not a query that reads", op.OperationID, method)
		}
	}
	if !maps.Equal(posts, readOnlyPosts) {
		t.Errorf("readOnlyPosts = %v, want the answered queries that read with a POST, %v", readOnlyPosts, posts)
	}
	for operation := range readOnlyAnswers {
		if !inContract[operation] {
			t.Errorf("readOnlyAnswers names %s, which the contract does not have", operation)
		}
	}
}

// TestReadOnlyCoversEverySource finds, by reflection, each field of a
// Source in the request of every operation a read-only server answers,
// and asks readsLive about the request with that field live: each must be
// a live read, so a new read that takes a source is not answered live.
func TestReadOnlyCoversEverySource(t *testing.T) {
	operations := reflect.TypeFor[apiv1.StrictServerInterface]()
	sources := 0
	for method := range operations.Methods() {
		if !readOnlyAnswers[strings.ToLower(method.Name[:1])+method.Name[1:]] {
			continue
		}
		request := reflect.New(method.Type.In(1)).Elem()
		for _, path := range sourceFields(request.Type(), nil) {
			sources++
			asked := reflect.New(request.Type()).Elem()
			setLive(asked, path)
			if !readsLive(asked.Interface()) {
				t.Errorf("%s with %v live is answered: readsLive does not read that source", method.Name, path)
			}
		}
	}
	if sources == 0 {
		t.Fatal("no answered operation takes a source")
	}
}

var sourceType = reflect.TypeFor[apiv1.Source]()

// sourceFields are the index paths of the fields of a Source, or of a
// pointer to one, within the struct typ, through its structs and pointers
// to structs.
func sourceFields(typ reflect.Type, at []int) [][]int {
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ == sourceType {
		return [][]int{slices.Clone(at)}
	}
	if typ.Kind() != reflect.Struct {
		return nil
	}
	var paths [][]int
	for i := range typ.NumField() {
		paths = append(paths, sourceFields(typ.Field(i).Type, append(at, i))...)
	}
	return paths
}

// setLive sets the Source at path within value to live, allocating each
// pointer on the way.
func setLive(value reflect.Value, path []int) {
	for _, i := range path {
		if value.Kind() == reflect.Pointer {
			if value.IsNil() {
				value.Set(reflect.New(value.Type().Elem()))
			}
			value = value.Elem()
		}
		value = value.Field(i)
	}
	if value.Kind() == reflect.Pointer {
		value.Set(reflect.New(sourceType))
		value = value.Elem()
	}
	value.Set(reflect.ValueOf(apiv1.SourceLive))
}

// TestReadOnlyShowsEveryAnswerItsOwnWay finds, by reflection, the body
// of the 200 answer of every operation a read-only server answers, and
// each that holds, at any depth, a type with a member a read-only server
// does not show (readOnlyShown) must have its case in readOnlyAnswer: a
// new read that answers with a storage, an inventory or the record is
// not passed through as any other server shows it. The cases are read
// from the source of readOnlyAnswer, since a type switch has no other
// list. A union's content is not typed, so one that held such a type
// would not be found here.
func TestReadOnlyShowsEveryAnswerItsOwnWay(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "read_only.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		function, ok := node.(*ast.FuncDecl)
		if !ok || function.Name.Name != "readOnlyAnswer" {
			return true
		}
		ast.Inspect(function, func(node ast.Node) bool {
			clause, ok := node.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, expression := range clause.List {
				if selector, ok := expression.(*ast.SelectorExpr); ok {
					cases[selector.Sel.Name] = true
				}
			}
			return true
		})
		return false
	})

	client := reflect.TypeFor[*apiv1.ClientWithResponses]()
	wanted := map[string]bool{}
	for operation, answered := range readOnlyAnswers {
		if !answered {
			continue
		}
		name := strings.ToUpper(operation[:1]) + operation[1:]
		method, ok := client.MethodByName(name + "WithResponse")
		if !ok {
			t.Fatalf("the client has no %sWithResponse", name)
		}
		body, ok := method.Type.Out(0).Elem().FieldByName("JSON200")
		if !ok {
			t.Fatalf("%s has no 200 answer with a JSON body", operation)
		}
		held := holdsReadOnlyShown(body.Type, map[reflect.Type]bool{})
		if held == nil {
			continue
		}
		wanted[name+"200JSONResponse"] = true
		if !cases[name+"200JSONResponse"] {
			t.Errorf("%s answers with a %s, which a read-only server shows its own way: readOnlyAnswer has no case for apiv1.%s200JSONResponse", operation, held, name)
		}
	}
	if len(wanted) == 0 {
		t.Fatal("no answered operation answers with a type a read-only server shows its own way")
	}
	for name := range cases {
		if !wanted[name] {
			t.Errorf("readOnlyAnswer has a case for apiv1.%s, which this test did not find to need one", name)
		}
	}
}

// readOnlyShown are the types with a member a read-only server does not
// show as any other server does (readOnlyAnswer, readOnlyStorage).
var readOnlyShown = []reflect.Type{
	reflect.TypeFor[apiv1.Record](),
	reflect.TypeFor[apiv1.Storage](),
	reflect.TypeFor[apiv1.Inventory](),
	reflect.TypeFor[apiv1.InventoryUse](),
	reflect.TypeFor[apiv1.S3Settings](),
}

// holdsReadOnlyShown is the first of readOnlyShown that typ is or holds,
// through its pointers, slices, arrays, maps and structs, or nil. seen
// are the types already asked about.
func holdsReadOnlyShown(typ reflect.Type, seen map[reflect.Type]bool) reflect.Type {
	if slices.Contains(readOnlyShown, typ) {
		return typ
	}
	if seen[typ] {
		return nil
	}
	seen[typ] = true

	switch typ.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return holdsReadOnlyShown(typ.Elem(), seen)
	case reflect.Struct:
		for i := range typ.NumField() {
			if held := holdsReadOnlyShown(typ.Field(i).Type, seen); held != nil {
				return held
			}
		}
	}
	return nil
}

// TestReadOnlyRefusesAllButReads sends every operation of the contract to
// a read-only server over a record with a Filesystem and a registered
// path: each operation it refuses answers 403 READ_ONLY, each it answers
// does not, and the record's files are the same after the whole walk.
func TestReadOnlyRefusesAllButReads(t *testing.T) {
	record := newMachineRecord(t)
	storageID, _ := record.addFilesystem(t, "lab")
	off := false
	registered, err := record.client(t).RegisterPathWithResponse(t.Context(), storageID, apiv1.CreatePathRequest{Path: "a", Tags: wire.Of(map[string]*string{"team": new("atlas")}), Refresh: &off})
	if err != nil {
		t.Fatal(err)
	}
	if registered.JSON201 == nil {
		t.Fatalf("register a: %s", registered.Body)
	}
	record.backend.ReadOnly = true
	trip := &machineTripwire{}
	record.backend.Service = teststorage.New(record.store, trip.machine(), storage.Readers{}, nil, nil)
	record.backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		trip.read("mount table")
		return nil, nil
	}
	handler := NewHandler(record.backend)
	before := recordFilesDigest(t, record.database)

	values := map[string]string{"storage": storageID, "machine": "lab-box", "cloud_account": "ca-none", "inventory": "inv_none", "tag_key": "team"}
	forEachOperation(t, func(name string) string { return values[name] }, func(t *testing.T, r *http.Request) {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		var envelope struct {
			Error struct {
				Code    string
				Message string
				Details map[string]any
			}
		}
		_ = json.Unmarshal(w.Body.Bytes(), &envelope)
		refused := w.Code == http.StatusForbidden && envelope.Error.Code == "READ_ONLY"

		operation := t.Name()[len("TestReadOnlyRefusesAllButReads/"):]
		if readOnlyAnswers[operation] && refused {
			t.Errorf("a read the server answers was refused: %s", w.Body)
		}
		if !readOnlyAnswers[operation] && (!refused || envelope.Error.Message != "This Varve server is read-only." || !maps.Equal(envelope.Error.Details, map[string]any{"reason": "operation"})) {
			t.Errorf("status %d, want 403 READ_ONLY for its operation: %s", w.Code, w.Body)
		}
	})

	// The reads a read-only server refuses, written out: the walk above
	// takes what to expect from readOnlyAnswers, so it cannot tell that
	// one of these was turned into a read it answers.
	for _, operation := range []string{
		"listPublicBucketEntries", "getPublicBucketUsage", "getPublicBucketPathPatterns",
		"listCloudAccounts", "getCloudAccount",
		"getMachineUsage", "listMachineMounts", "checkMachineFilesystemMarkers",
	} {
		if readOnlyAnswers[operation] {
			t.Errorf("a read-only server answers %s, which reads past the record", operation)
		}
	}

	if after := recordFilesDigest(t, record.database); after != before {
		t.Error("the record's files changed on a read-only server")
	}
	if len(trip.reads) != 0 {
		t.Errorf("a read-only server read its machine: %q", trip.reads)
	}
}

// machineTripwire is a machine that notes each read of it and reads
// nothing: its Filesystems' disks, their markers and mounts, its mount
// table and its boot disk.
type machineTripwire struct {
	mu    sync.Mutex
	reads []string
}

func (trip *machineTripwire) read(what string) {
	trip.mu.Lock()
	defer trip.mu.Unlock()
	trip.reads = append(trip.reads, what)
}

var errTripwire = errors.New("machine tripwire")

func (trip *machineTripwire) machine() storage.Machine {
	return storage.Machine{
		Files:    trip,
		Children: trip,
		Locate: func(context.Context, string) (mounts.Location, error) {
			trip.read("mount of a folder")
			return mounts.Location{}, errTripwire
		},
		Markers: trip,
		MountTops: func(context.Context) ([]mounts.Top, error) {
			trip.read("mount tops")
			return nil, errTripwire
		},
		BootDisk: trip,
		Hostname: func() (string, error) { return "Lab-Box", nil },
	}
}

func (trip *machineTripwire) InspectFilesystem(string) (storage.FilesystemRegistration, error) {
	trip.read("folder")
	return storage.FilesystemRegistration{}, errTripwire
}

func (trip *machineTripwire) SameDirectory(storage.FilesystemRegistration, string) bool {
	trip.read("folder")
	return false
}

func (trip *machineTripwire) ListFilesystemChildren(context.Context, *os.File, storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	trip.read("folder contents")
	return storage.FilesystemContentsResult{}, errTripwire
}

func (trip *machineTripwire) ReadTop(context.Context, string) (storage.TopMarker, error) {
	trip.read("marker")
	return storage.TopMarker{}, errTripwire
}

func (trip *machineTripwire) OpenReadTop(context.Context, string) (*os.File, storage.TopMarker, error) {
	trip.read("marker")
	return nil, storage.TopMarker{}, errTripwire
}

func (trip *machineTripwire) CreateMarker(context.Context, string, string, string) (storage.TopMarker, error) {
	trip.read("marker")
	return storage.TopMarker{}, errTripwire
}

func (trip *machineTripwire) OpenTop(context.Context, string) (storage.OpenedTop, error) {
	trip.read("marker")
	return nil, errTripwire
}

func (trip *machineTripwire) SyncMarker(context.Context, string, string) error {
	trip.read("marker")
	return errTripwire
}

func (trip *machineTripwire) DataVolume(context.Context) (mounts.DataVolume, error) {
	trip.read("boot disk")
	return mounts.DataVolume{}, errTripwire
}

func (trip *machineTripwire) Firmlinks(context.Context, mounts.DataVolume) ([]mounts.Firmlink, error) {
	trip.read("boot disk")
	return nil, errTripwire
}

// TestReadOnlyRefusesBeforeReading sends a read-only server requests
// for operations that write, with bodies never to be read: each is refused
// READ_ONLY before its body is read. A request no operation takes, by its
// path or its method, is answered as a server that is not read-only answers
// it, 404 or 405 with Allow, its body unread too. A query that reads with
// a POST is still read, and its body checked.
func TestReadOnlyRefusesBeforeReading(t *testing.T) {
	record := newMachineRecord(t)
	writable := NewHandler(record.backend)
	record.backend.ReadOnly = true
	handler := NewHandler(record.backend)
	send := func(handler http.Handler, method, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, unreadBody{t})
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	for _, request := range []struct{ method, target string }{
		{http.MethodPatch, "/api/v1/storage/fs_none/path?path=a"},
		{http.MethodPost, "/api/v1/storage"},
		{http.MethodDelete, "/api/v1/storage/fs_none"},
	} {
		w := send(handler, request.method, request.target)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"code":"READ_ONLY"`) {
			t.Errorf("%s %s = %d %s, want READ_ONLY", request.method, request.target, w.Code, w.Body)
		}
	}

	for _, request := range []struct{ method, target string }{
		{http.MethodPut, "/api/v1/record"},
		{http.MethodDelete, "/api/v1/nowhere"},
		{http.MethodHead, "/api/v1/record"},
		{http.MethodOptions, "/api/v1/paths/query"},
		{http.MethodPost, "//api/v1/paths/query"},
		{http.MethodPost, "/api/v1/paths/query/"},
	} {
		w, want := send(handler, request.method, request.target), send(writable, request.method, request.target)
		if want.Code != http.StatusNotFound && want.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d on a server that is not read-only, want no route", request.method, request.target, want.Code)
		}
		if w.Code != want.Code || w.Header().Get("Allow") != want.Header().Get("Allow") || w.Body.String() != want.Body.String() {
			t.Errorf("%s %s = %d Allow %q %s, want %d Allow %q %s", request.method, request.target, w.Code, w.Header().Get("Allow"), w.Body, want.Code, want.Header().Get("Allow"), want.Body)
		}
	}

	r := httptest.NewRequest(http.MethodPost, "/api/v1/paths/query", strings.NewReader("{"))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"INVALID_REQUEST"`) {
		t.Errorf("a malformed query = %d %s, want INVALID_REQUEST", w.Code, w.Body)
	}
}

// unreadBody is a request body that fails the test when it is read.
type unreadBody struct {
	t *testing.T
}

func (body unreadBody) Read([]byte) (int, error) {
	body.t.Error("the body of a request a read-only server refuses was read")
	return 0, io.EOF
}

// TestOnlyAReadOnlyServerRefuses holds a server that is not read-only to
// no refusal of its own.
func TestOnlyAReadOnlyServerRefuses(t *testing.T) {
	if middlewares := strictMiddlewares(Backend{}); middlewares != nil {
		t.Errorf("a server that is not read-only has %d strict middlewares", len(middlewares))
	}
}

// recordFilesDigest is the digest of the record at database and its
// write-ahead log, which holds what was committed and not yet copied back.
func recordFilesDigest(t *testing.T, database string) [sha256.Size]byte {
	t.Helper()
	digest := sha256.New()
	for _, name := range []string{database, database + "-wal"} {
		data, err := os.ReadFile(name)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		digest.Write([]byte(name))
		digest.Write(data)
	}

	return [sha256.Size]byte(digest.Sum(nil))
}

// TestReadOnlyRecordSaysSo holds getRecord to read_only and to the
// features a read-only server has: none that reads a storage live or
// lists one. A read-only server names neither its home, home_path null,
// nor its host. A
// server that is not read-only says read_only false and lists its
// features as ever.
func TestReadOnlyRecordSaysSo(t *testing.T) {
	record := newMachineRecord(t)
	answer, err := record.client(t).GetRecordWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Server json.RawMessage }
	if err := json.Unmarshal(answer.Body, &got); err != nil {
		t.Fatal(err)
	}
	wantJSON(t, got.Server, wantTestServer(t))

	record.backend.ReadOnly = true
	answer, err = record.client(t).GetRecordWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(answer.Body), `"home_path":null`) || answer.JSON200.DefaultMachineSlug != nil {
		t.Errorf("a read-only server names its home or its host, or leaves out home_path: %s", answer.Body)
	}
	server := answer.JSON200.Server
	if !server.ReadOnly || !slices.Contains(server.Features, "query.groups") {
		t.Fatalf("server = %s", jsonText(t, server))
	}
	for _, feature := range server.Features {
		if strings.HasPrefix(feature, "live.") || feature == "inventory.create" {
			t.Errorf("a read-only server lists %s", feature)
		}
	}
}

// TestReadOnlyListsNoStorageLive reads a Bucket whose live_listing is on,
// read with an AWS profile, and which has an inventory in use. A
// read-only server reports live_listing as stored and no profile, refuses
// each read that asks for the Bucket live, and lists its entries from the
// inventory when no source is named; the Bucket is never read live.
func TestReadOnlyListsNoStorageLive(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region, AWSProfile: new("lab-readonly")})
	inventory := extid.Payload{4, 5, 6}
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	repository := &inventoryInUse{Store: record.store, id: bucket, handle: storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: published, ListingFinishedAt: &published}}
	listing := &liveCounting{memoryPrefixes: memoryPrefixes{at: published, children: []storage.BucketChild{
		{Path: "atlas/notes.txt", Type: storage.EntryKindObject, ExactBytes: new(int64(1024))},
	}}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Buckets: listing}, nil, nil)
	backend := Backend{Service: service, Store: record.backend.Store}

	for _, readOnly := range []bool{false, true} {
		backend.ReadOnly = readOnly
		client := localClient(t, backend)
		one, err := client.GetStorageWithResponse(t.Context(), slug)
		if err != nil {
			t.Fatal(err)
		}
		all, err := client.ListStorageWithResponse(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !one.JSON200.LiveListing {
			t.Errorf("read-only %t: getStorage has live_listing false, want the stored true", readOnly)
		}
		for _, item := range all.JSON200.Items {
			if !item.LiveListing {
				t.Errorf("read-only %t: listStorage has %s with live_listing false, want the stored true", readOnly, item.ID)
			}
		}
		for _, item := range append(all.JSON200.Items, *one.JSON200) {
			if item.Protocol == nil || *item.Protocol != apiv1.StorageProtocolS3 {
				continue
			}
			s3, err := item.Settings.AsS3Settings()
			if err != nil {
				t.Fatal(err)
			}
			if shown := s3.Profile != nil; shown == readOnly {
				t.Errorf("read-only %t: %s shows its AWS profile %t", readOnly, item.ID, shown)
			}
		}
	}

	client := localClient(t, backend)
	path, live := "atlas/", apiv1.SourceLive
	page, err := client.ListEntriesWithResponse(t.Context(), slug, &apiv1.ListEntriesParams{Path: &path})
	if err != nil {
		t.Fatal(err)
	}
	if page.JSON200.Listing.Source != apiv1.SourceInventory || !slices.Equal(entryNames(page.JSON200), []string{"notes.txt"}) {
		t.Fatalf("entries = %s", page.Body)
	}

	liveRead := map[string]any{"reason": "live_read"}
	_, err = client.ListEntriesWithResponse(t.Context(), slug, &apiv1.ListEntriesParams{Path: &path, Source: &live})
	wantFailureDetails(t, wantFailure(t, err, apierr.CodeReadOnly, http.StatusForbidden), liveRead)
	_, err = client.GetUsageWithResponse(t.Context(), slug, &apiv1.GetUsageParams{Path: &path, Source: &live})
	wantFailureDetails(t, wantFailure(t, err, apierr.CodeReadOnly, http.StatusForbidden), liveRead)
	_, err = client.GetPathPatternsWithResponse(t.Context(), slug, &apiv1.GetPathPatternsParams{Path: &path, Source: &live})
	wantFailureDetails(t, wantFailure(t, err, apierr.CodeReadOnly, http.StatusForbidden), liveRead)
	if listing.live != 0 {
		t.Errorf("the Bucket was read live %d times", listing.live)
	}
}

// liveCounting is memoryPrefixes counting the reads that ask for the
// Bucket live.
type liveCounting struct {
	memoryPrefixes
	live int
}

func (listing *liveCounting) ListBucketChildren(ctx context.Context, bucket storage.BucketRecord, request storage.BucketChildrenRequest) (storage.BucketChildrenResult, error) {
	if request.Live {
		listing.live++
	}
	return listing.memoryPrefixes.ListBucketChildren(ctx, bucket, request)
}

// A read-only server shows no inventory's location, in a list or alone:
// it is a folder of the server's machine or the URI the listing is kept at.
func TestReadOnlyShowsNoInventoryLocation(t *testing.T) {
	kept := "/home/lab/.varveio/inventories/bk_d6jc2s8fctc5g3p2m7g0/inv_d6jc2s8fctc5g3p2m7h0"

	listed, err := readOnlyAnswer(apiv1.ListInventories200JSONResponse{Items: []apiv1.Inventory{{Location: &kept}, {Location: &kept}}, Total: 2})
	if err != nil {
		t.Fatal(err)
	}
	for index, inventory := range listed.(apiv1.ListInventories200JSONResponse).Items {
		if inventory.Location != nil {
			t.Errorf("item %d of the list shows its location %q", index, *inventory.Location)
		}
	}

	one, err := readOnlyAnswer(apiv1.GetInventory200JSONResponse{Location: &kept})
	if err != nil {
		t.Fatal(err)
	}
	if location := one.(apiv1.GetInventory200JSONResponse).Location; location != nil {
		t.Errorf("the inventory shows its location %q", *location)
	}
}
