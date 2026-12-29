// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/wire"
)

// This file is the package's one fixture builder. A test of the command
// line runs it against a stand-in server (serveRoutes and runAgainst) and
// checks the requests sent and the text printed. A test about the local
// client path runs it against a record in a temporary home (newTestRecord).

// Answers of the stand-in server shared by the tests of machine refresh
// and the inventory commands. Archive's reader is the server, so that a
// command asks the server for its reads and makes none itself.
const (
	standInMachine     = `{"id": "mch_d6jc2rofctc5g3p2m7f0", "slug": "devbox"}`
	standInWork        = `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem", "inventory_retention": "two", "filesystem": {"path": "/mnt/work"}}`
	standInArchive     = `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "reader": "server"}`
	standInInventoryID = "inv_d6jf8q0fctc5g3p2m7k0"
	standInRunning     = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "server", "files_kept": "in_record", "refreshable": false, "status": "running", "in_use": false, "progress": null, "result": null, "error": null, "use_error": null}`
	standInNotUsed     = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "server", "files_kept": "in_record", "refreshable": true, "status": "completed", "in_use": false, "result": {"coverage": "truncated", "file_count": 310, "size_bytes": 4096, "listing_started_at": "2026-11-20T14:00:00.000000000Z", "listing_finished_at": "2026-11-20T15:00:00.000000000Z", "current_through": "2026-11-20T15:00:00.000000000Z"}, "error": null, "use_error": {"code": "INVENTORY_NOT_USABLE", "message": "another inventory was put in use first", "details": {}, "request_id": null}}`
)

// standInRoutes is a stand-in server that answers each "METHOD /path" of
// its routes with a status and a body, every other request with 404
// NOT_FOUND, and keeps each request it was sent.
type standInRoutes struct {
	mu   sync.Mutex
	sent []sentRequest
}

// sentRequest is one request the stand-in server was sent.
type sentRequest struct {
	route string
	query string
	body  string
	// asked is the request as sent, "METHOD target", before a GET of
	// /api/v1/paths is read as the POST it asks.
	asked string
}

// standInAnswer is the status and the body of one route.
type standInAnswer struct {
	status int
	body   string
}

func ok(body string) standInAnswer {
	return standInAnswer{http.StatusOK, body}
}

func refusal(status int, code, details string) standInAnswer {
	return standInAnswer{status, `{"error": {"code": "` + code + `", "message": "the server's own words", "details": ` + details + `, "request_id": null}}`}
}

// serveRoutes starts the stand-in server; a later answer of a route
// listed twice is given from its second call on, so a getInventory can
// move from running to an end.
func serveRoutes(t *testing.T, routes map[string][]standInAnswer) (*httptest.Server, *standInRoutes) {
	t.Helper()
	stand := &standInRoutes{}
	calls := map[string]int{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked := r.Method + " " + r.URL.RequestURI()
		asPathsQuery(t, r)
		body, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.Path

		stand.mu.Lock()
		stand.sent = append(stand.sent, sentRequest{route: route, query: r.URL.RawQuery, body: string(body), asked: asked})
		answers := routes[route]
		answer := refusal(http.StatusNotFound, "NOT_FOUND", `{}`)
		if len(answers) > 0 {
			answer = answers[min(calls[route], len(answers)-1)]
			calls[route]++
		}
		stand.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(answer.status)
		_, _ = io.WriteString(w, answer.body)
	}))
	t.Cleanup(server.Close)

	return server, stand
}

// asPathsQuery turns r, when it is a queryPathsGet, into the queryPaths
// it asks: its parameters read by the generated binding, as a server reads
// them, into the body. A stand-in then answers and records the two forms
// alike.
func asPathsQuery(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Method != http.MethodGet || r.URL.Path != "/api/v1/paths" {
		return
	}
	capture := &pathsGetCapture{}
	wrapper := apiv1.ServerInterfaceWrapper{Handler: capture, ErrorHandlerFunc: func(_ http.ResponseWriter, _ *http.Request, err error) {
		t.Errorf("GET /api/v1/paths?%s: %v", r.URL.RawQuery, err)
	}}
	wrapper.QueryPathsGet(httptest.NewRecorder(), r)
	if !capture.bound {
		return // refused above: the stand-in answers the GET as no route
	}
	body, err := json.Marshal(capture.params.Body())
	if err != nil {
		t.Error(err)
		return
	}
	r.Method, r.URL.Path, r.URL.RawQuery = http.MethodPost, "/api/v1/paths/query", ""
	r.Body = io.NopCloser(bytes.NewReader(body))
}

// pathsGetCapture keeps the parameters of the one queryPathsGet it takes.
type pathsGetCapture struct {
	apiv1.ServerInterface
	params apiv1.QueryPathsGetParams
	bound  bool
}

func (capture *pathsGetCapture) QueryPathsGet(_ http.ResponseWriter, _ *http.Request, params apiv1.QueryPathsGetParams) {
	capture.params, capture.bound = params, true
}

// writes are the requests sent that are not a GET, as "METHOD /path?query
// body", in the order they were sent.
func (s *standInRoutes) writes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	var writes []string
	for _, request := range s.sent {
		if strings.HasPrefix(request.route, "GET ") {
			continue
		}
		line := request.route
		if request.query != "" {
			line += "?" + request.query
		}
		if request.body != "" {
			line += " " + request.body
		}
		writes = append(writes, line)
	}

	return writes
}

// queries are the query strings sent to route, in order.
func (s *standInRoutes) queries(route string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	var queries []string
	for _, request := range s.sent {
		if request.route == route {
			queries = append(queries, request.query)
		}
	}

	return queries
}

// commandRun is what one run of the command line printed and its exit.
type commandRun struct {
	stdout, stderr string
	exit           int
}

// runAgainst runs the command line against server, named by
// VARVE_ENDPOINT for the rest of the test: a step it prints is then as
// typed without --endpoint, which the shell that ran it still has.
func runAgainst(t *testing.T, server *httptest.Server, args ...string) commandRun {
	t.Helper()
	return runAgainstInput(t, server, "", args...)
}

// runAgainstOn is runAgainst on the machine h.
func runAgainstOn(t *testing.T, h host, server *httptest.Server, args ...string) commandRun {
	t.Helper()
	t.Setenv("VARVE_ENDPOINT", server.URL)
	return runConnectedOn(t, h, "", nil, nil, args...)
}

// runAgainstInput is runAgainst with stdin as standard input.
func runAgainstInput(t *testing.T, server *httptest.Server, stdin string, args ...string) commandRun {
	t.Helper()
	t.Setenv("VARVE_ENDPOINT", server.URL)
	return runConnected(t, stdin, nil, nil, args...)
}

// decoded is the JSON answer of a run that succeeded.
func decoded[T any](t *testing.T, run commandRun) T {
	t.Helper()
	var answer T
	if err := json.Unmarshal([]byte(run.stdout), &answer); err != nil || run.exit != 0 {
		t.Fatalf("run = %+v: %v", run, err)
	}
	return answer
}

// check reports each stream and the exit that differ from want.
func (got commandRun) check(t *testing.T, want commandRun) {
	t.Helper()
	if got.exit != want.exit {
		t.Errorf("exit = %d, want %d", got.exit, want.exit)
	}
	if got.stdout != want.stdout {
		t.Errorf("stdout = %q, want %q", got.stdout, want.stdout)
	}
	if got.stderr != want.stderr {
		t.Errorf("stderr = %q, want %q", got.stderr, want.stderr)
	}
}

// sameWrites reports when the writes sent differ from want.
func sameWrites(t *testing.T, stand *standInRoutes, want ...string) {
	t.Helper()
	got := stand.writes()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sent %q, want %q", got, want)
	}
}

// withInventoryAge substitutes the age printed on this invocation into a
// full expected table while still requiring the source line's age syntax.
func withInventoryAge(want, got string) string {
	match := inventoryAgeInTable.FindStringSubmatch(got)
	if match != nil {
		return strings.Replace(want, "@AGE@", match[1], 1)
	}
	return want
}

var inventoryAgeInTable = regexp.MustCompile(`\AInventory as of [^\n]+ UTC · ([0-9]+[smhd] ago)(?: \(some rows are newer\))?\n`)

// clientRunners are the runners the tests give the command line for reads on
// the client.
var clientRunners = Runners{OpenBucket: listingread.OpenLiveBucket, CheckBucket: listingread.CheckLiveBucket, ArmPatch: listingread.ArmPatch}

// runCommand runs the command line with args and returns what it printed
// on each stream and its exit code.
func runCommand(t *testing.T, args []string) (string, string, int) {
	t.Helper()
	got := runConnected(t, "", nil, nil, args...)

	return got.stdout, got.stderr, got.exit
}

// runConnected runs the command line once with stdin as its standard
// input and read and write as its connections to a server; nil ones
// connect to the endpoint the flags and the environment name.
func runConnected(t testing.TB, stdin string, read, write Connect, args ...string) commandRun {
	t.Helper()
	return runConnectedOn(t, thisHost(), stdin, read, write, args...)
}

// runConnectedOn is runConnected on the machine h.
func runConnectedOn(t testing.TB, h host, stdin string, read, write Connect, args ...string) commandRun {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := newRoot(h, read, write, &stdout, &stderr, BuildInfo{}, clientRunners)
	root.SetIn(strings.NewReader(stdin))
	exit := Run(t.Context(), root, args)

	return commandRun{stdout.String(), stderr.String(), exit}
}

// succeeds fails the test unless the run exited 0, and gives its standard
// output.
func (got commandRun) succeeds(t testing.TB, args ...string) string {
	t.Helper()
	if got.exit != 0 {
		t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, got.exit, got.stdout, got.stderr)
	}

	return got.stdout
}

func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()
	var a, b any
	if err := json.Unmarshal([]byte(strings.TrimSpace(got)), &a); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("want is not JSON: %v", err)
	}
	gotJSON, _ := json.Marshal(a)
	wantJSON, _ := json.Marshal(b)

	return bytes.Equal(gotJSON, wantJSON)
}

// connectHandler connects the command line to handler in process, as the
// local client connects to the record's handler.
func connectHandler(t testing.TB, handler http.Handler) Connect {
	t.Helper()
	return connectClient(localClient(t, handler))
}

// localClient is an in-process client of handler.
func localClient(t testing.TB, handler http.Handler) *apiv1.ClientWithResponses {
	t.Helper()
	client, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}

	return client
}

// connectClient connects the command line to client.
func connectClient(client *apiv1.ClientWithResponses) Connect {
	return func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		return client, func() error { return nil }, nil
	}
}

// recordOpener opens the record in a home: service.OpenBackend for a
// command that writes, service.OpenReadBackend for one that reads.
type recordOpener func(context.Context, service.Home, string) (server.Backend, func() error, error)

// testRecord is a record in a temporary home, reached as the local client
// reaches it: each command opens it, read-only or writable, and closes it
// when it ends.
type testRecord struct {
	home service.Home
	// through, when set, stands between the command line and the record's
	// handler.
	through func(record http.Handler) http.Handler
	// locateMount, when set, overrides how the record and local host find the
	// mount a directory is on.
	locateMount storage.MountLocator
}

// newTestRecord is a record in a new temporary home; nothing is on disk
// until a command opens it.
func newTestRecord(t testing.TB) *testRecord {
	return &testRecord{home: service.Home(filepath.Join(t.TempDir(), "home"))}
}

func (r *testRecord) openReadBackend(ctx context.Context, home service.Home, version string) (server.Backend, func() error, error) {
	return service.OpenReadBackendWith(ctx, home, version, service.Options{MountLocator: r.locateMount})
}

func (r *testRecord) openBackend(ctx context.Context, home service.Home, version string) (server.Backend, func() error, error) {
	return service.OpenBackendWith(ctx, home, version, service.Options{MountLocator: r.locateMount})
}

// connect opens the record with open for one command.
func (r *testRecord) connect(open recordOpener) Connect {
	return func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		backend, closeRecord, err := open(ctx, r.home, "test")
		if err != nil {
			return nil, nil, err
		}
		var handler http.Handler = service.NewAPIHandler(backend)
		if r.through != nil {
			handler = r.through(handler)
		}
		client, err := apiclient.Local(handler)
		if err != nil {
			return nil, nil, errors.Join(err, closeRecord())
		}
		return client, closeRecord, nil
	}
}

// run runs the command line once against the record.
func (r *testRecord) run(t testing.TB, args ...string) commandRun {
	t.Helper()
	h := thisHost()
	h.locateMount = r.locateMount
	return runConnectedOn(t, h, "", r.connect(r.openReadBackend), r.connect(r.openBackend), args...)
}

// must runs the command line once against the record, fails the test
// unless it exits 0, and gives its standard output.
func (r *testRecord) must(t testing.TB, args ...string) string {
	t.Helper()
	return r.run(t, args...).succeeds(t, args...)
}

// open opens the record writable for the whole test, and closes it when
// the test ends.
func (r *testRecord) open(t testing.TB) server.Backend {
	t.Helper()
	backend, closeRecord, err := r.openBackend(t.Context(), r.home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})

	return backend
}

// openRecord opens a writable record in a new temporary home for the
// whole test.
func openRecord(t testing.TB) server.Backend {
	t.Helper()
	return newTestRecord(t).open(t)
}

// recordStore is the record's own store, which service.OpenBackend
// composes backend over, for writes the API does not make.
func recordStore(t testing.TB, backend server.Backend) *sqlite.Store {
	t.Helper()
	store, ok := backend.Store.(*sqlite.Store)
	if !ok {
		t.Fatalf("backend reads %T, not the record's own store", backend.Store)
	}
	return store
}

// terminalHost is thisHost with standard output a terminal of width columns
// and height lines.
func terminalHost(width, height int) host {
	h := thisHost()
	h.readScreen = func(io.Writer, io.Writer) screen {
		return screen{width: width, height: height, outTerminal: true}
	}
	return h
}

const (
	fixtureFilesystemID = "fs_d6jc2s8fctc5g3p2m7g0"
	fixtureMachineID    = "mch_d6jc2rofctc5g3p2m7f0"
)

func filesystemFixture(mount string, slug *string) apiv1.Storage {
	return apiv1.Storage{
		ID: fixtureFilesystemID, Slug: slug, Kind: apiv1.StorageKindFilesystem,
		InventoryRetention: apiv1.InventoryRetentionTwo,
		Filesystem:         &apiv1.FilesystemSettings{Path: mount, MachineID: fixtureMachineID},
	}
}

func filesystemRoutes(t testing.TB, work apiv1.Storage) map[string][]standInAnswer {
	machine := apiv1.Machine{ID: fixtureMachineID, Slug: "devbox"}
	return map[string][]standInAnswer{
		"GET /api/v1/record":                 {fixtureAnswer(t, http.StatusOK, apiv1.Record{OwnMachine: &machine})},
		"GET /api/v1/machines/" + machine.ID: {fixtureAnswer(t, http.StatusOK, machine)},
		"GET /api/v1/storage":                {fixtureAnswer(t, http.StatusOK, apiv1.StoragePage{Items: []apiv1.Storage{work}, Total: 1})},
		"GET /api/v1/storage/" + work.ID:     {fixtureAnswer(t, http.StatusOK, work)},
	}
}

func fixtureAnswer(t testing.TB, status int, value any) standInAnswer {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return standInAnswer{status: status, body: string(body)}
}

func fixtureRegisteredAt() apiv1.Timestamp {
	return apiv1.Timestamp{Time: time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)}
}

func filesystemQueryRows(t testing.TB, rows ...string) standInAnswer {
	items := make([]apiv1.PathQueryItem, 0, len(rows))
	for _, path := range rows {
		items = append(items, apiv1.PathQueryItem{
			StorageID: fixtureFilesystemID, Path: path, RegisteredAt: fixtureRegisteredAt(),
		})
	}

	return fixtureAnswer(t, http.StatusOK, apiv1.PathQueryResult{
		Items: items, Total: int64(len(items)), Groups: map[string]apiv1.PathGroup{},
	})
}

// unnamedWorkRoutes answer find for a Filesystem without a slug mounted at
// /work on the record's own machine, devbox, whose query answers rows.
func unnamedWorkRoutes(t testing.TB, rows ...string) map[string][]standInAnswer {
	return unnamedRoutes(t, "/work", rows...)
}

// unnamedRoutes are unnamedWorkRoutes with the Filesystem mounted at mount.
func unnamedRoutes(t testing.TB, mount string, rows ...string) map[string][]standInAnswer {
	routes := filesystemRoutes(t, filesystemFixture(mount, nil))
	routes["POST /api/v1/paths/query"] = []standInAnswer{filesystemQueryRows(t, rows...)}
	return routes
}

// recordSession is one run of varve over the record at home: a root command
// that runs one command after another, as a session does, and returns
// each one's stdout, stderr and exit status.
func recordSession(t *testing.T, home service.Home) func(args ...string) (string, string, int) {
	return recordSessionOn(t, thisHost(), home)
}

// recordSessionOn is recordSession on the machine h.
func recordSessionOn(t *testing.T, h host, home service.Home) func(args ...string) (string, string, int) {
	record := &testRecord{home: home, locateMount: h.locateMount}
	var stdout, stderr bytes.Buffer
	root := newRoot(h, record.connect(record.openReadBackend), record.connect(record.openBackend), &stdout, &stderr, BuildInfo{}, clientRunners)

	return func(args ...string) (string, string, int) {
		stdout.Reset()
		stderr.Reset()
		status := Run(t.Context(), root, args)
		return stdout.String(), stderr.String(), status
	}
}

// useFixture records the complete S3 listing at location as an inventory
// of the Bucket id and puts it in use through the v1 API. The v1 import
// refuses an S3 listing, whose manifest cannot show which account's Bucket
// it lists, so the inventory is recorded as an import would record it.
func useFixture(ctx context.Context, home service.Home, id extid.StorageID, location string) error {
	return useFixtureCoverage(ctx, home, id, location, storage.InventoryCoverageFull)
}

// useFixtureCoverage is useFixture with the inventory's coverage.
func useFixtureCoverage(ctx context.Context, home service.Home, id extid.StorageID, location string, coverage storage.InventoryCoverage) error {
	manifest, err := os.ReadFile(filepath.Join(location, "manifest.json"))
	if err != nil {
		return err
	}
	var listed struct {
		Extensions struct {
			Swath struct {
				Coverage struct {
					Started  time.Time `json:"listing_started_at"`
					Finished time.Time `json:"listing_finished_at"`
				} `json:"coverage"`
				Bytes int64 `json:"committed_object_bytes"`
			} `json:"swath"`
		} `json:"extensions"`
		Parts []struct {
			Rows int64 `json:"rows"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(manifest, &listed); err != nil {
		return err
	}
	var rows int64
	for _, part := range listed.Parts {
		rows += part.Rows
	}
	swath := listed.Extensions.Swath
	digest := sha256.Sum256(manifest)
	inventoryID, err := extid.NewPayload(time.Now(), rand.Reader)
	if err != nil {
		return err
	}

	backend, closeRecord, err := service.OpenBackend(ctx, home, "test")
	if err != nil {
		return err
	}
	store, ok := backend.Store.(*sqlite.Store)
	if !ok {
		return errors.Join(fmt.Errorf("backend reads %T, not the record's own store", backend.Store), closeRecord())
	}
	_, _, err = store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID:         inventoryID,
		StorageID:  id,
		Location:   location,
		ImportedAt: time.Now().UTC(),
		Result: storage.InventoryResult{
			Coverage:          coverage,
			FileCount:         &rows,
			SizeBytes:         &swath.Bytes,
			ListingStartedAt:  &swath.Coverage.Started,
			ListingFinishedAt: swath.Coverage.Finished,
			ManifestSHA256:    hex.EncodeToString(digest[:]),
		},
	})
	if err != nil {
		return errors.Join(err, closeRecord())
	}

	client, err := apiclient.Local(service.NewAPIHandler(backend))
	if err != nil {
		return errors.Join(err, closeRecord())
	}
	patch := apiv1.StoragePatch{InventoryID: wire.Of(extid.NewInventoryID(inventoryID).String())}
	updated, err := client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, id.String(), nil, patch)
	if err == nil && (updated.JSON200 == nil || updated.JSON200.InventoryID == nil) {
		err = fmt.Errorf("put the inventory in use: %d %s", updated.StatusCode(), updated.Body)
	}
	return errors.Join(err, closeRecord())
}

// The IDs the hostile server answers for.
const (
	bucketID    = "bk_00000000000000000000"
	machineID   = "mch_00000000000000000000"
	inventoryID = "inv_00000000000000000000"
)

func skipUnixEndpoint(t *testing.T) {
	t.Helper()
	if storagepath.NativeWindows {
		t.Skip("Windows uses named pipe endpoints")
	}
}

// posixHost is thisHost with a POSIX machine and shell, on any test host.
func posixHost() host {
	h := thisHost()
	h.windows = false
	return h
}

// lsRedactBucket is the Bucket a stand-in for ls answers in the tests of
// a typed URI that carries a secret.
const lsRedactBucket = `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "sample", "kind": "bucket", "reader": "server", "protocol": "s3", "uri": "s3://fixture-bucket", "inventory_id": "` + standInInventoryID + `", "options": {"region": "us-east-1"}}`

// lsRedactRoutes is a stand-in for ls on lsRedactBucket whose listing of
// entries and of registered paths each answer the given answers.
func lsRedactRoutes(entries, paths []standInAnswer) map[string][]standInAnswer {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"

	return map[string][]standInAnswer{
		"GET /api/v1/storage":                    {ok(`{"items": [` + lsRedactBucket + `], "total": 1, "next_cursor": null}`)},
		"GET /api/v1/storage/" + id:              {ok(lsRedactBucket)},
		"GET /api/v1/storage/" + id + "/entries": entries,
		"GET /api/v1/storage/" + id + "/paths":   paths,
		"GET /api/v1/storage/" + id + "/usage":   {ok(`{"kind": null, "coverage": "full"}`)},
		"POST /api/v1/paths/query":               {ok(`{"items": [], "total": 0, "next_cursor": null, "groups": {}}`)},
	}
}

const (
	standInStorage   = `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem"}`
	standInObserved  = `{"kind": "directory", "coverage": "full", "source": "live", "subtree": {"file_count": 18, "size_bytes": 40960, "allocated_bytes": 40960}}`
	standInPending   = `{"created": true, "inventory": {"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "status": "pending", "in_use": false, "progress": null}}`
	standInCompleted = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "status": "completed", "in_use": true, "use_error": null, "result": {"coverage": "full", "file_count": 48210, "size_bytes": 1318554959872, "allocated_bytes": 1318554963968}}`
	standInFailed    = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "status": "failed", "in_use": false, "error": {"code": "LISTING_FAILED", "message": "the disk went away", "details": {}}}`
)

const (
	inventoryRoute    = "GET /api/v1/inventories/" + standInInventoryID
	workByID          = "GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0"
	standInInUse      = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "server", "files_kept": "in_record", "refreshable": true, "status": "completed", "in_use": true, "location": "/home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0", "attempt": 1, "created_at": "2026-11-24T02:58:07.000000000Z", "finished_at": "2026-11-24T03:10:04.000000000Z", "result": {"coverage": "full", "file_count": 48210, "size_bytes": 1318554959872, "allocated_bytes": null, "unsized_files": 0, "listing_started_at": "2026-11-24T02:58:07.000000000Z", "listing_finished_at": "2026-11-24T03:10:00.000000000Z", "manifest_digest": "sha256:9b"}, "error": null, "use_error": null}`
	standInFailedWork = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "server", "files_kept": "in_record", "refreshable": false, "status": "failed", "in_use": false, "created_at": "2026-11-24T02:58:07.000000000Z", "finished_at": "2026-11-24T03:00:00.000000000Z", "result": null, "error": {"code": "LISTING_FAILED", "message": "the disk went away", "details": {}, "request_id": null}, "use_error": null}`
	standInExternal   = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "imported", "files_kept": "in_place", "refreshable": false, "status": "completed", "in_use": false, "location": "s3://example-inventories/work/", "result": {"coverage": "full", "file_count": 3, "size_bytes": 12}, "error": null, "use_error": null}`
)

// streamDeadline bounds every wait of these tests, so a build that holds
// rows back fails rather than hangs.
const streamDeadline = 10 * time.Second

// nativeFixturePath spells an invented absolute disk path as the CLI host does.
func nativeFixturePath(path string) string {
	if runtime.GOOS == "windows" {
		return filepath.FromSlash("C:" + path)
	}
	return path
}

// standInWorkAt is standInWork as the server answers it whole, with its disk
// at top.
func standInWorkAt(top string) string {
	return fmt.Sprintf(`{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem", "inventory_retention": "two", "filesystem": {"machine_id": "mch_d6jc2rofctc5g3p2m7f0", "path": %q}}`, top)
}

// nativeFixtureURI encodes an invented disk path for a file URI operand.
func nativeFixtureURI(path string) string {
	return fileuri.FromPath(nativeFixturePath(path))
}

func nativeFixtureQuote(s string) string {
	return strconv.Quote(s)
}

func nativeFixtureOnWindows() bool {
	return runtime.GOOS == "windows"
}

// receiptRegistrationTime matches the variable timestamp on a registration line.
var receiptRegistrationTime = regexp.MustCompile(`(?m)^Registered:     [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2} UTC$`)

// standInSession is recordSession against a stand-in server: one root
// command that runs one command after another, as a session does.
func standInSession(t *testing.T, server *httptest.Server) func(args ...string) commandRun {
	t.Helper()
	t.Setenv("VARVE_ENDPOINT", server.URL)
	var stdout, stderr bytes.Buffer
	root := New(nil, nil, &stdout, &stderr, BuildInfo{}, clientRunners)

	return func(args ...string) commandRun {
		stdout.Reset()
		stderr.Reset()
		exit := Run(t.Context(), root, args)
		return commandRun{stdout.String(), stderr.String(), exit}
	}
}

// runLocal runs the command line on the machine h as it runs with no
// endpoint, reading a path on that machine as the local client does, while
// the stand-in server answers in place of the record.
func runLocal(t *testing.T, h host, server *httptest.Server, args ...string) commandRun {
	t.Helper()
	t.Setenv("VARVE_ENDPOINT", "")
	connect := connectHandler(t, server.Config.Handler)

	return runConnectedOn(t, h, "", connect, connect, args...)
}

// newMachineRecordWith serves a new empty record for two disks of
// otherMachineDisks. When configure is non-nil, it may replace the record's
// mount locator or return a fixed mount table for backend.Mounts.
func newMachineRecordWith(t *testing.T, configure func(disks [2]string) (storage.MountLocator, func(context.Context) ([]mounts.Entry, error))) (disks [2]string, listener *httptest.Server) {
	t.Helper()
	disks = otherMachineDisks(t)
	locate := diskMountLocator(disks[:]...)
	var table func(context.Context) ([]mounts.Entry, error)
	if configure != nil {
		var customLocate storage.MountLocator
		customLocate, table = configure(disks)
		if customLocate != nil {
			locate = customLocate
		}
	}
	backend, closeRecord, err := service.OpenBackendWith(t.Context(), service.Home(t.TempDir()), "test", service.Options{
		MountLocator: locate,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	if table != nil {
		backend.Mounts = table
	}
	listener = httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	return disks, listener
}

// requestLog is what a proxied server was asked: one "METHOD /path" line a
// request, in order. queries has each with its query after "?".
type requestLog struct {
	mu      sync.Mutex
	lines   []string
	queries []string
}

func (log *requestLog) add(line string) {
	log.mu.Lock()
	defer log.mu.Unlock()
	log.lines = append(log.lines, line)
}

// take returns the lines logged and starts the log again.
func (log *requestLog) take() []string {
	log.mu.Lock()
	defer log.mu.Unlock()
	lines := log.lines
	log.lines = nil
	return lines
}

// count is how many lines logged begin with prefix.
func (log *requestLog) count(prefix string) int {
	log.mu.Lock()
	defer log.mu.Unlock()
	found := 0
	for _, line := range log.lines {
		if strings.HasPrefix(line, prefix) {
			found++
		}
	}
	return found
}

// asked is how many requests were route, "METHOD /path".
func (log *requestLog) asked(route string) int {
	log.mu.Lock()
	defer log.mu.Unlock()
	found := 0
	for _, line := range log.lines {
		if line == route {
			found++
		}
	}
	return found
}

// proxyHook answers a request in place of the server, or passes it on with
// forward.
type proxyHook func(w http.ResponseWriter, r *http.Request, forward http.Handler)

// before is a hook that sees each request, and may change it, before it is
// passed on.
func before(see func(*http.Request)) proxyHook {
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		see(r)
		forward.ServeHTTP(w, r)
	}
}

// proxied is a server in front of target that logs each request and lets hook
// answer it. A nil hook passes every request on.
func proxied(t *testing.T, target *httptest.Server, hook proxyHook) (*httptest.Server, *requestLog) {
	t.Helper()
	address, err := url.Parse(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(address)
	log := &requestLog{}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r.Method + " " + r.URL.Path)
		log.mu.Lock()
		log.queries = append(log.queries, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		log.mu.Unlock()
		if hook == nil {
			forward.ServeHTTP(w, r)
			return
		}
		hook(w, r, forward)
	}))
	t.Cleanup(front.Close)
	return front, log
}

// forwardEdited passes r on and writes the answer with its body edited.
func forwardEdited(w http.ResponseWriter, r *http.Request, forward http.Handler, edit func([]byte) []byte) {
	recorded := httptest.NewRecorder()
	forward.ServeHTTP(recorded, r)
	body := edit(recorded.Body.Bytes())
	for key, values := range recorded.Header() {
		if key == "Content-Length" {
			continue
		}
		w.Header()[key] = values
	}
	w.WriteHeader(recorded.Code)
	_, _ = w.Write(body)
}

// requestBody reads r's body and puts it back for the server. A body that
// cannot be read is empty.
func requestBody(r *http.Request) []byte {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body
}

// failOnce answers the first request for path with UNAVAILABLE, and passes
// every other request on.
func failOnce(path string) proxyHook {
	var failed atomic.Bool
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.URL.Path == path && failed.CompareAndSwap(false, true) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error": {"code": "UNAVAILABLE", "message": "try again", "details": {}, "request_id": null}}`))
			return
		}
		forward.ServeHTTP(w, r)
	}
}

// sendJSON sends body to the server as another client does, and returns an
// answer that is not a success as its error. It takes no testing.T: it may run
// in a handler's goroutine, which must not end the test.
func sendJSON(server *httptest.Server, method, path, body string) error {
	request, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if method == http.MethodPatch {
		request.Header.Set("Content-Type", "application/merge-patch+json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	answer, _ := io.ReadAll(response.Body)
	if response.StatusCode >= 300 {
		return fmt.Errorf("%s %s = %d %s", method, path, response.StatusCode, answer)
	}
	return nil
}

// beforeFirst runs do once, before the first request of method to path is
// passed on.
func beforeFirst(method, path string, do func()) proxyHook {
	var done atomic.Bool
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == method && r.URL.Path == path && done.CompareAndSwap(false, true) {
			do()
		}
		forward.ServeHTTP(w, r)
	}
}

// afterBegin runs do once, after the server planned a path refresh and before
// the client has the plan. began reports whether it ran.
func afterBegin(do func()) (hook proxyHook, began *atomic.Bool) {
	began = &atomic.Bool{}
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/path/refresh/begin") || began.Load() {
			forward.ServeHTTP(w, r)
			return
		}
		recorded := httptest.NewRecorder()
		forward.ServeHTTP(recorded, r)
		if recorded.Code == http.StatusOK && began.CompareAndSwap(false, true) {
			do()
		}
		for name, values := range recorded.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(recorded.Code)
		_, _ = w.Write(recorded.Body.Bytes())
	}, began
}

// isolateAliasDiscoveryEnv clears ambient cloud/AWS discovery variables so
// alias resolution tests never pick up host environment or leaked process-wide
// endpoint-ignore state, then applies any extra test variables.
func isolateAliasDiscoveryEnv(t *testing.T, extra map[string]string) {
	t.Helper()
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "empty-config"))
	t.Setenv("AWS_ENDPOINT_URL", "")
	t.Setenv("AWS_ENDPOINT_URL_S3", "")
	t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	for k, v := range extra {
		t.Setenv(k, v)
	}
}

// completed reports whether a line of log completes a path refresh.
func completed(log []string) bool {
	for _, line := range log {
		if strings.Contains(line, "/path/refresh/complete") {
			return true
		}
	}
	return false
}

// TestMain makes this test binary a listing child when it is started as
// one, as an inventory's lister is, so that a test can take a Filesystem's
// inventory through the production backend. Every other start runs the
// tests, without the VARVE_MACHINE of the shell that started them: a test
// names the machine it runs on itself.
func TestMain(m *testing.M) {
	if swathlist.IsChild(os.Args[1:]) {
		os.Exit(swathlist.RunChild(os.Stdin, os.Stdout, os.Stderr))
	}

	// The invoking environment names no machine and maps no path.
	_ = os.Unsetenv("VARVE_MACHINE")
	_ = os.Unsetenv("VARVE_PATH_MAP")
	os.Exit(m.Run())
}
