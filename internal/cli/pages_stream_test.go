// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

// The two pages of paths work: --nearest --all, and the one page that has both.
const (
	firstPathPage  = `{"items": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "a"}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "b"}], "next_cursor": "c2", "total": 3}`
	secondPathPage = `{"items": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "c"}], "next_cursor": null, "total": 3}`
	bothPathPages  = `{"items": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "a"}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "b"}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "c"}], "next_cursor": null, "total": 3}`
	failedPage     = `{"error": {"code": "INTERNAL", "message": "the test failed the second page", "details": {}, "request_id": null}}`
)

// streamDeadline bounds every wait of these tests, so a build that holds
// rows back fails rather than hangs.
const streamDeadline = 10 * time.Second

// pagedServer answers getStorage for work and any list with first, and
// with second when it is asked for the cursor c2. It answers the second
// page only once release is closed, or with second as an error when
// fail is set. When asked is not nil, it is closed when the second page is
// asked for.
func pagedServer(t *testing.T, first, second string, fail bool, release <-chan struct{}, asked chan<- struct{}) *httptest.Server {
	t.Helper()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/storage/work":
			_, _ = io.WriteString(w, standInStorage)
		case r.URL.Query().Get("cursor") == "c2":
			if asked != nil {
				close(asked)
			}
			select {
			case <-release:
			case <-done:
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if fail {
				w.WriteHeader(http.StatusInternalServerError)
			}
			_, _ = io.WriteString(w, second)
		default:
			_, _ = io.WriteString(w, first)
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(done) })

	return server
}

// TestTSVPrintsEachPageAsItIsAnswered checks that paths --nearest --all -o tsv prints
// the header row and the first page's rows before the second page is
// answered: the server holds the second page until the test has read them
// from standard output. Once every page is answered, standard output is to
// the byte what one page with every row prints.
func TestTSVPrintsEachPageAsItIsAnswered(t *testing.T) {
	release := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	server := pagedServer(t, firstPathPage, secondPathPage, false, release, nil)

	reader, writer := io.Pipe()
	defer reader.Close()
	var stderr bytes.Buffer
	exited := make(chan int, 1)
	go func() {
		root := New(nil, nil, writer, &stderr, BuildInfo{}, Runners{})
		exited <- Run(context.Background(), root, []string{"paths", "work:", "--nearest", "--all", "-o", "tsv", "--endpoint", server.URL})
		writer.Close()
	}()

	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			lines <- scanner.Text() + "\n"
		}
	}()

	var got strings.Builder
	for range 3 {
		select {
		case line := <-lines:
			got.WriteString(line)
		case <-time.After(streamDeadline):
			t.Fatalf("the first page's rows were not printed before the second page was answered; printed %q", got.String())
		}
	}
	close(release)
	released = true

	for line := range lines {
		got.WriteString(line)
	}
	select {
	case exit := <-exited:
		if exit != 0 {
			t.Fatalf("exit %d, stderr %q", exit, stderr.String())
		}
	case <-time.After(streamDeadline):
		t.Fatal("the command did not end")
	}

	whole := listingServer(t, bothPathPages, new([]string))
	want, _, exit := runCommand(t, []string{"paths", "work:", "--nearest", "-o", "tsv", "--endpoint", whole.URL})
	if exit != 0 || got.String() != want {
		t.Errorf("streamed %q; one page with every row prints %q (exit %d)", got.String(), want, exit)
	}
}

// TestTSVKeepsRowsOfPagesBeforeOneThatFails checks that a page that fails
// leaves the rows printed before it on standard output, each once, and
// ends the command with exit 1 and its error.
func TestTSVKeepsRowsOfPagesBeforeOneThatFails(t *testing.T) {
	release := make(chan struct{})
	close(release)
	server := pagedServer(t, firstPathPage, failedPage, true, release, nil)

	stdout, stderr, exit := runCommand(t, []string{"paths", "work:", "--nearest", "--all", "-o", "tsv", "--endpoint", server.URL})
	rows := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if exit != 1 || len(rows) != 3 || !strings.HasPrefix(rows[0], "storage_id\tpath") || !strings.HasPrefix(rows[1], "fs_d6jc2s8fctc5g3p2m7g0\ta\t") || !strings.HasPrefix(rows[2], "fs_d6jc2s8fctc5g3p2m7g0\tb\t") {
		t.Errorf("exit %d, stdout %q; want 1 and the header and the first page's two rows", exit, stdout)
	}
	if !strings.HasPrefix(stderr, "error: the test failed the second page\n") {
		t.Errorf("stderr %q", stderr)
	}
}

// TestJSONIsOneDocument checks, while the server holds the second page,
// that paths --nearest --all -o tsv has printed the first page's rows and -o json
// nothing; that -o json then prints the joined body whole; and that it
// prints nothing when a later page fails.
func TestJSONIsOneDocument(t *testing.T) {
	held, stdout, _, exit := runHeld(t, []string{"paths", "work:", "--nearest", "--all", "-o", "tsv"})
	if exit != 0 || strings.Count(held, "\n") != 3 || !strings.HasPrefix(stdout, held) {
		t.Errorf("-o tsv: exit %d, printed %q while the second page was held, then %q; want the header and the first page's rows first", exit, held, stdout)
	}

	held, stdout, stderr, exit := runHeld(t, []string{"paths", "work:", "--nearest", "--all", "-o", "json"})
	if held != "" {
		t.Errorf("-o json printed %q while the second page was held; want nothing", held)
	}
	if exit != 0 || !sameJSON(t, stdout, bothPathPages) || strings.Count(stdout, `"items"`) != 1 {
		t.Errorf("exit %d, stderr %q, stdout %s; want one document %s", exit, stderr, stdout, bothPathPages)
	}

	release := make(chan struct{})
	close(release)
	failing := pagedServer(t, firstPathPage, failedPage, true, release, nil)
	stdout, _, exit = runCommand(t, []string{"paths", "work:", "--nearest", "--all", "-o", "json", "--endpoint", failing.URL})
	if exit != 1 || stdout != "" {
		t.Errorf("a failed second page: exit %d, stdout %q; want 1 and nothing", exit, stdout)
	}
}

// runHeld runs args against a server that holds the second page until the
// command has asked for it, and returns what standard output had then,
// what it had once the command ended, standard error, and the exit code.
func runHeld(t *testing.T, args []string) (string, string, string, int) {
	t.Helper()
	release := make(chan struct{})
	asked := make(chan struct{})
	server := pagedServer(t, firstPathPage, secondPathPage, false, release, asked)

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

// TestNoProgressWithoutTerminal checks that a list read with --all writes
// no progress on a standard error that is not a terminal, whatever
// standard output is (TestListProgressLine has a terminal).
func TestNoProgressWithoutTerminal(t *testing.T) {
	release := make(chan struct{})
	close(release)
	server := pagedServer(t, firstPathPage, secondPathPage, false, release, nil)

	for _, format := range []string{"tsv", "table"} {
		_, stderr, exit := runCommand(t, []string{"paths", "work:", "--nearest", "--all", "-o", format, "--endpoint", server.URL})
		if exit != 0 || stderr != "" {
			t.Errorf("-o %s: exit %d, stderr %q; want nothing", format, exit, stderr)
		}
	}
}

// TestStorageListStreams checks that storage list --all -o tsv keeps the
// rows of a page answered before one that fails.
func TestStorageListStreams(t *testing.T) {
	first := `{"items": [` + standInStorage + `], "next_cursor": "c2", "total": 2}`
	release := make(chan struct{})
	close(release)

	failing := pagedServer(t, first, failedPage, true, release, nil)
	stdout, stderr, exit := runCommand(t, []string{"storage", "list", "--all", "-o", "tsv", "--endpoint", failing.URL})
	rows := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if exit != 1 || len(rows) != 2 || !strings.HasPrefix(rows[0], "slug\tkind\t") || !strings.HasPrefix(rows[1], "work\tfilesystem\t") {
		t.Errorf("exit %d, stdout %q; want 1 and the header and the first page's row", exit, stdout)
	}
	if !strings.HasPrefix(stderr, "error: the test failed the second page\n") {
		t.Errorf("stderr %q", stderr)
	}
}

// TestTSVHeaderOfAnEmptyList checks that a list read with --all and
// -o tsv whose first page has no row prints its header row, and once:
// find with no match, and ls of a listing that was cut before its
// first row, which prints the header row without --all too.
func TestTSVHeaderOfAnEmptyList(t *testing.T) {
	empty := `{"items": [], "next_cursor": null, "total": 0}`
	server := pagedServer(t, empty, empty, false, nil, nil)
	stdout, stderr, exit := runCommand(t, []string{"find", "work:", "--all", "-o", "tsv", "--endpoint", server.URL})
	if exit != 0 || strings.Count(stdout, "\n") != 1 || !strings.HasPrefix(stdout, "storage_id\tpath\t") {
		t.Errorf("find: exit %d, stderr %q, stdout %q; want the header row alone", exit, stderr, stdout)
	}
	stdout, _, exit = runCommand(t, []string{"find", "work:", "--all", "-o", "tsv", "--no-header", "--endpoint", server.URL})
	if exit != 0 || stdout != "" {
		t.Errorf("find --no-header: exit %d, stdout %q; want nothing", exit, stdout)
	}

	cut := `{"items": [], "next_cursor": null, "total": null, "listing": {"source": "live", "coverage": "truncated", "observed_at": "2026-11-20T10:00:00.000000000Z", "inventory_id": null}, "warnings": []}`
	server = pagedServer(t, cut, cut, false, nil, nil)
	one, _, _ := runCommand(t, []string{"ls", "work:", "-o", "tsv", "--endpoint", server.URL})
	stdout, stderr, exit = runCommand(t, []string{"ls", "work:", "--all", "-o", "tsv", "--endpoint", server.URL})
	if exit != 0 || strings.Count(stdout, "\n") != 1 || stdout != one {
		t.Errorf("ls: exit %d, stderr %q, stdout %q; want the header row alone, %q", exit, stderr, stdout, one)
	}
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

// TestStreamedNullPageIsAnError checks that a list read with --all
// -o tsv whose answer is a JSON null ends with exit 1 and says the answer
// is not a JSON object, as it does when the pages are joined.
func TestStreamedNullPageIsAnError(t *testing.T) {
	server := pagedServer(t, " null\n", "", false, nil, nil)
	_, stderr, exit := runCommand(t, []string{"machine", "list", "--all", "-o", "tsv", "--endpoint", server.URL})
	if exit != 1 || !strings.HasPrefix(stderr, "error: the server's answer is not a JSON object") {
		t.Errorf("exit %d, stderr %q; want 1 and that the answer is not a JSON object", exit, stderr)
	}
}
