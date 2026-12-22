// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spf13/cobra"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
)

// The two pages of paths work: --nearest --all, and the one page that has both.
const (
	firstPathPage  = `{"items": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "a"}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "b"}], "next_cursor": "c2", "total": 3}`
	secondPathPage = `{"items": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "c"}], "next_cursor": null, "total": 3}`
	bothPathPages  = `{"items": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "a"}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "b"}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "c"}], "next_cursor": null, "total": 3}`
)

// heldPages answers getStorage for work and any list with first, and with
// second when it is asked for the cursor c2, in the URL or the body. It
// closes asked, when not nil, when the second page is asked for, and holds
// that page, or with holdFirst every list, until release is closed or the
// test ends.
func heldPages(t *testing.T, first, second string, holdFirst bool, release <-chan struct{}, asked chan<- struct{}) *httptest.Server {
	t.Helper()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/v1/storage/work" {
			_, _ = io.WriteString(w, standInStorage)
			return
		}

		secondPage := r.URL.Query().Get("cursor") == "c2" || bytes.Contains(body, []byte(`"cursor":"c2"`))
		if secondPage && asked != nil {
			close(asked)
		}
		if holdFirst || secondPage {
			select {
			case <-release:
			case <-done:
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		if secondPage {
			_, _ = io.WriteString(w, second)
			return
		}
		_, _ = io.WriteString(w, first)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(done) })

	return server
}

// TestEachPagePrintedAsAnswered checks, while the server holds the second
// page of paths --nearest --all, that -o tsv has printed the header row
// and the first page's rows and -o json nothing; and that each then
// prints what one page with every row prints: tsv its header row once, and
// json one document.
func TestEachPagePrintedAsAnswered(t *testing.T) {
	const header = "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tattributes\tunsized_files\tunmeasured_entries\n"
	row := func(path string) string {
		return "fs_d6jc2s8fctc5g3p2m7g0\t" + path + "\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t0001-01-01T00:00:00.000000000Z\t\\N\t\\N\t{}\t\\N\t\\N\n"
	}

	held, stdout, stderr, exit := runHeld(t, []string{"paths", "work:", "--nearest", "--all", "-o", "tsv"})
	if want := header + row("a") + row("b"); held != want {
		t.Errorf("-o tsv printed %q while the second page was held, want %q", held, want)
	}
	commandRun{stdout, stderr, exit}.check(t, commandRun{stdout: header + row("a") + row("b") + row("c")})

	held, stdout, stderr, exit = runHeld(t, []string{"paths", "work:", "--nearest", "--all", "-o", "json"})
	if held != "" {
		t.Errorf("-o json printed %q while the second page was held; want nothing", held)
	}
	if exit != 0 || !sameJSON(t, stdout, bothPathPages) || strings.Count(stdout, `"items"`) != 1 {
		t.Errorf("exit %d, stderr %q, stdout %s; want one document %s", exit, stderr, stdout, bothPathPages)
	}
}

// TestRowsOfPagesBeforeAFailure checks a list read with --all whose later
// page fails: -o tsv leaves the rows printed before it on standard output,
// each once, -o json prints nothing, and the command ends with exit 1 and
// the error.
func TestRowsOfPagesBeforeAFailure(t *testing.T) {
	failed := refusal(http.StatusServiceUnavailable, "UNAVAILABLE", "{}")
	const failure = "error: the server's own words\n"
	pathRoutes := map[string][]standInAnswer{
		"GET /api/v1/storage/work": {ok(standInStorage)},
		workPathsRoute:             {ok(firstPathPage), failed},
	}

	for _, tc := range []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		want   commandRun
	}{
		{"paths tsv", pathRoutes, []string{"paths", "work:", "--nearest", "--all", "-o", "tsv", "--fields", "storage_id,path"},
			commandRun{stdout: "storage_id\tpath\nfs_d6jc2s8fctc5g3p2m7g0\ta\nfs_d6jc2s8fctc5g3p2m7g0\tb\n", stderr: failure, exit: 1}},
		{"paths json", pathRoutes, []string{"paths", "work:", "--nearest", "--all", "-o", "json"},
			commandRun{stderr: "{\n  \"error\": {\n    \"code\": \"UNAVAILABLE\",\n    \"details\": {},\n    \"message\": \"the server's own words\",\n    \"request_id\": null\n  }\n}\n", exit: 1}},
		{"storage list tsv", map[string][]standInAnswer{
			"GET /api/v1/storage": {ok(`{"items": [` + standInStorage + `], "next_cursor": "c2", "total": 2}`), failed},
		}, []string{"storage", "list", "--all", "-o", "tsv", "--fields", "slug,kind"},
			commandRun{stdout: "slug\tkind\nwork\tfilesystem\n", stderr: failure, exit: 1}},
		{"ls live tsv", map[string][]standInAnswer{
			"GET /api/v1/storage/work": {ok(standInStorage)},
			workEntriesRoute: {
				ok(`{"items":[{"path":"a","display_name":"a","kind":"file"}],"next_cursor":"c2","total":2,"listing":{"source":"live","coverage":"full"},"warnings":[]}`),
				failed,
			},
		}, []string{"ls", "work:", "--live", "--all", "--fields", "path", "-o", "tsv"},
			commandRun{stdout: "path\na\n", stderr: failure, exit: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, tc.routes)
			runAgainst(t, server, tc.args...).check(t, tc.want)
		})
	}
}

// TestAnswerNotAnObjectIsAnError checks that a list whose answer is not a
// JSON object ends with exit 1, prints nothing on stdout, not even the TSV
// header (api/v1/spec/cli/output-formats.md: a command whose first page
// fails prints nothing on standard output), and says so without naming a
// Go type or wrapping a nil error: a JSON null when rows stream (-o tsv
// --all), when pages are joined (-o json --all) and for one page, and an
// array, a string and a number, which the client fails to decode, and a
// value that a type of the answer reads by its own rule and refuses, such
// as a time. An answer with a member of another type, or not JSON at all,
// says that.
func TestAnswerNotAnObjectIsAnError(t *testing.T) {
	const (
		human = "error: the server's answer is not a JSON object\n" +
			"  this is a fault in varve; --verbose shows the request\n" +
			"  report it with varve version output at https://github.com/varveio/varve/issues\n"
		asJSON = "{\n  \"error\": {\n    \"code\": \"INTERNAL\",\n    \"details\": {},\n    \"message\": \"the server's answer is not a JSON object\",\n    \"request_id\": null\n  }\n}\n"
	)
	for _, tc := range []struct {
		name, body string
		args       []string
		want       commandRun
	}{
		{"null, tsv --all", " null\n", []string{"--all", "-o", "tsv"}, commandRun{stderr: human, exit: 1}},
		{"null, json --all", " null\n", []string{"--all", "-o", "json"}, commandRun{stderr: asJSON, exit: 1}},
		{"null, json", " null\n", []string{"-o", "json"}, commandRun{stderr: asJSON, exit: 1}},
		{"array", `[]`, nil, commandRun{
			stderr: "error: the server's answer has a JSON array where the operation answers something else\n" +
				"  this is a fault in varve; --verbose shows the request\n" +
				"  report it with varve version output at https://github.com/varveio/varve/issues\n",
			exit: 1,
		}},
		{"string", `"machines"`, nil, commandRun{
			stderr: "error: the server's answer has a JSON string where the operation answers something else\n" +
				"  this is a fault in varve; --verbose shows the request\n" +
				"  report it with varve version output at https://github.com/varveio/varve/issues\n",
			exit: 1,
		}},
		{"number", "3", []string{"-o", "json"}, commandRun{
			stderr: "{\n  \"error\": {\n    \"code\": \"INTERNAL\",\n    \"details\": {},\n    \"message\": \"the server's answer has a JSON number where the operation answers something else\",\n    \"request_id\": null\n  }\n}\n",
			exit:   1,
		}},
		{"a time that is not one", `{"items": [{"created_at": "yesterday"}], "next_cursor": null, "total": 1}`, nil, commandRun{
			stderr: "error: the server's answer has a JSON string where the operation answers something else\n" +
				"  this is a fault in varve; --verbose shows the request\n" +
				"  report it with varve version output at https://github.com/varveio/varve/issues\n",
			exit: 1,
		}},
		{"a member of another type", `{"items": [{"slug": 3}], "next_cursor": null, "total": 1}`, nil, commandRun{
			stderr: "error: the server's answer has a JSON number at items.0.slug, which is not what the operation answers there\n" +
				"  this is a fault in varve; --verbose shows the request\n" +
				"  report it with varve version output at https://github.com/varveio/varve/issues\n",
			exit: 1,
		}},
		{"not JSON", "{", nil, commandRun{
			stderr: "error: the server's answer is not JSON\n" +
				"  this is a fault in varve; --verbose shows the request\n" +
				"  report it with varve version output at https://github.com/varveio/varve/issues\n",
			exit: 1,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{"GET /api/v1/machines": {ok(tc.body)}})
			runAgainst(t, server, append([]string{"machine", "list"}, tc.args...)...).check(t, tc.want)
		})
	}
}

// TestTSVHeaderOfAnEmptyList checks that -o tsv of a list with no row
// prints its header row, once, with --all too, and nothing with
// --no-header: find with no match, and ls of a listing cut before its
// first row, by a --max-duration of a live listing too.
func TestTSVHeaderOfAnEmptyList(t *testing.T) {
	const findHeader = "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tunsized_files\tunmeasured_entries\n"
	const lsHeader = "display_name\tkind\tfile_count\tsize_bytes\tlast_modified_at\tregistered_at\tallocated_bytes\tissue\tpath\tunsized_files\tunmeasured_entries\n"
	cut := workRoutes(`{"items": [], "next_cursor": null, "total": null, "listing": {"source": "live", "coverage": "truncated", "observed_at": "2026-11-20T10:00:00.000000000Z", "inventory_id": null}, "warnings": []}`)

	for _, tc := range []struct {
		routes map[string][]standInAnswer
		args   []string
		want   string
	}{
		{workRoutes(noPaths), []string{"find", "work:", "--all", "-o", "tsv"}, findHeader},
		{workRoutes(noPaths), []string{"find", "work:", "--all", "-o", "tsv", "--no-header"}, ""},
		{cut, []string{"ls", "work:", "-o", "tsv"}, lsHeader},
		{cut, []string{"ls", "work:", "--all", "-o", "tsv"}, lsHeader},
		{cut, []string{"ls", "work:", "--live", "--max-duration", "1s", "-o", "tsv"}, lsHeader},
	} {
		server, _ := serveRoutes(t, tc.routes)
		runAgainst(t, server, tc.args...).check(t, commandRun{stdout: tc.want})
	}
}

// TestNoProgressWithoutTerminal checks that a list read with --all writes
// no progress on a standard error that is not a terminal, whatever
// standard output is (TestListProgressLine has a terminal), even when the
// read lasts past the first second, when a terminal shows its first frame:
// the second page is answered two seconds after it is asked, on the clock
// of a synctest bubble.
func TestNoProgressWithoutTerminal(t *testing.T) {
	const tsvRow = "\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t0001-01-01T00:00:00.000000000Z\t\\N\t\\N\t{}\t\\N\t\\N\n"
	for _, test := range []struct{ format, want string }{
		{"tsv", "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tattributes\tunsized_files\tunmeasured_entries\n" +
			"fs_d6jc2s8fctc5g3p2m7g0\ta" + tsvRow + "fs_d6jc2s8fctc5g3p2m7g0\tb" + tsvRow + "fs_d6jc2s8fctc5g3p2m7g0\tc" + tsvRow},
		{"table", "PATH    KIND  FILES  ON DISK  REFRESHED\n" +
			"work:a  —         —        —  never\n" +
			"work:b  —         —        —  never\n" +
			"work:c  —         —        —  never\n"},
	} {
		t.Run(test.format, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInStorage)},
				workPathsRoute:             {ok(firstPathPage), ok(secondPathPage)},
			})
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				time.AfterFunc(2*time.Second, func() { close(release) })
				connect := connectHandler(t, holdRoute(server.Config.Handler, workPathsRoute, 1, release))
				runConnected(t, "", connect, connect, "paths", "work:", "--nearest", "--all", "-o", test.format).check(t, commandRun{stdout: test.want})
			})
		})
	}
}

// runHeld runs args against a server that holds the second page until the
// command has asked for it, and returns what standard output had then,
// what it had once the command ended, standard error, and the exit code.
func runHeld(t *testing.T, args []string) (string, string, string, int) {
	t.Helper()
	release := make(chan struct{})
	asked := make(chan struct{})
	server := heldPages(t, firstPathPage, secondPathPage, false, release, asked)

	var stdout lockedBuffer
	var stderr bytes.Buffer
	exited := make(chan int, 1)
	go func() {
		root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
		exited <- Run(context.Background(), root, append(args, "--endpoint", server.URL))
	}()

	select {
	case <-asked:
	case exit := <-exited:
		t.Fatalf("%s ended with exit %d before it asked for the second page: %q", args, exit, stderr.String())
	case <-time.After(streamDeadline):
		t.Fatalf("%s did not ask for the second page", args)
	}
	held := stdout.String()
	close(release)

	select {
	case exit := <-exited:
		return held, stdout.String(), stderr.String(), exit
	case <-time.After(streamDeadline):
		t.Fatalf("%s did not end", args)
	}

	return "", "", "", 0
}

// lockedBuffer is a buffer that a command writes while a test reads it.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// testClock is a clock a test moves. Its timers fire when advance passes
// them, each one received before advance returns.
type testClock struct {
	mu     sync.Mutex
	at     time.Time
	timers []testTimer
}

type testTimer struct {
	at   time.Time
	fire chan time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) after(wait time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	fire := make(chan time.Time)
	c.timers = append(c.timers, testTimer{at: c.at.Add(wait), fire: fire})
	return fire
}

// advance moves the clock on by wait and fires every timer then due.
func (c *testClock) advance(wait time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(wait)
	now := c.at
	var due []testTimer
	kept := c.timers[:0]
	for _, timer := range c.timers {
		if timer.at.After(now) {
			kept = append(kept, timer)
		} else {
			due = append(due, timer)
		}
	}
	c.timers = kept
	c.mu.Unlock()

	for _, timer := range due {
		timer.fire <- now
	}
}

// TestRowsProgressOnAClock checks, on a test clock, the line of progress
// of a list on a terminal's standard error: drawn a second after the
// first request once the first page has answered, and for ls from the
// first request, erased by end. TSV shows progress when stdout is
// redirected. JSON, TSV on a terminal, and redirected standard error
// suppress progress.
func TestRowsProgressOnAClock(t *testing.T) {
	columns := []column[string]{valueColumn("NAME", "name", func(s string) any { return s })}
	t.Cleanup(func() { progressAfter = time.After })
	newClock := func() *testClock {
		clock := &testClock{}
		progressAfter = clock.after
		return clock
	}
	terminalApp := func(stderr *bytes.Buffer, clock *testClock) *app {
		return &app{format: formatTable, now: clock.now, flags: globals{noColor: true}, screen: screen{progress: stderr}}
	}

	// list reads a list of one page answered at once, moves the clock on
	// by wait and ends it.
	list := func(a *app, clock *testClock, wait time.Duration) {
		command := &cobra.Command{Use: "list"}
		command.SetOut(io.Discard)
		stream := newRowStream(a, command, true, columns)
		if err := stream.page([]string{"a"}, pageInfo{}); err != nil {
			t.Fatal(err)
		}
		clock.advance(wait)
		stream.end()
	}

	for name, configure := range map[string]func(*app){
		"-o json":               func(a *app) { a.format = formatJSON },
		"tsv on a terminal":     func(a *app) { a.format, a.screen.outTerminal = formatTSV, true },
		"not a terminal":        func(a *app) { a.screen.progress = nil },
		"ended within a second": func(*app) {},
	} {
		var stderr bytes.Buffer
		clock := newClock()
		a := terminalApp(&stderr, clock)
		configure(a)
		wait := 2 * time.Second
		if name == "ended within a second" {
			wait = 999 * time.Millisecond
		}
		list(a, clock, wait)
		if stderr.String() != "" {
			t.Errorf("%s: standard error got %q, want nothing", name, stderr.String())
		}
	}

	for _, format := range []outputFormat{formatTable, formatTSV} {
		var stderr bytes.Buffer
		clock := newClock()
		a := terminalApp(&stderr, clock)
		a.format = format
		list(a, clock, 1500*time.Millisecond)
		if want := "\r\x1b[2K  reading list · 1 row · 1.5s elapsed · 1 rows/s\r\x1b[2K"; stderr.String() != want {
			t.Errorf("%s with redirected stdout: standard error got %q, want %q", format, stderr.String(), want)
		}
	}

	// Two seconds go by before the first page answers: nothing is drawn
	// until it does, and then at once.
	var stderr bytes.Buffer
	clock := newClock()
	stream := newRowStream(terminalApp(&stderr, clock), &cobra.Command{Use: "list"}, true, columns)
	clock.advance(2 * time.Second)
	if stderr.String() != "" {
		t.Errorf("before the first page: standard error got %q, want nothing", stderr.String())
	}
	if err := stream.page(nil, pageInfo{}); err != nil {
		t.Fatal(err)
	}
	clock.advance(0)
	stream.end()
	if want := "\r\x1b[2K  reading list · 0 rows · 2.0s elapsed\r\x1b[2K"; stderr.String() != want {
		t.Errorf("the first page after two seconds: standard error got %q, want %q", stderr.String(), want)
	}

	// ls draws from the first request, before any page answers.
	stderr.Reset()
	clock = newClock()
	stream = newRowStream(terminalApp(&stderr, clock), &cobra.Command{Use: "list"}, false, columns)
	stream.progress.start("work:x live", true)
	clock.advance(time.Second)
	stream.end()
	if want := "\r\x1b[2K  reading work:x live · 0 rows · 1.0s elapsed\r\x1b[2K"; stderr.String() != want {
		t.Errorf("ls: standard error got %q, want %q", stderr.String(), want)
	}
}

// TestStreamedWalkJoinsNoBody checks that a walk with --all -o tsv, whose
// rows are printed as they arrive, does not join the pages into a body no
// one prints, while the same walk with -o json still does.
func TestStreamedWalkJoinsNoBody(t *testing.T) {
	columns := []column[string]{valueColumn("NAME", "name", func(s string) any { return s })}
	answers := map[string]string{
		"":   `{"items": ["a", "b"], "next_cursor": "c2"}`,
		"c2": `{"items": ["c"], "next_cursor": null}`,
	}
	fetch := func(cursor *string) ([]byte, error) {
		if cursor == nil {
			return []byte(answers[""]), nil
		}
		return []byte(answers[*cursor]), nil
	}

	for _, format := range []outputFormat{formatTSV, formatJSON} {
		var stdout bytes.Buffer
		command := &cobra.Command{}
		command.SetOut(&stdout)
		stream := newRowStream(&app{format: format}, command, true, columns)
		result, err := readEachPage(true, fetch, stream.page)
		if err != nil {
			t.Fatal(err)
		}

		switch format {
		case formatTSV:
			if string(result.body) != answers["c2"] || stdout.String() != "name\na\nb\nc\n" {
				t.Errorf("tsv: body %q, stdout %q; want the last page as answered and the rows", result.body, stdout.String())
			}
		case formatJSON:
			if string(result.body) != `{"items":["a","b","c"],"next_cursor":null}` {
				t.Errorf("json: body %q; want the joined pages", result.body)
			}
		}
	}
}

// TestListTimeLimit checks the time limit of the calls a list makes: one
// page of paths --nearest, which reads the record, has the command's; ls,
// which reads storage, has none of its own, live or not, as the operation
// bounds a live listing; and a list read with --all has none over its
// walk, which an interrupt ends, and asks for every page.
func TestListTimeLimit(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")

	for _, tc := range []struct {
		args     []string
		deadline bool
	}{
		{[]string{"paths", "--nearest", "work:"}, true},
		{[]string{"ls", "work:"}, false},
		{[]string{"ls", "work:", "--live", "--max-duration", "60s"}, false},
		{[]string{"paths", "--nearest", "--all", "work:"}, false},
		{[]string{"find", "--all"}, false},
		{[]string{"tag", "--list", "--all"}, false},
		{[]string{"storage", "list", "--all"}, false},
		{[]string{"machine", "list", "--all"}, false},
		{[]string{"inventory", "list", "--all"}, false},
		{[]string{"cloud-account", "list", "--all"}, false},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var mu sync.Mutex
			var deadlines []bool
			second := false
			connect := connectHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, deadline := r.Context().Deadline()
				body, _ := io.ReadAll(r.Body)
				secondPage := r.URL.Query().Get("cursor") == "c2" || bytes.Contains(body, []byte(`"c2"`))
				mu.Lock()
				deadlines = append(deadlines, deadline)
				second = second || secondPage
				mu.Unlock()
				switch {
				case r.URL.Path == "/api/v1/storage/work":
					_, _ = io.WriteString(w, standInStorage)
				case secondPage:
					_, _ = io.WriteString(w, `{"items": [], "next_cursor": null}`)
				default:
					_, _ = io.WriteString(w, `{"items": [], "next_cursor": "c2"}`)
				}
			}))

			got := runConnected(t, "", connect, connect, tc.args...)
			mu.Lock()
			defer mu.Unlock()
			if len(deadlines) == 0 {
				t.Fatalf("no request; exit %d, stderr %q", got.exit, got.stderr)
			}
			for i, deadline := range deadlines {
				if deadline != tc.deadline {
					t.Errorf("request %d has a deadline %v, want %v", i+1, deadline, tc.deadline)
				}
			}
			if all := slices.Contains(tc.args, "--all"); all && (got.exit != 0 || !second) {
				t.Errorf("exit %d, stderr %q, second page asked %v; want every page", got.exit, got.stderr, second)
			}
		})
	}
}

// TestDeadlineIsCanceled checks that a call the command's own time limit
// ended is reported as CANCELED, as the server reports a deadline it
// sees, and not as INTERNAL.
func TestDeadlineIsCanceled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the server was asked although the deadline had passed")
	}))
	defer server.Close()
	client, err := apiclient.Remote(server.URL+"/api/v1", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	_, callErr := client.ListStorageWithResponse(ctx, &apiv1.ListStorageParams{})
	if callErr == nil {
		t.Fatal("the call past its deadline did not fail")
	}

	for format, want := range map[outputFormat]string{
		formatTable: "error: canceled\n",
		formatJSON:  "{\n  \"error\": {\n    \"code\": \"CANCELED\",\n    \"details\": {},\n    \"message\": \"the request was canceled\",\n    \"request_id\": null\n  }\n}\n",
	} {
		var stderr bytes.Buffer
		root := New(nil, nil, io.Discard, &stderr, BuildInfo{}, Runners{})
		s := &session{app: &app{format: format}, command: root, client: client}
		if err := s.report(ctx, callErr); err != errReported {
			t.Fatalf("report returned %v", err)
		}
		if stderr.String() != want {
			t.Errorf("%v: standard error is %q, not %q", format, stderr.String(), want)
		}
	}
}
