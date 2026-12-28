// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	_ "github.com/varveio/swath/source/all"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// bucketHereRecord serves a record with two S3 Buckets on store: lake, which
// the client reads, and kept, which the server reads. lake holds logs/a and
// logs/b. seen records the requests the commands send.
func bucketHereRecord(t *testing.T) (store *testobjectstore.Store, served *httptest.Server, seen *requestLog) {
	t.Helper()
	store = testobjectstore.New(t, "lake")
	store.Put("logs/a", 3, "STANDARD")
	store.Put("logs/b", 5, "STANDARD")

	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(filepath.Join(t.TempDir(), "home")), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	backend.Service.SetPlacement(storage.Placement{DefaultBucketReader: storage.ReaderClient, ClientsRead: true})
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	served, seen = proxied(t, listener, nil)

	for _, args := range [][]string{
		{"storage", "add", "s3://lake", "--s3-region", "us-east-1", "--endpoint-url", store.URL, "--s3-path-style", "--anonymous"},
		{"storage", "add", "s3://kept", "--s3-region", "us-east-1", "--endpoint-url", store.URL, "--s3-path-style", "--anonymous", "--reader", "server"},
	} {
		if run := runAgainst(t, served, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	return store, served, seen
}

// TestBucketReadOnClient checks that register, refresh of a prefix and refresh
// of the root read the Bucket on the client. None asks the server to read it.
// ls without an inventory asks for no live read and offers none.
func TestBucketReadOnClient(t *testing.T) {
	store, served, seen := bucketHereRecord(t)

	ls := runAgainst(t, served, "ls", "lake:logs/", "-o", "json")
	if code, details := errorCode(t, ls); ls.exit != 1 || code != "INVENTORY_REQUIRED" || details["reason"] != "no_inventory" {
		t.Errorf("ls with no inventory = %+v, want INVENTORY_REQUIRED no_inventory and no live read by the server", ls)
	}

	runAgainst(t, served, "ls", "lake:logs/").check(t, commandRun{stderr: "error: lake has no inventory in use\n" +
		"  to list the registered paths at or under this folder: varve paths lake:logs/\n" +
		"  to take an inventory: varve inventory create lake\n", exit: 1})

	registered := runAgainst(t, served, "register", "lake:logs/", "-o", "json")
	var written apiv1.PathWriteResult
	if err := json.Unmarshal([]byte(registered.stdout), &written); err != nil || registered.exit != 0 {
		t.Fatalf("register = %+v", registered)
	}
	if written.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || !hasFiles(written.Registration, 2, 8) {
		t.Errorf("register = %s, want a first measurement of 2 files, 8 bytes, taken here", registered.stdout)
	}

	store.Put("logs/c", 7, "STANDARD")
	refreshed := runAgainst(t, served, "refresh", "lake:logs", "-o", "json")
	var result apiv1.RefreshResult
	if err := json.Unmarshal([]byte(refreshed.stdout), &result); err != nil || refreshed.exit != 0 {
		t.Fatalf("refresh = %+v", refreshed)
	}
	if result.Source != apiv1.SourceLive || !hasFiles(result.Registration, 3, 15) {
		t.Errorf("refresh lake:logs = %s, want logs/ read on the client: 3 files, 15 bytes", refreshed.stdout)
	}

	root := runAgainst(t, served, "refresh", "lake:", "-o", "json")
	if root.exit != 0 || !strings.Contains(root.stdout, `"origin": "client"`) || !strings.Contains(root.stdout, `"files_kept": "in_record"`) || !strings.Contains(root.stdout, `"in_use": true`) {
		t.Fatalf("refresh lake: = %+v, want a listing the client sent put in use", root)
	}
	listed := runAgainst(t, served, "ls", "lake:logs/", "-o", "tsv", "--no-header", "--fields", "display_name")
	if listed.exit != 0 || listed.stdout != "a\nb\nc\n" {
		t.Errorf("ls of the received listing = %+v", listed)
	}

	lake := storageID(t, served, "lake")
	for _, route := range []string{"POST /api/v1/storage/" + lake + "/path/refresh", "POST /api/v1/storage/" + lake + "/inventories"} {
		if count := seen.asked(route); count != 0 {
			t.Errorf("%s was sent %d times: the server was asked to read a Bucket the command reads", route, count)
		}
	}
	if seen.asked("POST /api/v1/storage/"+lake+"/path/refresh/complete") != 2 || seen.asked("POST /api/v1/storage/"+lake+"/inventories/commit") != 1 {
		t.Errorf("requests = %v, want two reads published and one received listing", seen.queries)
	}
}

// hasFiles reports whether the path's observation counts files files of size
// bytes.
func hasFiles(path *apiv1.Path, files, size int64) bool {
	if path == nil || path.Observation == nil || path.Observation.Subtree == nil {
		return false
	}
	subtree := path.Observation.Subtree
	return subtree.FileCount == files && subtree.SizeBytes != nil && *subtree.SizeBytes == size
}

// TestBucketReadOnClientCredentials checks that a read on the client sends
// this machine's credentials to the Bucket's own endpoint alone, and notes
// plain HTTP. A profile this machine does not have is refused before any read.
func TestBucketReadOnClientCredentials(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	store := testobjectstore.New(t, "signed")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDEXAMPLE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")
	t.Setenv("AWS_ENDPOINT_URL", "http://127.0.0.1:1")
	t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "")
	config := filepath.Join(t.TempDir(), "config")
	t.Setenv("AWS_CONFIG_FILE", config)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", config)
	for _, args := range [][]string{
		{"storage", "add", "s3://signed", "--s3-region", "us-east-1", "--endpoint-url", store.URL, "--s3-path-style"},
		{"storage", "add", "s3://profiled", "--s3-region", "us-east-1", "--endpoint-url", store.URL, "--s3-path-style", "--s3-profile", "absent"},
	} {
		if run := runAgainst(t, served, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	store.Put("signed/x", 1, "STANDARD")

	run := runAgainst(t, served, "register", "signed:signed/")
	if run.exit != 0 || !strings.Contains(run.stdout, "1 file") || !strings.Contains(run.stderr, "sent unencrypted") {
		t.Errorf("register of a Bucket read on the client with credentials = %+v, want it read at its endpoint and the note of plain HTTP", run)
	}

	sent := store.Requests()
	run = runAgainst(t, served, "refresh", "profiled:", "-o", "json")
	if code, details := errorCode(t, run); run.exit != 1 || code != "STORAGE_UNREACHABLE" || details["reason"] != "access_denied" {
		t.Errorf("refresh of a Bucket whose profile is not here = %+v, want STORAGE_UNREACHABLE access_denied", run)
	}
	if requests := store.Requests() - sent; requests != 0 {
		t.Errorf("the refresh of a Bucket whose profile is not here sent the provider %d requests, want none", requests)
	}
	if listed := runAgainst(t, served, "inventory", "list", "profiled", "-o", "tsv", "--no-header"); listed.stdout != "" {
		t.Errorf("a listing was sent of a Bucket whose profile is not here: %+v", listed)
	}
}

// TestInventoryCreateOnTheClientPrintsOneLine checks that the receipt and
// notes of a listing made on the client are those of one the server made.
func TestInventoryCreateOnTheClientPrintsOneLine(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	created := runAgainst(t, served, "inventory", "create", "lake")
	line := regexp.MustCompile(`\Ainv_[0-9a-v]{19}[0g] completed \(2 files, 8 B\), in use\n\z`)
	const notes = "note: this listing does not record which S3 partition or endpoint it was made against; it was matched to lake by name\n" +
		"note: grouped totals of lake need an inventory analysis of the inventory now in use\n  to store its totals: varve inventory analyze lake\n"
	if created.exit != 0 || !line.MatchString(created.stdout) || created.stderr != notes {
		t.Errorf("inventory create lake = %+v, want the inventory's line and the notes\n%s", created, notes)
	}
}

// TestBucketHandedToTheServerKeepsItsReceivedListing makes the server the
// reader of a Bucket whose client sent its listing. The server's refresh of a
// prefix is then written into that inventory, and ls reads it.
func TestBucketHandedToTheServerKeepsItsReceivedListing(t *testing.T) {
	store, served, seen := bucketHereRecord(t)
	for _, args := range [][]string{{"refresh", "lake:"}, {"storage", "edit", "lake", "--reader", "server"}} {
		if run := runAgainst(t, served, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	store.Put("data/x", 4, "STANDARD")

	refreshed := runAgainst(t, served, "refresh", "lake:data/", "-o", "json")
	var result apiv1.RefreshResult
	if err := json.Unmarshal([]byte(refreshed.stdout), &result); err != nil || refreshed.exit != 0 {
		t.Fatalf("refresh lake:data/ = %+v", refreshed)
	}
	if result.InventoryID == nil || result.Subtree == nil || result.Subtree.FileCount != 1 {
		t.Errorf("refresh lake:data/ = %s, want its one file written into the inventory in use", refreshed.stdout)
	}
	if count := seen.asked("POST /api/v1/storage/" + storageID(t, served, "lake") + "/path/refresh"); count != 1 {
		t.Errorf("the server was asked for %d refreshes, want 1", count)
	}
	if listed := runAgainst(t, served, "ls", "lake:data/", "-o", "tsv", "--no-header", "--fields", "display_name"); listed.exit != 0 || listed.stdout != "x\n" {
		t.Errorf("ls lake:data/ after the server's refresh = %+v, want x", listed)
	}
}

// TestRefreshEntryLimitBelowOneIsRefused checks that an entry limit of zero is
// refused in the same words for a Bucket read by the client and one read by
// the server. Nothing is read or published.
func TestRefreshEntryLimitBelowOneIsRefused(t *testing.T) {
	store, served, seen := bucketHereRecord(t)
	for _, target := range []string{"lake:logs/", "kept:logs/"} {
		if registered := runAgainst(t, served, "register", target, "--no-refresh"); registered.exit != 0 {
			t.Fatalf("register %s = %+v", target, registered)
		}
	}
	lake := storageID(t, served, "lake")
	sent := store.Requests()

	for _, target := range []string{"lake:logs/", "kept:logs/"} {
		args := []string{"refresh", "--max-entries", "0", target}
		runAgainst(t, served, args...).check(t, commandRun{stderr: "error: --max-entries must be at least 1\n", exit: 1})
		refused := runAgainst(t, served, append(args, "-o", "json")...)
		if code, details := errorCode(t, refused); refused.exit != 1 || code != "INVALID_REQUEST" || details["field"] != "max_entry_count" {
			t.Errorf("%v -o json = %+v, want INVALID_REQUEST naming max_entry_count", args, refused)
		}
		runAgainst(t, served, "refresh", "--max-entries", "-1", target).check(t, commandRun{stderr: "error: --max-entries needs N, got \"-1\"\n  see: varve refresh --help\n", exit: 2})
	}

	if requests := store.Requests() - sent; requests != 0 {
		t.Errorf("the refused refreshes sent the provider %d requests, want none", requests)
	}
	if begun := seen.asked("POST /api/v1/storage/" + lake + "/path/refresh/begin"); begun != 0 {
		t.Errorf("the refused refreshes began %d client reads, want none", begun)
	}
	if published := seen.asked("POST /api/v1/storage/" + lake + "/path/refresh/complete"); published != 0 {
		t.Errorf("the refused refreshes published %d reads, want none", published)
	}
	for _, target := range []string{"lake:logs/", "kept:logs/"} {
		shown := runAgainst(t, served, "show", target, "-o", "json")
		var path apiv1.Path
		if err := json.Unmarshal([]byte(shown.stdout), &path); err != nil || path.Observation != nil {
			t.Errorf("show %s after the refused refreshes = %+v, want no observation", target, shown)
		}
	}
}

// TestFirstMeasurementThatCannotBeginKeepsTheRegistration registers a path of
// an S3 directory bucket, which no client can read, with each command that
// registers. The path stays registered, the refusal is a warning, and the exit
// status is 0. TSV and JSON carry no warning, and JSON has the failure.
// Nothing was read, so no note says that credentials were sent.
func TestFirstMeasurementThatCannotBeginKeepsTheRegistration(t *testing.T) {
	store, served, _ := bucketHereRecord(t)
	if run := runAgainst(t, served, "storage", "add", "s3://logs--use1-az4--x-s3", "--slug", "express", "--s3-region", "us-east-1", "--endpoint-url", store.URL); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}
	sent := store.Requests()
	const refused = "Varve cannot list express: it is an S3 directory bucket, which Varve does not read live"
	const header = "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tattributes\tunsized_files\tunmeasured_entries\n"
	id := storageID(t, served, "express")
	registeredAt := func(target string) string {
		var path apiv1.Path
		shown := runAgainst(t, served, "show", target, "-o", "json")
		if err := json.Unmarshal([]byte(shown.stdout), &path); err != nil || shown.exit != 0 {
			t.Fatalf("show %s = %+v, want it registered", target, shown)
		}
		return path.RegisteredAt.UTC().Format("2006-01-02T15:04:05.000000000Z")
	}

	for _, test := range []struct {
		command string
		setting []string
		// before and after are the receipt's lines around Registered.
		before, after string
		// description and tags are the TSV cells; the JSON members are
		// descriptionJSON, tags and effectiveTags.
		description, tags              string
		descriptionJSON, effectiveTags string
	}{
		{"register", nil, "", "", `\N`, "{}", "null", "{}"},
		{"edit", []string{"--description", "kept"}, "Description:    kept\n", "", "kept", "{}", `"kept"`, "{}"},
		{"tag", []string{"team=ml"}, "", "Tags:           team=ml\n", `\N`, `{"team":"ml"}`, "null", `{"team":{"value":"ml","inherited":false,"inherited_from":null}}`},
	} {
		run := func(format string) (path, at string, got commandRun) {
			path = test.command + "/" + format + "/"
			got = runAgainst(t, served, append([]string{test.command, "express:" + path, "-o", format}, test.setting...)...)
			return path, registeredAt("express:" + path), got
		}

		path, at, got := run("table")
		got.check(t, commandRun{
			stdout: "Registered express:" + path + "\nPath:           express:" + path + "\n" + test.before +
				"Registered:     " + at[:10] + " " + at[11:16] + " UTC\n" + test.after + "Path measured:  never\n",
			stderr: "warning: the first reading of express:" + path + " failed: " + refused + "\n",
		})

		path, at, got = run("tsv")
		got.check(t, commandRun{stdout: header + id + "\t" + path + strings.Repeat("\t\\N", 7) + "\t" + at + "\t" + test.tags + "\t" + test.description + "\t{}\t\\N\t\\N\n"})

		path, at, got = run("json")
		want := `{"changed":true,"created":true,
			"refresh":{"outcome":"failed","source":null,"error":{"code":"STORAGE_NOT_LISTABLE","message":"` + refused + `","details":{"protocol":"s3","storage_id":"` + id + `"},"request_id":null}},
			"registration":{"storage_id":"` + id + `","path":"` + path + `","description":` + test.descriptionJSON + `,"tags":` + test.tags + `,"effective_tags":` + test.effectiveTags + `,
				"attributes":{},"observation":null,"registration_method":"manual","registered_at":"` + at + `","updated_at":"` + at + `"}}`
		if got.exit != 0 || got.stderr != "" || !sameJSON(t, got.stdout, want) {
			t.Errorf("%s express:%s -o json = %+v, want exit 0 and %s", test.command, path, got, want)
		}
	}
	if requests := store.Requests() - sent; requests != 0 {
		t.Errorf("the refused first readings sent the provider %d requests, want none", requests)
	}
}

// changeReader makes reader the reader of the Bucket id, through served.
func changeReader(t *testing.T, served *httptest.Server, id, reader string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPatch, served.URL+"/api/v1/storage/"+id, strings.NewReader(`{"reader": "`+reader+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/merge-patch+json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("updateStorage reader %s = %d", reader, response.StatusCode)
	}
}

// TestRefusedServerReadGivesTheClientStep has the server refuse to read a
// Bucket that only its clients read. The refusal prints the step that reads it
// on the client.
func TestRefusedServerReadGivesTheClientStep(t *testing.T) {
	const bucket = "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg"
	refused := []standInAnswer{refusal(400, "INVALID_REQUEST", `{"field": "storage", "reason": "client_reader", "storage_id": "bk_d6jc2u0fctc5g3p2m7hg"}`)}
	standIn, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                                {ok(standInArchive)},
		"GET " + bucket:                                              {ok(standInArchive)},
		"GET " + bucket + "/entries":                                 refused,
		"GET " + bucket + "/usage":                                   refused,
		"GET " + bucket + "/path-patterns":                           refused,
		"POST " + bucket + "/path/refresh":                           refused,
		"POST /api/v1/storage/archive/inventories":                   refused,
		"POST " + bucket + "/inventories":                            refused,
		"POST /api/v1/inventories/" + standInInventoryID + "/resume": refused,
	})
	for _, test := range []struct {
		args []string
		step string
	}{
		{[]string{"ls", "archive:logs/", "--live"}, "to list it on this client: varve inventory create archive"},
		{[]string{"du", "archive:logs/", "--live"}, "to list it on this client: varve inventory create archive"},
		{[]string{"summary", "archive:logs/", "--live"}, "to list it on this client: varve inventory create archive"},
		{[]string{"ls", "archive:", "--live"}, "to list it on this client: varve inventory create archive"},
		{[]string{"refresh", "archive:logs/", "--require-full"}, "to refresh it on this client: varve refresh --require-full archive:logs/"},
		{[]string{"refresh", "archive:"}, "to list it on this client: varve inventory create archive"},
		{[]string{"inventory", "create", "archive"}, "to list it on this client: varve inventory create archive"},
		{[]string{"inventory", "resume", standInInventoryID}, "to list it on this client: varve inventory create archive"},
	} {
		runAgainst(t, standIn, test.args...).check(t, commandRun{stderr: "error: the server's own words\n  " + test.step + "\n", exit: 1})
	}
}

// TestBucketReaderChangedWhileItsListingIsSent makes the server the Bucket's
// reader once the files of its listing are at the drop-off. The commit is
// refused, and the record holds no inventory.
func TestBucketReaderChangedWhileItsListingIsSent(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	lake := storageID(t, served, "lake")
	changed, _ := proxied(t, served, before(func(r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/inventories/commit") {
			changeReader(t, served, lake, "server")
		}
	}))

	sent := runAgainst(t, changed, "refresh", "lake:", "-o", "json")
	if sent.exit != 1 || !strings.Contains(sent.stderr, `"field": "storage"`) {
		t.Errorf("refresh lake: while its reader changed = %+v, want INVALID_REQUEST naming the storage", sent)
	}
	if listed := runAgainst(t, served, "inventory", "list", "lake", "-o", "json"); listed.exit != 0 || !strings.Contains(listed.stdout, `"total": 0`) {
		t.Errorf("inventory list lake after the refused commit = %+v, want none", listed)
	}
}

// register and tag interrupted during a first measurement on the client say
// the path is registered, as an interrupt during the write's own measurement
// does.
func TestRegisterInterruptedWhileItMeasuresHere(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	for _, args := range [][]string{{"register", "lake:new/"}, {"tag", "lake:other/", "team=a"}} {
		ctx, cancel := context.WithCancel(t.Context())
		interrupted, _ := proxied(t, served, before(func(r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/path/refresh/begin") {
				cancel()
				<-r.Context().Done()
			}
		}))
		var stdout, stderr bytes.Buffer
		root := New(nil, nil, &stdout, &stderr, BuildInfo{}, clientRunners)
		exit := Run(ctx, root, append(args, "--endpoint", interrupted.URL))
		want := "error: canceled; " + args[1] + " is registered\n"
		if exit != exitInterrupted || !strings.HasPrefix(stderr.String(), want) {
			t.Errorf("%v: exit %d, stderr %q; want exit %d and stderr beginning %q", args, exit, stderr.String(), exitInterrupted, want)
		}
	}
}

func startRemoteCLIServer(t *testing.T, clientsRead bool) *httptest.Server {
	t.Helper()
	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(filepath.Join(t.TempDir(), "home")), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	if clientsRead {
		backend.Service.SetPlacement(storage.Placement{DefaultBucketReader: storage.ReaderClient, ClientsRead: true})
	}
	served := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(served.Close)
	return served
}

func startMockWebHDFS(t *testing.T) *httptest.Server {
	t.Helper()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		op := r.URL.Query().Get("op")
		if op == "GETFILESTATUS" {
			_, _ = w.Write([]byte(`{"FileStatus":{"pathSuffix":"","type":"DIRECTORY","length":0,"modificationTime":1762938001000,"permission":"755","fileId":1,"owner":"hdfs","group":"supergroup","replication":0,"blockSize":0}}`))
			return
		}
		if op != "LISTSTATUS_BATCH" {
			http.Error(w, "unexpected op", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/webhdfs/v1/", "/webhdfs/v1":
			_, _ = w.Write([]byte(`{"DirectoryListing":{"partialListing":{"FileStatuses":{"FileStatus":[{"pathSuffix":"warehouse","type":"DIRECTORY","length":0,"modificationTime":1762938001000,"permission":"755","fileId":100,"owner":"hdfs","group":"supergroup","replication":0,"blockSize":0}]}},"remainingEntries":0}}`))
		case "/webhdfs/v1/warehouse":
			_, _ = w.Write([]byte(`{"DirectoryListing":{"partialListing":{"FileStatuses":{"FileStatus":[{"pathSuffix":"part-0.parquet","type":"FILE","length":1234,"modificationTime":1762938002000,"permission":"644","fileId":101,"owner":"hdfs","group":"supergroup","replication":3,"blockSize":134217728}]}},"remainingEntries":0}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mock.Close)
	return mock
}

func hostWithEnv(vars map[string]string) host {
	h := thisHost()
	h.env = func(k string) string {
		if v, ok := vars[k]; ok {
			return v
		}
		return ""
	}
	return h
}

// TestMarkerIgnoresRemoteFilesystem proves that a local .varveio-fs marker
// containing a remote Filesystem's fs_ ID never matches in markedPath (without
// VARVE_MACHINE) or markerHere (with VARVE_MACHINE) and never panics.
func TestMarkerIgnoresRemoteFilesystem(t *testing.T) {
	served := startRemoteCLIServer(t, true)

	added := runAgainst(t, served, "storage", "add", "hdfs://analytics", "--slug", "analytics", "-o", "json")
	if added.exit != 0 {
		t.Fatalf("storage add hdfs: %+v", added)
	}
	var res apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(added.stdout), &res); err != nil {
		t.Fatal(err)
	}

	if m := runAgainst(t, served, "machine", "add", "laptop"); m.exit != 0 {
		t.Fatalf("machine add laptop: %+v", m)
	}

	// Write a local marker file naming the remote fs_ ID.
	mountDir := t.TempDir()
	markerBody, err := json.Marshal(map[string]any{"version": 1, "filesystem_id": res.Storage.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mountDir, ".varveio-fs"), markerBody, 0o600); err != nil {
		t.Fatal(err)
	}

	// Without VARVE_MACHINE -> markedPath must reject (STORAGE_NOT_FOUND), not map to remote fs_.
	withoutEnv := runAgainstOn(t, hostWithEnv(nil), served, "--endpoint", served.URL, "show", mountDir, "-o", "json")
	if code, _ := errorCode(t, withoutEnv); withoutEnv.exit != 1 || code != "STORAGE_NOT_FOUND" {
		t.Fatalf("show local dir with remote marker (no VARVE_MACHINE) = %+v, want STORAGE_NOT_FOUND", withoutEnv)
	}

	// With VARVE_MACHINE=laptop -> markerHere must ignore the remote marker and not panic.
	withEnv := runAgainstOn(t, hostWithEnv(map[string]string{"VARVE_MACHINE": "laptop"}), served, "--endpoint", served.URL, "show", mountDir, "-o", "json")
	if code, _ := errorCode(t, withEnv); withEnv.exit != 1 || code != "STORAGE_NOT_FOUND" {
		t.Fatalf("show local dir with remote marker (VARVE_MACHINE=laptop) = %+v, want STORAGE_NOT_FOUND", withEnv)
	}
}

// TestClientHDFSListingAndURIAddressing verifies client-read HDFS listing via
// drop-off, HDFS URI target & inventory operand addressing, live-read refusal
// without inventory, and storage check without suggesting machine check.
func TestClientHDFSListingAndURIAddressing(t *testing.T) {
	served := startRemoteCLIServer(t, true)
	mockHDFS := startMockWebHDFS(t)

	// Add client-owned HDFS, import-only external, and an external storage with an
	// hdfs:// URI (must never collide with hdfs://analytics URI resolution).
	if run := runAgainst(t, served, "storage", "add", "hdfs://analytics", "--slug", "analytics", "--reader", "client"); run.exit != 0 {
		t.Fatalf("add hdfs: %+v", run)
	}
	if run := runAgainst(t, served, "storage", "add", "--external", "https://opendata.dwd.de/", "--slug", "dwd"); run.exit != 0 {
		t.Fatalf("add external: %+v", run)
	}
	if run := runAgainst(t, served, "storage", "add", "--external", "hdfs://analytics", "--slug", "ext-hdfs"); run.exit != 0 {
		t.Fatalf("add external with hdfs URI: %+v", run)
	}

	// Import-only external filesystem with no inventory must recommend inventory import, not create.
	lsExt := runAgainst(t, served, "ls", "dwd:")
	if lsExt.exit != 1 || !strings.Contains(lsExt.stderr, "inventory import") || strings.Contains(lsExt.stderr, "inventory create") {
		t.Fatalf("ls dwd: before inventory = %+v, want inventory import hint (not inventory create)", lsExt)
	}

	// Bug 6: ls without inventory must ask for inventory (never auto-request live).
	lsBefore := runAgainst(t, served, "ls", "hdfs://analytics", "-o", "json")
	if code, details := errorCode(t, lsBefore); lsBefore.exit != 1 || code != "INVENTORY_REQUIRED" || details["reason"] != "no_inventory" {
		t.Fatalf("ls hdfs before inventory = %+v, want INVENTORY_REQUIRED no_inventory", lsBefore)
	}

	// Bug 6: storage check on remote/external fs_ must NOT suggest varve machine check.
	for _, slug := range []string{"analytics", "dwd"} {
		chk := runAgainst(t, served, "storage", "check", slug)
		if chk.exit != 1 || strings.Contains(chk.stderr, "machine check") {
			t.Errorf("storage check %s = %+v, must fail without suggesting machine check", slug, chk)
		}
		chkJSON := runAgainst(t, served, "storage", "check", slug, "-o", "json")
		if code, _ := errorCode(t, chkJSON); chkJSON.exit != 1 || code != "STORAGE_NOT_LISTABLE" {
			t.Errorf("storage check %s -o json = %+v, want STORAGE_NOT_LISTABLE", slug, chkJSON)
		}
	}

	// Bug 4: inventoryStorageOperand accepts bare hdfs:// URI and rejects keyed URI.
	if op, err := inventoryStorageOperand(host{}, "hdfs://analytics"); err != nil || op != "hdfs://analytics" {
		t.Fatalf("inventoryStorageOperand(hdfs://analytics) = (%q, %v)", op, err)
	}
	if _, err := inventoryStorageOperand(host{}, "hdfs://analytics/warehouse"); err == nil {
		t.Fatal("inventoryStorageOperand unexpectedly accepted keyed hdfs://analytics/warehouse")
	}

	// Bug 2: inventory create on client-owned HDFS without NameNode env fails cleanly.
	noNN := runAgainstOn(t, hostWithEnv(nil), served, "--endpoint", served.URL, "inventory", "create", "hdfs://analytics")
	if noNN.exit != 1 || !strings.Contains(noNN.stderr, "VARVE_HDFS_NAMENODES_ANALYTICS") {
		t.Fatalf("inventory create hdfs without NameNodes = %+v, want helpful env var error", noNN)
	}

	// Bug 2: inventory create on client-owned HDFS with NameNode env lists on client and uploads via drop-off!
	envWithHDFS := hostWithEnv(map[string]string{"VARVE_HDFS_NAMENODES_ANALYTICS": mockHDFS.URL})
	created := runAgainstOn(t, envWithHDFS, served, "--endpoint", served.URL, "inventory", "create", "hdfs://analytics", "-o", "json")
	if created.exit != 0 {
		t.Fatalf("inventory create client HDFS = %+v", created)
	}
	var invRes apiv1.CreateInventoryResult
	if err := json.Unmarshal([]byte(created.stdout), &invRes); err != nil {
		t.Fatal(err)
	}
	if invRes.Inventory.Origin != apiv1.InventoryOriginClient || !invRes.Inventory.InUse || invRes.Inventory.Result == nil || invRes.Inventory.Result.FileCount != 1 || invRes.Inventory.Result.SizeBytes == nil || *invRes.Inventory.Result.SizeBytes != 1234 {
		t.Fatalf("client HDFS inventory = %+v, want origin=client in_use=true files=1 size=1234", invRes.Inventory)
	}

	// Bug 4: ls, du, summary, register, show, and inventory import all work with hdfs://analytics[/path]!
	if run := runAgainst(t, served, "ls", "hdfs://analytics", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"warehouse"`) {
		t.Fatalf("ls hdfs://analytics = %+v", run)
	}
	if run := runAgainst(t, served, "ls", "hdfs://analytics/warehouse", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"warehouse/part-0.parquet"`) {
		t.Fatalf("ls hdfs://analytics/warehouse = %+v", run)
	}
	if run := runAgainst(t, served, "du", "hdfs://analytics", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"size_bytes": 1234`) {
		t.Fatalf("du hdfs://analytics = %+v", run)
	}
	if run := runAgainst(t, served, "summary", "hdfs://analytics", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"size_bytes": 1234`) {
		t.Fatalf("summary hdfs://analytics = %+v", run)
	}
	if run := runAgainst(t, served, "register", "hdfs://analytics/warehouse", "-o", "json"); run.exit != 0 {
		t.Fatalf("register hdfs://analytics/warehouse = %+v", run)
	}
	if run := runAgainst(t, served, "show", "hdfs://analytics/warehouse", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"path": "warehouse"`) {
		t.Fatalf("show hdfs://analytics/warehouse = %+v", run)
	}
	ds := swathtest.Copy(t, swathtest.Dataset(t, swathtest.HDFSEntries))
	if run := runAgainst(t, served, "inventory", "import", "hdfs://analytics", ds, "-o", "json"); run.exit != 0 {
		t.Fatalf("inventory import hdfs://analytics = %+v", run)
	}
}
