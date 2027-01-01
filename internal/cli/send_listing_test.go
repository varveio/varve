// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/testtemp"
)

// The tests here send the listing of the Bucket lake of bucketHereRecord. The
// rules are in api/v1/spec/cli/sending-a-listing.md.

// offering makes the server's record offer drops, a JSON array. It passes
// every other request to hook, or on when that is nil.
func offering(drops string, hook proxyHook) proxyHook {
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/record":
			forwardEdited(w, r, forward, func(body []byte) []byte {
				var record map[string]any
				if err := json.Unmarshal(body, &record); err != nil {
					return body
				}
				record["server"].(map[string]any)["drop_offs"] = json.RawMessage(drops)
				edited, _ := json.Marshal(record)
				return edited
			})
		case hook != nil:
			hook(w, r, forward)
		default:
			forward.ServeHTTP(w, r)
		}
	}
}

// refuseWith answers with an error of code.
func refuseWith(w http.ResponseWriter, status int, code, message, details string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"error": {"code": %q, "message": %q, "details": %s, "request_id": "req-1"}}`, code, message, details)
}

// atSocket serves front's handler at a Unix socket and returns its endpoint.
func atSocket(t *testing.T, front *httptest.Server) string {
	t.Helper()
	skipUnixEndpoint(t)
	socket := filepath.Join(testtemp.SocketDirectory(t), "varve.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	served := &http.Server{Handler: front.Config.Handler}
	go func() { _ = served.Serve(listener) }()
	t.Cleanup(func() { _ = served.Close() })
	return "unix://" + socket
}

// TestHowAListingTravels has a row for each of the page's table of kinds, and
// for a listing that no kind takes. The listing takes over 1,000 bytes.
func TestHowAListingTravels(t *testing.T) {
	const (
		both       = `[{"kind": "server_folder", "max_bytes": 1000000}, {"kind": "upload", "max_bytes": 1000000}]`
		smallFirst = `[{"kind": "upload", "max_bytes": 1000}, {"kind": "server_folder", "max_bytes": 1000000}]`
		small      = `[{"kind": "upload", "max_bytes": 1000}, {"kind": "server_folder", "max_bytes": 900}]`
		folder     = `[{"kind": "server_folder", "max_bytes": 1000000}]`
		socketStep = "  to send it on the server's machine: use the server's socket as the endpoint\n"
	)
	for _, test := range []struct {
		name, endpoint, offers, variable, machine string
		want                                      string // The kind, or "" for a refusal of the size.
		limit, step                               string

		// unknown has the server fail to say what machine that is.
		unknown bool
	}{
		{name: "http", endpoint: "http", offers: both, want: "upload"},
		{name: "a socket", endpoint: "socket", offers: both, want: "upload"},
		{name: "a socket, past what an upload takes", endpoint: "socket", offers: smallFirst, want: "server_folder"},
		{name: "a socket, no upload offered", endpoint: "socket", offers: folder, want: "server_folder"},
		{name: "no endpoint", offers: both, want: "server_folder"},
		{name: "the variable, http", endpoint: "http", offers: both, variable: "server_folder", want: "server_folder"},
		{name: "the variable, no endpoint", offers: both, variable: "upload", want: "upload"},
		{name: "the variable, another machine", endpoint: "socket", offers: both, variable: "server_folder", machine: "far", want: "server_folder"},
		{name: "http, a machine that cannot be looked up", endpoint: "http", offers: both, machine: "far", unknown: true, want: "upload"},
		{name: "a socket, a machine that cannot be looked up", endpoint: "socket", offers: both, machine: "far", unknown: true, want: "upload"},
		{name: "http, too large", endpoint: "http", offers: smallFirst, limit: "1000 B", step: socketStep},
		{name: "http, too large, another machine", endpoint: "http", offers: smallFirst, machine: "far", limit: "1000 B"},
		{name: "a socket, too large, another machine", endpoint: "socket", offers: smallFirst, machine: "far", limit: "1000 B"},
		{name: "a socket, too large for both", endpoint: "socket", offers: small, limit: "1000 B"},
		{name: "the variable, too large", endpoint: "socket", offers: smallFirst, variable: "upload", limit: "1000 B"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Without an endpoint, a command reads a disk that is here for another
			// machine, and no Bucket, which its own server reads.
			var served *httptest.Server
			h := thisHost()
			storage := "lake"
			if test.endpoint == "" {
				var disks [2]string
				disks, served = diskHereRecord(t, service.Home(t.TempDir()))
				h = disksHost(disks)
				storage = "scratch"
			} else {
				_, served, _ = bucketHereRecord(t)
			}
			var kinds []string
			front, log := proxied(t, served, offering(test.offers, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
				if strings.HasSuffix(r.URL.Path, "/drop-offs") {
					var asked struct{ Kind, Origin string }
					if err := json.Unmarshal(requestBody(r), &asked); err != nil || asked.Origin != "client" {
						t.Errorf("reserveDropOff of %+v, %v, want the origin client", asked, err)
					}
					kinds = append(kinds, asked.Kind)
				}
				if test.unknown && r.URL.Path == "/api/v1/machines/"+test.machine {
					refuseWith(w, http.StatusInternalServerError, "INTERNAL", "internal error", `{}`)
					return
				}
				if test.endpoint == "" {
					// The proxy's 100 Continue is no answer in process.
					r.Header.Del("Expect")
				}
				forward.ServeHTTP(w, r)
			}))
			t.Setenv("VARVE_DROP_OFF_KIND", test.variable)
			t.Setenv(machineVariable, test.machine)
			t.Setenv("VARVE_ENDPOINT", "")
			var connect Connect
			switch test.endpoint {
			case "http":
				t.Setenv("VARVE_ENDPOINT", front.URL)
			case "socket":
				t.Setenv("VARVE_ENDPOINT", atSocket(t, front))
			default:
				connect = connectHandler(t, front.Config.Handler)
			}
			run := runConnectedOn(t, h, "", connect, connect, "inventory", "create", storage)
			if test.want != "" {
				if run.exit != 0 || !slices.Equal(kinds, []string{test.want}) {
					t.Fatalf("inventory create = %+v, by %q, want it by %s", run, kinds, test.want)
				}
				if uploads := strings.Contains(strings.Join(log.take(), "\n"), "PUT /api/v1/storage/"); uploads != (test.want == "upload") {
					t.Errorf("files were uploaded: %t, by %s", uploads, test.want)
				}
				return
			}
			if len(kinds) != 0 {
				t.Errorf("drop-offs were reserved by %q, want none for a listing no kind takes", kinds)
			}
			before, after, cut := strings.Cut(run.stderr, " KiB, ")
			if run.exit != 1 || !cut || !strings.HasPrefix(before, "error: the listing is ") || after != "and this server takes at most "+test.limit+" from this client\n"+test.step {
				t.Errorf("inventory create = %+v, want at most %s and the step %q", run, test.limit, test.step)
			}
		})
	}
}

// TestNoListingIsMadeThatCannotBeSent refuses before anything is listed, by
// each command that sends a listing, with the page's codes and sentences.
func TestNoListingIsMadeThatCannotBeSent(t *testing.T) {
	const both = `[{"kind": "upload", "max_bytes": 1000000}, {"kind": "server_folder", "max_bytes": 1000000}]`
	for _, test := range []struct {
		name, offers, variable string
		want                   commandRun
	}{
		{"none offered", `[]`, "", commandRun{stderr: "error: this server takes no listing from a client\n", exit: 1}},
		{"the variable's is not offered", `[{"kind": "upload", "max_bytes": 1000000}]`, "server_folder",
			commandRun{stderr: "error: this server does not offer the drop-off server_folder, which VARVE_DROP_OFF_KIND names\n", exit: 1}},
		{"no kind", both, "tar", commandRun{stderr: "error: VARVE_DROP_OFF_KIND: \"tar\" is not upload or server_folder\n", exit: 2}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, served, _ := bucketHereRecord(t)
			front, log := proxied(t, served, offering(test.offers, nil))
			t.Setenv("VARVE_DROP_OFF_KIND", test.variable)
			sent := store.Requests()
			for _, args := range [][]string{{"inventory", "create", "lake"}, {"refresh", "lake:"}} {
				run := runAgainst(t, front, args...)
				want := test.want
				if want.exit == 2 {
					want.stderr += "  see: varve " + strings.Join(args[:len(args)-1], " ") + " --help\n"
				}
				run.check(t, want)
			}
			if requests := store.Requests() - sent; requests != 0 {
				t.Errorf("the Bucket was sent %d requests, want none", requests)
			}
			if log.count("POST ") != 0 {
				t.Errorf("the server was sent %q, want no POST", log.take())
			}
			// A command that sends no listing does not read the variable.
			if run := runAgainst(t, front, "storage", "list"); run.exit != 0 {
				t.Errorf("storage list = %+v", run)
			}
		})
	}
}

// TestASendIsMadeAgain has the server busy, a recorded commit answered
// INTERNAL, and the answers to a file and to the commit lost. One inventory is
// recorded, and the client is told of that one.
func TestASendIsMadeAgain(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	var uploads, commits atomic.Int32
	var bodies []string
	front, log := proxied(t, served, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		lose := func() {
			forward.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		switch {
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/files"):
			switch uploads.Add(1) {
			case 1:
				refuseWith(w, http.StatusServiceUnavailable, "UNAVAILABLE", "busy", `{}`)
				return
			case 2:
				lose()
			}
		case strings.HasSuffix(r.URL.Path, "/inventories/commit"):
			bodies = append(bodies, string(requestBody(r)))
			switch commits.Add(1) {
			case 1:
				refuseWith(w, http.StatusServiceUnavailable, "UNAVAILABLE", "busy", `{}`)
				return
			case 2:
				forward.ServeHTTP(httptest.NewRecorder(), r)
				refuseWith(w, http.StatusInternalServerError, "INTERNAL", "internal error", `{}`)
				return
			case 3:
				lose()
			}
		}
		forward.ServeHTTP(w, r)
	})
	sent := decoded[apiv1.CreateInventoryResult](t, runAgainst(t, front, "inventory", "create", "lake", "-o", "json"))
	if sent.Created || !sent.Inventory.InUse {
		t.Errorf("inventory create = %+v, want the inventory of the commit answered INTERNAL, in use", sent)
	}
	// The manifest three times, and the listing's one part.
	if uploads.Load() != 4 || commits.Load() != 4 {
		t.Errorf("%d uploads and %d commits, want 4 and 4: %q", uploads.Load(), commits.Load(), log.take())
	}
	if len(slices.Compact(slices.Clone(bodies))) != 1 {
		t.Errorf("the commits were %q, want the same handle and digest each time", bodies)
	}
	if listed := runAgainst(t, served, "inventory", "list", "lake", "-o", "json"); !strings.Contains(listed.stdout, `"total": 1`) {
		t.Errorf("inventory list = %+v, want one inventory", listed)
	}
}

// TestPersistently has the page's bounds: once a second for at most a minute
// while the server is busy, and once more after a connection that ended. Of
// INTERNAL, only the server's own answer to a commit is waited out.
func TestPersistently(t *testing.T) {
	client := httptest.NewServer(http.NotFoundHandler())
	endpoint := client.URL
	client.Close()
	remote, err := apiclient.Remote(endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, lost := remote.GetRecordWithResponse(t.Context(), nil)
	busy := apierr.New(apierr.CodeUnavailable, "busy", nil)
	proxy := apierr.New(apierr.CodeUnavailable, "the server is unavailable right now", map[string]any{"status": 503})
	refused := apierr.New(apierr.CodeInvalidRequest, "no", nil)
	fault := apierr.New(apierr.CodeInternal, "internal error", nil)
	redirect := apierr.New(apierr.CodeInternal, "the server answered with a redirect", nil).WithHTTPStatus(http.StatusFound)
	for _, test := range []struct {
		name  string
		fails func(call int) error
		calls int
		took  time.Duration
		want  error
	}{
		{"answered", func(int) error { return nil }, 1, 0, nil},
		{"refused", func(int) error { return refused }, 1, 0, refused},
		{"busy for three seconds", func(call int) error {
			if call > 3 {
				return nil
			}
			return busy
		}, 4, 3 * time.Second, nil},
		{"always busy", func(int) error { return busy }, 61, time.Minute, busy},
		{"unavailable by another server's word", func(int) error { return proxy }, 1, 0, proxy},
		{"busy, then INTERNAL, within one minute", func(call int) error {
			if call <= 30 {
				return busy
			}
			return fault
		}, 61, time.Minute, fault},
		{"redirected", func(int) error { return redirect }, 1, 0, redirect},
		{"lost once", func(call int) error {
			if call == 1 {
				return lost
			}
			return nil
		}, 2, 0, nil},
		{"always lost", func(int) error { return lost }, 2, 0, lost},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				began, calls := time.Now(), 0
				_, err := persistently(t.Context(), untoldCommit, nil, func() (int, error) {
					calls++
					return calls, test.fails(calls)
				})
				if calls != test.calls || !errors.Is(err, test.want) || time.Since(began) != test.took {
					t.Errorf("%d calls in %s, %v, want %d in %s, %v", calls, time.Since(began), err, test.calls, test.took, test.want)
				}
			})
		})
	}
	t.Run("interrupted while it waits", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer stop()
			if _, err := persistently(ctx, untoldCommit, nil, func() (int, error) { return 0, busy }); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("persistently = %v, want the context's end", err)
			}
		})
	})

	timeout := apierr.New(apierr.CodeUnavailable, "timed out", nil).WithHTTPStatus(http.StatusRequestTimeout)
	proxyTimeout := apierr.New(apierr.CodeUnavailable, "proxy timed out", map[string]any{"status": http.StatusRequestTimeout}).WithHTTPStatus(http.StatusRequestTimeout)
	for _, test := range []struct {
		name  string
		fails func(call int) error
		calls int
		want  error
	}{
		{"retryOnce INTERNAL retried once", func(call int) error {
			if call == 1 {
				return fault
			}
			return nil
		}, 2, nil},
		{"retryOnce 408 retried once", func(call int) error {
			if call == 1 {
				return timeout
			}
			return nil
		}, 2, nil},
		{"retryOnce proxy 408 not retried", func(int) error { return proxyTimeout }, 1, proxyTimeout},
		{"retryOnce lost answer and INTERNAL share one retry", func(call int) error {
			if call == 1 {
				return lost
			}
			return fault
		}, 2, fault},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				_, err := persistently(t.Context(), busyServer, completeRetryOnce, func() (int, error) {
					calls++
					return calls, test.fails(calls)
				})
				if calls != test.calls || !errors.Is(err, test.want) {
					t.Errorf("%d calls, %v, want %d, %v", calls, err, test.calls, test.want)
				}
			})
		})
	}
}

// TestGivingUpOnACommit has the server fail the commit for the whole minute.
// The command says that the listing may have been recorded and how to look,
// not to run it again, but for a commit whose inventory failed: that one is
// sent again too, and nothing is in doubt. A file answered INTERNAL is not sent again, and nothing
// of it was recorded.
func TestGivingUpOnACommit(t *testing.T) {
	const (
		commit = "POST /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/inventories/commit"
		file   = "PUT /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/drop-offs/h/files"
		look   = "; the listing may have been recorded, so look before you send it again\n" +
			"  to see what is recorded: varve inventory list work\n"
		fault = "  this is a fault in varve; --verbose shows the request\n" +
			"  report it with varve version output at https://github.com/varveio/varve/issues\n"
	)
	const failedSend = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "imported", "files_kept": "in_record", "refreshable": false, "status": "failed", "in_use": false, "progress": null, "result": null, "use_error": null, "error": {"code": "UNAVAILABLE", "message": "the server's own words", "details": {}, "request_id": null}}`
	listing := testtemp.ResolvedDir(t)
	if err := os.WriteFile(filepath.Join(listing, "manifest.json"), []byte(`{"parts": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, route string
		answer      standInAnswer
		stderr      string
		times       int
		took        time.Duration
	}{
		{"INTERNAL", commit, refusal(http.StatusInternalServerError, "INTERNAL", `{}`), "error: the server's own words" + look + fault, 61, time.Minute},
		{"UNAVAILABLE", commit, refusal(http.StatusServiceUnavailable, "UNAVAILABLE", `{}`), "error: the server's own words" + look, 61, time.Minute},
		{"an inventory failed with UNAVAILABLE", commit, standInAnswer{http.StatusCreated, started(failedSend)}, "error: the server's own words\n", 61, time.Minute},
		{"INTERNAL to a file", file, refusal(http.StatusInternalServerError, "INTERNAL", `{}`), "error: the server's own words\n" + fault, 1, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			served, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/record":                                     {ok(`{"server": {"read_only": false, "features": [], "drop_offs": [{"kind": "upload", "max_bytes": 1000}]}}`)},
				"GET /api/v1/storage/work":                               {ok(standInWork)},
				"POST /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/drop-offs": {{http.StatusCreated, `{"handle": "h", "kind": "upload", "put_at": null, "expires_at": "2026-11-27T10:00:00.000000000Z"}`}},
				file:       {ok(`{"name": "manifest.json", "bytes": 13}`)},
				test.route: {test.answer},
			})
			t.Setenv("VARVE_ENDPOINT", "")
			t.Setenv("VARVE_DROP_OFF_KIND", "upload")
			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				connect := connectHandler(t, served.Config.Handler)
				runConnected(t, "", connect, connect, "inventory", "import", "work", listing).check(t, commandRun{stderr: test.stderr, exit: 1})
				if took := time.Since(began); took != test.took {
					t.Errorf("the command took %s, want %s", took, test.took)
				}
			})
			if times := len(stand.queries(test.route)); times != test.times {
				t.Errorf("%s was sent %d times, want %d", test.route, times, test.times)
			}
		})
	}
}

// TestAServerFolderThatCannotBeWritten gives the command a folder that already
// holds a file of the listing. The file is not written over, and another
// drop-off is reserved, once.
func TestAServerFolderThatCannotBeWritten(t *testing.T) {
	for _, failures := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d times", failures), func(t *testing.T) {
			_, served, _ := bucketHereRecord(t)
			var putAt []string
			front, _ := proxied(t, served, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
				if !strings.HasSuffix(r.URL.Path, "/drop-offs") {
					forward.ServeHTTP(w, r)
					return
				}
				forwardEdited(w, r, forward, func(body []byte) []byte {
					var made struct {
						PutAt string `json:"put_at"`
					}
					if err := json.Unmarshal(body, &made); err != nil {
						t.Error(err)
					}
					putAt = append(putAt, made.PutAt)
					if len(putAt) <= failures {
						if err := os.WriteFile(filepath.Join(made.PutAt, "manifest.json"), []byte("there"), 0o600); err != nil {
							t.Error(err)
						}
					}
					return body
				})
			})
			t.Setenv("VARVE_DROP_OFF_KIND", "server_folder")
			run := runAgainst(t, front, "inventory", "create", "lake")
			if len(putAt) != 2 {
				t.Fatalf("%d drop-offs were reserved, want 2: %+v", len(putAt), run)
			}
			if content, err := os.ReadFile(filepath.Join(putAt[0], "manifest.json")); err != nil || string(content) != "there" {
				t.Errorf("the file that was there = %q, %v, want it kept", content, err)
			}
			if failures == 1 {
				if run.exit != 0 {
					t.Errorf("inventory create = %+v, want the second drop-off committed", run)
				}
				return
			}
			// The reason is the system's own words.
			folder, err := localfs.OpenFolder(putAt[1])
			if err != nil {
				t.Fatal(err)
			}
			defer folder.Close()
			_, err = folder.CreateFile("manifest.json")
			var taken *fs.PathError
			if !errors.As(err, &taken) {
				t.Fatalf("CreateFile of a file that is there = %v", err)
			}
			run.check(t, commandRun{stderr: "error: the listing cannot be written to " + putAt[1] + ": " + taken.Err.Error() + "\n", exit: 1})
		})
	}
}

// TestWhatACommitAnswersIsPrinted checks the steps printed for each answer
// that has one.
func TestWhatACommitAnswersIsPrinted(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	at := func(answer proxyHook) *httptest.Server {
		front, _ := proxied(t, served, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
			if strings.HasSuffix(r.URL.Path, "/inventories/commit") {
				answer(w, r, forward)
				return
			}
			forward.ServeHTTP(w, r)
		})
		return front
	}

	spent := at(func(w http.ResponseWriter, r *http.Request, _ http.Handler) {
		refuseWith(w, http.StatusBadRequest, "INVALID_REQUEST", "the handle names no open drop-off", `{"field": "handle", "reason": "handle_not_valid"}`)
	})
	runAgainst(t, spent, "inventory", "create", "lake").check(t, commandRun{
		stderr: "error: the handle names no open drop-off\n  to send the listing again: run the command again\n", exit: 1})

	refused := at(func(w http.ResponseWriter, r *http.Request, _ http.Handler) {
		refuseWith(w, http.StatusBadRequest, "INVALID_INVENTORY", "a part is not the one the manifest names", `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "location": null, "reason": "part_mismatch", "part": "data/p"}`)
	})
	runAgainst(t, refused, "inventory", "create", "lake").check(t, commandRun{
		stderr: "error: a part is not the one the manifest names\n", exit: 1})

	deleted, _ := proxied(t, served, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/inventories/inv_") {
			refuseWith(w, http.StatusNotFound, "INVENTORY_NOT_FOUND", "no inventory has this ID", `{"inventory": "inv_d6jf8q0fctc5g3p2m7k0"}`)
			return
		}
		forward.ServeHTTP(w, r)
	})
	runAgainst(t, deleted, "inventory", "create", "lake").check(t, commandRun{
		stderr: "error: no inventory has this ID\n  to see what is recorded: varve inventory list lake\n", exit: 1})

	var id string
	unfinished, _ := proxied(t, served, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method != http.MethodGet || !strings.Contains(r.URL.Path, "/inventories/inv_") {
			forward.ServeHTTP(w, r)
			return
		}
		forwardEdited(w, r, forward, func(body []byte) []byte {
			var inventory map[string]any
			if err := json.Unmarshal(body, &inventory); err != nil {
				t.Error(err)
			}
			if inventory["status"] != "completed" {
				return body
			}
			id = inventory["id"].(string)
			inventory["in_use"] = false
			inventory["use_error"] = map[string]any{"code": "INVENTORY_NOT_USABLE", "message": "the server did not finish putting it in use",
				"details": map[string]any{"storage_id": inventory["storage_id"], "inventory_id": id, "reason": "use_not_finished"}, "request_id": nil}
			edited, _ := json.Marshal(inventory)
			return edited
		})
	})
	for _, args := range [][]string{{"inventory", "create", "lake"}, {"refresh", "lake:"}} {
		run := runAgainst(t, unfinished, args...)
		want := "note: this listing does not record which S3 partition or endpoint it was made against; it was matched to lake by name\n" +
			"error: " + id + " was not put in use: the server did not finish putting it in use\n  to put it in use: varve inventory use " + id + "\n"
		if run.exit != 1 || run.stderr != want || !strings.HasPrefix(run.stdout, id) {
			t.Errorf("%v = %+v, want %s printed, exit 1 and %q", args, run, id, want)
		}
	}
}

// TestASendLeavesNoFolderBehind ends a send by a success and by a refusal.
func TestASendLeavesNoFolderBehind(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	front, _ := proxied(t, served, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/drop-offs") {
			refuseWith(w, http.StatusServiceUnavailable, "UNAVAILABLE", "too many", `{}`)
			return
		}
		forward.ServeHTTP(w, r)
	})
	runAgainst(t, front, "inventory", "create", "lake").check(t, commandRun{stderr: "error: too many\n", exit: 1})
	runAgainst(t, served, "inventory", "create", "lake").succeeds(t, "inventory", "create", "lake")
	if entries, err := os.ReadDir(temporary); err != nil || len(entries) != 0 {
		t.Errorf("the temporary folder holds %v, %v, want nothing", entries, err)
	}
}

// TestTheTraceShowsNoHandle sends a listing with --verbose.
func TestTheTraceShowsNoHandle(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	var handle string
	front, _ := proxied(t, served, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if _, given, found := strings.Cut(r.URL.Path, "/drop-offs/"); found {
			handle, _, _ = strings.Cut(given, "/")
		}
		forward.ServeHTTP(w, r)
	})
	run := runAgainst(t, front, "--verbose", "inventory", "create", "lake")
	if run.exit != 0 || handle == "" || strings.Contains(run.stderr, handle) || !strings.Contains(run.stderr, "/drop-offs/[redacted]/files?name=manifest.json\n") {
		t.Errorf("inventory create --verbose = %+v, want each upload traced without the handle", run)
	}
}

// listingOf is a listing of disk, in a folder of its own.
func listingOf(t *testing.T, disk string) string {
	t.Helper()
	folder := filepath.Join(testtemp.ResolvedDir(t), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: disk, Output: folder, Metadata: "stat", OneFileSystem: true}); err != nil {
		t.Fatal(err)
	}
	return folder
}

// TestImportOfAFolder imports the listing in a folder by each kind of
// drop-off. A second import of it records a second inventory, and says nothing
// of the first, also when the answer to its commit is lost and the repeat of
// the commit is answered created false.
func TestImportOfAFolder(t *testing.T) {
	disks, served := diskHereRecord(t, service.Home(t.TempDir()))
	folder := listingOf(t, disks[0])
	digest := manifestDigestIn(t, folder)
	t.Chdir(filepath.Dir(folder))
	ids := map[string]bool{}
	for _, test := range []struct {
		name, kind string
		args       []string
		use        any
		lost       bool
	}{
		{"a relative path, http", "upload", []string{"listing"}, nil, false},
		{"a file:// URI, no endpoint", "server_folder", []string{fileuri.FromPath(folder), "--no-use"}, false, false},
		{"the digest it has", "upload", []string{folder, "--expected-digest", digest}, nil, false},
		{"the answer to the commit lost", "upload", []string{folder}, nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var reserved, committed map[string]any
			lost := test.lost
			front, _ := proxied(t, served, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/drop-offs"):
					_ = json.Unmarshal(requestBody(r), &reserved)
				case strings.HasSuffix(r.URL.Path, "/inventories/commit"):
					_ = json.Unmarshal(requestBody(r), &committed)
					if lost {
						lost = false
						forward.ServeHTTP(httptest.NewRecorder(), r)
						panic(http.ErrAbortHandler)
					}
				}
				r.Header.Del("Expect")
				forward.ServeHTTP(w, r)
			})
			var connect Connect
			if test.kind == "upload" {
				t.Setenv("VARVE_ENDPOINT", front.URL)
			} else {
				t.Setenv("VARVE_ENDPOINT", "")
				connect = connectHandler(t, front.Config.Handler)
			}
			run := runConnected(t, "", connect, connect, append([]string{"inventory", "import", "scratch"}, test.args...)...)
			id, _, _ := strings.Cut(run.stdout, " ")
			if run.exit != 0 || strings.Contains(run.stderr, "error") || strings.Contains(run.stderr, "already imported") || !strings.Contains(run.stdout, "\nFiles kept:     in record\n") || !strings.Contains(run.stdout, "\nImported from:  "+folder+"\n") {
				t.Fatalf("inventory import = %+v, want a copy of %s", run, folder)
			}
			if reserved["kind"] != test.kind || reserved["origin"] != "imported" {
				t.Errorf("reserveDropOff of %v, want the kind %s and the origin imported", reserved, test.kind)
			}
			if _, given := committed["location"]; given || committed["imported_from"] != folder || committed["manifest_digest"] != digest || committed["use"] != test.use {
				t.Errorf("commitInventory of %v, want %s with use %v", committed, digest, test.use)
			}
			ids[id] = true
		})
	}
	if len(ids) != 4 {
		t.Errorf("the imports recorded %v, want four inventories", ids)
	}
	if now := manifestDigestIn(t, folder); now != digest {
		t.Errorf("the folder's manifest is %s now, was %s", now, digest)
	}
}

func manifestDigestIn(t *testing.T, folder string) string {
	t.Helper()
	opened, err := localfs.OpenFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	held, err := swathlist.HoldListing(opened)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	return "sha256:" + held.ManifestSHA256
}

// TestImportOfAFolderIsRefused refuses a folder that holds no listing before a
// drop-off is reserved. A word that can hold a password is not echoed.
func TestImportOfAFolderIsRefused(t *testing.T) {
	disks, served := diskHereRecord(t, service.Home(t.TempDir()))
	listing := listingOf(t, disks[0])
	digest, other := manifestDigestIn(t, listing), "sha256:"+strings.Repeat("0", 64)
	empty, partial, corrupt := testtemp.ResolvedDir(t), testtemp.ResolvedDir(t), testtemp.ResolvedDir(t)
	for name, content := range map[string]string{
		filepath.Join(partial, "manifest.json"): `{"parts": [{"path": "data/p"}]}`,
		filepath.Join(corrupt, "manifest.json"): `{"parts"`,
	} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(empty, "missing@2026")
	front, log := proxied(t, served, nil)
	for _, test := range []struct {
		typed, digest, reason, sentence string
		hidden                          bool
	}{
		{missing, "", "location_unreadable", missing + " cannot be read: ", false},
		{empty, "", "not_a_listing", empty + " holds no listing: manifest.json is not there", false},
		{partial, "", "not_a_listing", partial + " holds no listing: data/p is not there", false},
		{corrupt, "", "not_a_listing", corrupt + " holds no listing: manifest.json is not a listing's manifest", false},
		{listing, other, "digest_mismatch", "the manifest at " + listing + " has the digest " + digest + ", not " + other, false},
		{"//user%3ADEMO_TOKEN@host/listing", "", "location_unreadable", "the location cannot be read: ", true},
		{"USER:DEMO_TOKEN@host/listing", "", "location_unreadable", "the location cannot be read: ", true},
		{"HTTPS://user:DEMO_TOKEN@host/listing", "", "", "", true},
	} {
		t.Run(test.sentence, func(t *testing.T) {
			args := []string{"inventory", "import", "scratch", test.typed}
			if test.digest != "" {
				args = append(args, "--expected-digest", test.digest)
			}
			log.take()
			runHost := thisHost()
			if strings.HasPrefix(test.typed, "//") {
				runHost = posixHost()
			}
			run := runAgainstOn(t, runHost, front, args...)
			asJSON := runAgainstOn(t, runHost, front, append(args, "-o", "json")...)
			if test.reason != "" {
				// The system's own words end the sentence of a folder that cannot be
				// read.
				said, whole := strings.CutPrefix(run.stderr, "error: "+test.sentence)
				if run.exit != 1 || run.stdout != "" || !whole || (said == "\n") == strings.HasSuffix(test.sentence, ": ") {
					t.Errorf("inventory import = %+v, want %q, exit 1", run, test.sentence)
				}
				location := any(test.typed)
				if test.hidden {
					location = "[redacted]"
				}
				if code, details := errorCode(t, asJSON); code != "INVALID_INVENTORY" || details["reason"] != test.reason || details["location"] != location || !strings.HasPrefix(fmt.Sprint(details["storage_id"]), "fs_") {
					t.Errorf("-o json = %s %v, want INVALID_INVENTORY, %s at %v", code, details, test.reason, location)
				}
			}
			if strings.Contains(run.stderr+asJSON.stderr, "DEMO_TOKEN") {
				t.Errorf("the refusals %q and %q echo the password", run.stderr, asJSON.stderr)
			}
			if posts := log.count("POST "); posts != 0 {
				t.Errorf("%d requests were posted, want none", posts)
			}
		})
	}
}

// TestImportFollowsNoLinkAtItsSource imports a listing by a path with a link
// in it, and one whose own files are behind a link. Nothing is sent. A path
// with no link is taken.
func TestImportFollowsNoLinkAtItsSource(t *testing.T) {
	disks, served := diskHereRecord(t, service.Home(t.TempDir()))
	listing := listingOf(t, disks[0])
	base := testtemp.ResolvedDir(t)
	copied := func(name string) string {
		folder := filepath.Join(base, name)
		if err := os.CopyFS(folder, os.DirFS(listing)); err != nil {
			t.Fatal(err)
		}
		return folder
	}
	real := copied(filepath.Join("real", "listing"))
	if err := os.Mkdir(filepath.Join(base, "sel"), 0o700); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, filepath.Join("..", "real"), filepath.Join(base, "sel", "via"))
	testtemp.DirectoryLink(t, real, filepath.Join(base, "itself"))
	parted := copied("parted")
	if err := os.Rename(filepath.Join(parted, "data"), filepath.Join(parted, "moved")); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, "moved", filepath.Join(parted, "data"))

	const link = " cannot be read: not a folder, or a link to one"
	front, log := proxied(t, served, nil)
	for _, test := range []struct{ name, folder, refused string }{
		{"no link", real, ""},
		{"a link on the way", filepath.Join(base, "sel", "via", "listing"), link},
		{"a link itself", filepath.Join(base, "itself"), link},
		{"a link to its parts", parted, " holds no listing: data/part-00000.parquet is not a regular file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			log.take()
			run := runAgainst(t, front, "inventory", "import", "scratch", test.folder)
			if test.refused == "" {
				if run.exit != 0 || !strings.Contains(run.stdout, "\nImported from:  "+test.folder+"\n") {
					t.Errorf("inventory import = %+v, want a copy", run)
				}
				return
			}
			if want := "error: " + test.folder + test.refused + "\n"; run.exit != 1 || run.stderr != want {
				t.Errorf("inventory import = %+v, want exit 1 and %q", run, want)
			}
			if posts := log.count("POST "); posts != 0 {
				t.Errorf("%d requests were posted, want none", posts)
			}
		})
	}
}

// TestImportOfAFolderFromAReadOnlyServer has the page's sentence for import.
func TestImportOfAFolderFromAReadOnlyServer(t *testing.T) {
	record := `{"server": {"read_only": true, "features": [], "drop_offs": []}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{"GET /api/v1/record": {ok(record)}, "GET /api/v1/storage/work": {ok(standInWork)}})
	runAgainst(t, server, "inventory", "import", "work", t.TempDir()).check(t, commandRun{stderr: "error: the server is read-only, so it takes no listing\n", exit: 1})
}

// TestNoLinkIsFollowedInAServerFolder puts a link in the way of the files that
// the command writes, at each place below the record's home. The listing goes
// nowhere, and the command says that it cannot write there.
func TestNoLinkIsFollowedInAServerFolder(t *testing.T) {
	for _, test := range []struct {
		name string
		// linked is the folder that a link replaces, for the put_at given.
		linked func(putAt string) string
		// server is whether the server too then finds the link, when another
		// drop-off is reserved.
		server bool
	}{
		{"put_at", func(putAt string) string { return putAt }, false},
		{"the drop-off", filepath.Dir, false},
		{"the storage's drop-offs", func(putAt string) string { return filepath.Dir(filepath.Dir(putAt)) }, true},
		{"the parts' folder", func(putAt string) string { return filepath.Join(putAt, "data") }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, served, _ := bucketHereRecord(t)
			elsewhere := t.TempDir()
			var putAt string
			front, log := proxied(t, served, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
				if !strings.HasSuffix(r.URL.Path, "/drop-offs") {
					forward.ServeHTTP(w, r)
					return
				}
				forwardEdited(w, r, forward, func(body []byte) []byte {
					var made struct {
						PutAt string `json:"put_at"`
					}
					if err := json.Unmarshal(body, &made); err != nil {
						t.Error(err)
					}
					if made.PutAt == "" {
						return body // The server follows no link either.
					}
					putAt = made.PutAt
					linked := test.linked(putAt)
					if err := os.Rename(linked, linked+".aside"); err != nil && !os.IsNotExist(err) {
						t.Error(err)
					}
					testtemp.DirectoryLink(t, elsewhere, linked)
					// What put_at names is there, by the link.
					if below, err := filepath.Rel(linked, putAt); err == nil && !strings.HasPrefix(below, "..") {
						if err := os.MkdirAll(filepath.Join(elsewhere, below), 0o700); err != nil {
							t.Error(err)
						}
					}
					return body
				})
			})
			t.Setenv("VARVE_DROP_OFF_KIND", "server_folder")
			run := runAgainst(t, front, "inventory", "create", "lake")
			if test.server {
				if run.exit != 1 || !strings.HasPrefix(run.stderr, "error: internal error\n") {
					t.Errorf("inventory create = %+v, want the server's failure to reserve another", run)
				}
			} else if want := "error: the listing cannot be written to " + putAt + ": not a folder, or a link to one\n"; run.exit != 1 || run.stderr != want {
				t.Errorf("inventory create = %+v, want exit 1 and %q", run, want)
			}
			err := filepath.WalkDir(elsewhere, func(path string, entry os.DirEntry, err error) error {
				if err == nil && !entry.IsDir() {
					t.Errorf("the command wrote %s through the link", path)
				}
				return err
			})
			if err != nil {
				t.Error(err)
			}
			if commits := strings.Count(strings.Join(log.take(), "\n"), "/inventories/commit"); commits != 0 {
				t.Errorf("%d commits were sent, want none", commits)
			}
		})
	}
}

// TestAMachineThatDecidesAndCannotBeLookedUp has a listing that only a
// server_folder takes, at a socket. Whether the command is on the server's
// machine then decides, and the failure to look it up is the answer.
func TestAMachineThatDecidesAndCannotBeLookedUp(t *testing.T) {
	_, served, _ := bucketHereRecord(t)
	front, log := proxied(t, served, offering(`[{"kind": "server_folder", "max_bytes": 1000000}]`, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.URL.Path == "/api/v1/machines/far" {
			refuseWith(w, http.StatusBadRequest, "INVALID_REQUEST", "the machine cannot be looked up", `{}`)
			return
		}
		forward.ServeHTTP(w, r)
	}))
	t.Setenv(machineVariable, "far")
	t.Setenv("VARVE_ENDPOINT", atSocket(t, front))
	runConnected(t, "", nil, nil, "inventory", "create", "lake").check(t, commandRun{stderr: "error: the machine cannot be looked up\n", exit: 1})
	if reserved := log.count("POST "); reserved != 0 {
		t.Errorf("the server was sent %q, want no POST", log.take())
	}
}
