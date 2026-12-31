// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// standInListing is the listing of standInPending on its way, as
// getInventory first answers it in heldRefresh.
const standInListing = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "running", "in_use": false, "attempt_started_at": "2026-11-20T10:00:00.000000000Z", "progress": {"entry_count": 31200, "size_bytes": 844102266880, "allocated_bytes": 844102266880, "updated_at": "2026-11-20T10:00:10.000000000Z"}}`

// refreshRootRoutes answer a refresh of the root of work: createInventory
// starts standInPending, and getInventory gives inventory in turn.
func refreshRootRoutes(inventory ...standInAnswer) map[string][]standInAnswer {
	return map[string][]standInAnswer{
		"GET /api/v1/storage/work": {ok(standInStorage)},
		listWork:                   {{http.StatusCreated, standInPending}},
		inventoryRoute:             inventory,
	}
}

// holdRoute stands in front of handler and holds each request of route
// after its first after until release is closed, or the request ends,
// when it is answered nothing.
func holdRoute(handler http.Handler, route string, after int, release <-chan struct{}) http.Handler {
	var mu sync.Mutex
	seen := 0
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path == route {
			mu.Lock()
			seen++
			held := seen > after
			mu.Unlock()
			if held {
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
		}
		handler.ServeHTTP(w, r)
	})
}

// heldRefresh serves a refresh of the root of work whose getInventory
// answers the listing running, then holds until release is closed and
// answers it completed.
func heldRefresh(t *testing.T) (*httptest.Server, func(release <-chan struct{}) http.Handler) {
	t.Helper()
	server, _ := serveRoutes(t, refreshRootRoutes(ok(standInListing), ok(standInCompleted)))
	return server, func(release <-chan struct{}) http.Handler {
		return holdRoute(server.Config.Handler, inventoryRoute, 1, release)
	}
}

// waitingSession is a session whose client reaches handler in process,
// as the local client does, and whose waiting line is written to
// progress. A test runs it in a synctest bubble, whose clock moves only
// when every goroutine of the wait is blocked; the stand-in server is
// started outside the bubble, which waits for its own goroutines.
func waitingSession(t *testing.T, handler http.Handler, progress io.Writer) *session {
	t.Helper()
	return &session{client: localClient(t, handler), app: &app{host: thisHost(), format: formatTable, screen: screen{progress: progress}}}
}

// standInPendingInventory is the inventory of standInPending.
var standInPendingInventory = apiv1.Inventory{ID: standInInventoryID, Status: apiv1.InventoryStatusPending}

// firstWrite is a standard error that closes written at its first write,
// and keeps when that was.
type firstWrite struct {
	written chan struct{}
	at      time.Time
	text    bytes.Buffer
}

func (w *firstWrite) Write(p []byte) (int, error) {
	if w.at.IsZero() {
		w.at = time.Now()
		close(w.written)
	}

	return w.text.Write(p)
}

// TestWaitingLineFirstFrame checks that a wait shows nothing for a second,
// as swath list, then a frame of the listing's last answer, erased when
// the wait ends; and that -o json shows none.
func TestWaitingLineFirstFrame(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	_, held := heldRefresh(t)
	synctest.Test(t, func(t *testing.T) {
		stderr := &firstWrite{written: make(chan struct{})}
		s := waitingSession(t, held(stderr.written), stderr)

		began := time.Now()
		if _, err := s.waitInventory(t.Context(), standInPendingInventory, "work"); err != nil {
			t.Fatal(err)
		}
		if shown := stderr.at.Sub(began); shown != time.Second {
			t.Errorf("the first frame was shown after %s, want a second", shown)
		}
		const frame = "\r\x1b[2K  listing work · 31,200 entries · 786 GiB · 1.0s elapsed · 3,120 entries/s (avg 3,120)\r\x1b[2K"
		if got := stderr.text.String(); got != frame {
			t.Errorf("standard error got %q, want %q", got, frame)
		}

		s.app.format = formatJSON
		if progress := s.listingProgress("work", began); progress.writer != nil {
			t.Errorf("-o json: the waiting line writes on %v, want nothing", progress.writer)
		}
	})
}

// frameWrites is a standard error that keeps each write and tells wrote
// of it.
type frameWrites struct {
	mu     sync.Mutex
	writes []string
	wrote  chan struct{}
}

func (w *frameWrites) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writes = append(w.writes, string(p))
	w.mu.Unlock()
	select {
	case w.wrote <- struct{}{}:
	default:
	}

	return len(p), nil
}

// elapsedShown is the time each frame written so far shows waited.
func (w *frameWrites) elapsedShown(t *testing.T) []time.Duration {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	elapsed := regexp.MustCompile(`· (\d+\.\d)s elapsed ·`)
	var shown []time.Duration
	for _, write := range w.writes {
		match := elapsed.FindStringSubmatch(write)
		if match == nil {
			continue
		}
		d, err := time.ParseDuration(match[1] + "s")
		if err != nil {
			t.Fatal(err)
		}
		shown = append(shown, d)
	}

	return shown
}

// TestWaitingLineWhileAsking checks that the waiting line keeps its pace
// while a getInventory request is on its way: with the first request held
// unanswered, a frame is drawn at a second, then another a second later.
func TestWaitingLineWhileAsking(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	server, stand := serveRoutes(t, refreshRootRoutes(ok(standInCompleted)))
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		stderr := &frameWrites{wrote: make(chan struct{}, 1)}
		s := waitingSession(t, holdRoute(server.Config.Handler, inventoryRoute, 0, release), stderr)

		ended := make(chan error, 1)
		go func() {
			_, err := s.waitInventory(t.Context(), standInPendingInventory, "work")
			ended <- err
		}()
		for len(stderr.elapsedShown(t)) < 2 {
			<-stderr.wrote
		}
		close(release)
		if err := <-ended; err != nil {
			t.Fatal(err)
		}

		if shown := stderr.elapsedShown(t); !slices.Equal(shown[:2], []time.Duration{time.Second, 2 * time.Second}) {
			t.Errorf("with getInventory held, the frames showed %v waited, want 1s, then 2s", shown)
		}
		if asked := stand.queries(inventoryRoute); len(asked) != 1 {
			t.Errorf("getInventory was asked %d times, want once, held", len(asked))
		}
	})
}

// TestWaitingLineAfterVerbose checks that with --verbose a frame due
// while the line of a request is being written follows that line, whole,
// and shows the time it is drawn, not the time it was due: the first
// request, asked at firstPoll, is held before its line for half a second
// past the first frame.
func TestWaitingLineAfterVerbose(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	server, _ := serveRoutes(t, refreshRootRoutes(ok(standInCompleted)))
	synctest.Test(t, func(t *testing.T) {
		stderr := &frameWrites{wrote: make(chan struct{}, 1)}
		s := waitingSession(t, server.Config.Handler, stderr)
		s.app.flags.verbose = true
		client := s.client.ClientInterface.(*apiv1.Client)
		client.RequestEditors = append(client.RequestEditors, func(context.Context, *http.Request) error {
			time.Sleep(firstFrame + 500*time.Millisecond) // the bubble's clock: no time passes
			return nil
		})
		s.app.traceRequests(s.client, stderr)

		if _, err := s.waitInventory(t.Context(), standInPendingInventory, "work"); err != nil {
			t.Fatal(err)
		}

		got := strings.Join(stderr.writes, "")
		if !strings.HasPrefix(got, "verbose: GET /api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0\n\r\x1b[2K  starting work") {
			t.Errorf("standard error got %q, want the line of the request, then a frame", got)
		}
		if shown := stderr.elapsedShown(t); len(shown) == 0 || shown[0] != firstPoll+firstFrame+500*time.Millisecond {
			t.Errorf("the frames showed %v waited, want the first at %s", shown, firstPoll+firstFrame+500*time.Millisecond)
		}
	})
}

// TestAWaitOutlastsAServerThatDoesNotAnswer has getInventory fail for a time
// after its first answer. A failure that says only that no answer comes now is
// asked again for up to a minute, at growing pauses, and the wait goes on where it
// was. Past that the command says where the work goes on. Any other failure ends
// the wait at once.
func TestAWaitOutlastsAServerThatDoesNotAnswer(t *testing.T) {
	const unavailable = `{"error": {"code": "UNAVAILABLE", "message": "the record is busy", "details": {}, "request_id": null}}`
	const goesOn = "; what the command waited for goes on there"
	for _, test := range []struct {
		name string
		// status is the answer's, 0 for a request held until the command gives it up.
		status int
		body   string
		// away is how long it fails, and noEndpoint whether the command is its own
		// server.
		away       time.Duration
		noEndpoint bool
		// waited bounds how long the command waits, from and to.
		from, to time.Duration
		// failure is the message of the error it ends with, "" for none.
		failure string
	}{
		{"a proxy's 502", http.StatusBadGateway, "<html>", 1500 * time.Millisecond, false, 1500 * time.Millisecond, 3 * time.Second, ""},
		{"a proxy's 504", http.StatusGatewayTimeout, "", 20 * time.Second, false, 20 * time.Second, 25 * time.Second, ""},
		{"the server's own 503", http.StatusServiceUnavailable, unavailable, 50 * time.Second, false, 50 * time.Second, 55 * time.Second, ""},
		{"503 for over a minute", http.StatusServiceUnavailable, unavailable, time.Hour, false, 55 * time.Second, 61 * time.Second, "the record is busy" + goesOn},
		{"503 for over a minute of the command's own server", http.StatusServiceUnavailable, unavailable, time.Hour, true, 55 * time.Second, 61 * time.Second, "the record is busy"},
		{"no word for a while", 0, "", 20 * time.Second, false, 30 * time.Second, 32 * time.Second, ""},
		{"no word for over a minute", 0, "", time.Hour, false, 55 * time.Second, 61 * time.Second, "the server gives no answer" + goesOn},
		{"500", http.StatusInternalServerError, strings.Replace(unavailable, "UNAVAILABLE", "INTERNAL", 1), time.Hour, false, 0, time.Second, "the record is busy"},
		{"404", http.StatusNotFound, strings.Replace(unavailable, "UNAVAILABLE", "INVENTORY_NOT_FOUND", 1), time.Hour, false, 0, time.Second, "the record is busy"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, _ := serveRoutes(t, refreshRootRoutes(ok(standInListing), ok(standInCompleted)))
			synctest.Test(t, func(t *testing.T) {
				began, asked := time.Now(), 0
				s := waitingSession(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if asked++; asked > 1 && time.Since(began) < test.away {
						if test.status == 0 {
							<-r.Context().Done()
							return
						}
						w.WriteHeader(test.status)
						_, _ = io.WriteString(w, test.body)
						return
					}
					server.Config.Handler.ServeHTTP(w, r)
				}), io.Discard)
				if !test.noEndpoint {
					s.endpoint = "http://varve.example"
				}
				ended, err := s.waitInventory(t.Context(), standInPendingInventory, "work")
				if waited := time.Since(began); waited < test.from || waited > test.to {
					t.Errorf("the command waited %s, want %s to %s", waited, test.from, test.to)
				}
				if test.failure == "" {
					if err != nil || ended.Status != apiv1.InventoryStatusCompleted {
						t.Errorf("the wait = %s, %v; want it completed", ended.Status, err)
					}
					return
				}
				failure, ok := errors.AsType[*apierr.Error](err)
				made, _ := errors.AsType[*madeFailure](err)
				if made != nil {
					failure, ok = made.err, true
				}
				if !ok || failure.Message() != test.failure {
					t.Fatalf("the wait ended with %v, want %q", err, test.failure)
				}
				if gaveUp := strings.HasSuffix(test.failure, goesOn); gaveUp != (made != nil) || gaveUp && made.text.steps[0] != (step{"to see how it ends", "varve inventory show " + standInInventoryID + " --wait"}) {
					t.Errorf("the failure %+v has other steps than the one to see how it ends", made)
				}
			})
		})
	}
}

// TestAWaitOutlastsADroppedConnection closes the connection of three getInventory
// requests in a row unanswered. The command asks again. The client's transport
// itself sends a request again only once, on a new connection.
func TestAWaitOutlastsADroppedConnection(t *testing.T) {
	inner, stand := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(standInListing), ok(standInCompleted)}})
	var dropped atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(stand.queries(inventoryRoute)) == 1 && dropped.Add(1) <= 3 {
			panic(http.ErrAbortHandler)
		}
		inner.Config.Handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	if got := runAgainst(t, server, "inventory", "show", standInInventoryID, "--wait", "-o", "json"); got.exit != 0 || got.stderr != "" || dropped.Load() != 4 {
		t.Errorf("inventory show --wait = %+v, want it to wait on after the connection dropped", got)
	}
	if asked := len(stand.queries(inventoryRoute)); asked != 2 {
		t.Errorf("getInventory was answered %d times, want twice", asked)
	}
}

// TestInventoryLine checks the line of a completed inventory whose size
// is null: "—" with no "at least" before it, and a count of files that
// is a lower bound only when the coverage leaves out more than unread
// entries.
func TestInventoryLine(t *testing.T) {
	unread := int64(3)
	for _, test := range []struct {
		name   string
		result apiv1.InventoryResult
		want   string
	}{
		{"truncated", apiv1.InventoryResult{Coverage: apiv1.CoverageTruncated, FileCount: 86}, "inv_d6jf8q0fctc5g3p2m7k0 completed (at least 86 files, —)"},
		{"unread entries only", apiv1.InventoryResult{Coverage: apiv1.CoverageTruncated, FileCount: 86, UnreadEntriesOnly: &unread}, "inv_d6jf8q0fctc5g3p2m7k0 completed (86 files, —)"},
	} {
		inventory := apiv1.Inventory{ID: standInInventoryID, Status: apiv1.InventoryStatusCompleted, Result: &test.result}
		if got := inventoryLine(inventory, false); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}

// TestListingProgress checks the frames a wait draws over themselves on
// a terminal, as swath list draws its progress, and that the last is
// erased before what follows.
func TestListingProgress(t *testing.T) {
	began := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	running := apiv1.Inventory{
		Status:           apiv1.InventoryStatusRunning,
		AttemptStartedAt: &apiv1.Timestamp{Time: began},
		Progress:         &apiv1.InventoryProgress{EntryCount: 31200, SizeBytes: 844102266880, UpdatedAt: apiv1.Timestamp{Time: began.Add(10 * time.Second)}},
	}

	var out bytes.Buffer
	progress := listingProgress{writer: &out, slug: "work", began: began}
	progress.show(apiv1.Inventory{Status: apiv1.InventoryStatusPending}, began.Add(time.Second))
	progress.show(running, began.Add(2*time.Second))
	progress.clear()

	want := "\r\x1b[2K  starting work · 0 entries · 1.0s elapsed · 0 entries/s (avg 0)" +
		"\r\x1b[2K  listing work · 31,200 entries · 786 GiB · 2.0s elapsed · 3,120 entries/s (avg 3,120)" +
		"\r\x1b[2K"
	if out.String() != want {
		t.Errorf("progress wrote %q, want %q", out.String(), want)
	}

	var none listingProgress
	none.show(apiv1.Inventory{Status: apiv1.InventoryStatusPending}, began)
	none.clear()
}

// TestListingProgressRateIsBetweenReports checks that the rate a frame
// shows is that of the listing's last two progress reports, over their
// own times: a frame drawn before the next report repeats it, where the
// rate since the last frame would be 0 and then, at the report, many times
// too high. It is the average instead when the attempt has no two reports
// to measure between: at its first, after another attempt begins, after a
// report whose time does not follow the last one's, and with no progress.
func TestListingProgressRateIsBetweenReports(t *testing.T) {
	began := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	report := func(attempt int, startedAfter time.Duration, entries int64, after time.Duration) apiv1.Inventory {
		return apiv1.Inventory{
			Status:           apiv1.InventoryStatusRunning,
			Attempt:          &attempt,
			AttemptStartedAt: &apiv1.Timestamp{Time: began.Add(startedAfter)},
			Progress:         &apiv1.InventoryProgress{EntryCount: entries, UpdatedAt: apiv1.Timestamp{Time: began.Add(after)}},
		}
	}
	silent := report(1, 0, 0, 0)
	silent.Progress = nil
	rate := func(fields []string) string { return fields[len(fields)-1] }

	progress := listingProgress{slug: "work", began: began}
	second := time.Second
	frames := []struct {
		name      string
		inventory apiv1.Inventory
		want      string
	}{
		{"first report", report(1, 0, 10000, 5*second), "2,000 entries/s (avg 2,000)"},
		{"same report", report(1, 0, 10000, 5*second), "2,000 entries/s (avg 2,000)"},
		{"second report", report(1, 0, 40000, 10*second), "6,000 entries/s (avg 4,000)"},
		{"same report", report(1, 0, 40000, 10*second), "6,000 entries/s (avg 4,000)"},
		{"no progress", silent, "0 entries/s (avg 0)"},
		{"same report", report(1, 0, 40000, 10*second), "6,000 entries/s (avg 4,000)"},
		{"third report", report(1, 0, 45000, 15*second), "1,000 entries/s (avg 3,000)"},
		{"earlier time", report(1, 0, 48000, 12*second), "4,000 entries/s (avg 4,000)"},
		{"after earlier time", report(1, 0, 54000, 14*second), "3,000 entries/s (avg 3,857)"},
		{"fewer entries", report(1, 0, 500, 16*second), "31 entries/s (avg 31)"},
		{"next attempt, more entries", report(2, 20*second, 600, 22*second), "300 entries/s (avg 300)"},
		{"its second report", report(2, 20*second, 1000, 24*second), "200 entries/s (avg 250)"},
	}
	for _, frame := range frames {
		if got := rate(progress.fields(frame.inventory, began)); got != frame.want {
			t.Errorf("%s: rate %q, want %q", frame.name, got, frame.want)
		}
	}

	// A report no frame drew still counts: the rate is between the last
	// two the wait received.
	missed := listingProgress{slug: "work", began: began}
	missed.fields(report(1, 0, 100, 5*second), began)
	missed.observe(report(1, 0, 400, 10*second))
	if got, want := rate(missed.fields(report(1, 0, 450, 15*second), began)), "10 entries/s (avg 30)"; got != want {
		t.Errorf("after a report no frame drew: rate %q, want %q", got, want)
	}
}

// TestFrameLine checks that a frame leaves out the whole fields that
// would pass the terminal's width, cuts a first field wider than it,
// colors as swath list does, and gives the time as swath does.
func TestFrameLine(t *testing.T) {
	fields := []string{"listing work", "31,200 entries", "786 GiB", "2.0s elapsed"}
	for width, want := range map[int]string{
		0:  "  listing work · 31,200 entries · 786 GiB · 2.0s elapsed",
		40: "  listing work · 31,200 entries",
		10: "  li… work",
	} {
		if got := frameLine(fields, width, false); got != want {
			t.Errorf("width %d: got %q, want %q", width, got, want)
		}
	}

	const colored = "  \x1b[2mlisting work\x1b[0m\x1b[2m · \x1b[0m\x1b[36m31,200 entries\x1b[0m"
	if got := frameLine(fields[:2], 0, true); got != colored {
		t.Errorf("in color: got %q, want %q", got, colored)
	}

	for d, want := range map[time.Duration]string{1500 * time.Millisecond: "1.5s", 245 * time.Second: "4m05s", 7380 * time.Second: "2h03m"} {
		if got := elapsed(d); got != want {
			t.Errorf("elapsed(%s) = %q, want %q", d, got, want)
		}
	}
}

// standInBigFailed is a listing that failed, with a number in its error's
// details that a float64 cannot hold.
const standInBigFailed = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "server", "files_kept": "in_record", "refreshable": false, "status": "failed", "in_use": false, "result": null, ` +
	`"error": {"code": "STORAGE_UNREACHABLE", "message": "the disk went away", "details": {"bytes_seen": 9007199254740993}, "request_id": null}, "use_error": null}`

// TestWaitedJSONKeepsNumbers checks that -o json prints a waited listing
// as the server answered it: a number above 2^53 in an error's details is
// printed as it came, not rounded through a float64.
func TestWaitedJSONKeepsNumbers(t *testing.T) {
	cases := []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		want   []string
	}{
		{
			name:   "inventory show --wait",
			routes: map[string][]standInAnswer{inventoryRoute: {ok(standInRunning), ok(standInBigFailed)}, workByID: {ok(standInWork)}},
			args:   []string{"inventory", "show", standInInventoryID, "--wait"},
			want:   []string{"9007199254740993"},
		},
		{
			name: "inventory create",
			routes: map[string][]standInAnswer{
				"POST /api/v1/storage/work/inventories": {{201, started(standInRunning)}},
				inventoryRoute:                          {ok(standInBigFailed)},
				workByID:                                {ok(standInWork)},
			},
			args: []string{"inventory", "create", "work"},
			want: []string{"9007199254740993", `"created":true`},
		},
		{
			name: "inventory resume",
			routes: map[string][]standInAnswer{
				"POST /api/v1/inventories/" + standInInventoryID + "/resume": {ok(changedInventory(standInRunning, true))},
				inventoryRoute: {ok(standInBigFailed)},
				workByID:       {ok(standInWork)},
			},
			args: []string{"inventory", "resume", standInInventoryID},
			want: []string{"9007199254740993", `"changed":true`},
		},
		{
			name: "machine refresh",
			routes: map[string][]standInAnswer{
				refreshMachineRoute: {{202, `{"machine_id": "mch_d6jc2rofctc5g3p2m7f0", "items": [` +
					`{"slug": "media", "storage_id": "fs_d6jc2t0fctc5g3p2m7h0", "created": false, "inventory": null, "error": {"code": "STORAGE_UNREACHABLE", "message": "media is not mounted", "details": {"bytes_seen": 9007199254740995}, "request_id": null}},` +
					`{"slug": "work", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "created": true, "inventory": ` + standInRunning + `, "error": null}]}`}},
				inventoryRoute: {ok(standInBigFailed)},
			},
			args: []string{"machine", "refresh", "mch_d6jc2rofctc5g3p2m7f0"},
			want: []string{"9007199254740993", "9007199254740995", `"status":"failed"`},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server, _ := serveRoutes(t, c.routes)
			got := runAgainst(t, server, append(c.args, "-o", "json")...)
			if got.exit != 1 {
				t.Errorf("exit = %d, want 1", got.exit)
			}
			printed := strings.Join(strings.Fields(got.stdout), "")
			for _, want := range c.want {
				if !strings.Contains(printed, want) {
					t.Errorf("stdout %q does not hold %s", got.stdout, want)
				}
			}
		})
	}
}

// TestWaitInterrupted interrupts inventory create while it waits for the
// listing, at its first getInventory: the command exits 130 and prints
// nothing.
func TestWaitInterrupted(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage/work/inventories": {{http.StatusCreated, started(standInRunning)}},
		workByID:                                {ok(standInWork)},
	})
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	connect := connectHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path == inventoryRoute {
			interrupt()
			<-r.Context().Done()
			return
		}
		server.Config.Handler.ServeHTTP(w, r)
	}))

	var stdout, stderr bytes.Buffer
	exit := Run(ctx, New(connect, connect, &stdout, &stderr, BuildInfo{}, Runners{}), []string{"inventory", "create", "work"})
	commandRun{stdout.String(), stderr.String(), exit}.check(t, commandRun{exit: 130})
}
