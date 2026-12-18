// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// openTerminal opens a pseudo-terminal of width columns: the end a
// command writes on, a terminal by the command line's own test, and what
// was written there, once the writer is closed.
func openTerminal(t *testing.T, width uint16) (*os.File, func() string) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: width, Row: 40}); err != nil {
		t.Fatal(err)
	}

	var written bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&written, master)
	}()

	return terminal, func() string {
		_ = terminal.Close()
		<-done
		return strings.ReplaceAll(written.String(), "\r\n", "\n")
	}
}

// duRunner runs the command line against a record in home through the
// production backend: run fails the test on an exit other than 0 and
// gives standard error, and the query of the last usage report asked for is
// in *query, every one of them in *queries.
func duRunner(t *testing.T) (service.Home, func(*testing.T, io.Writer, ...string) string, *url.Values, *[]url.Values) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	var query url.Values
	var queries []url.Values
	connect := func(open func(context.Context, service.Home, string) (server.Backend, func() error, error)) cli.Connect {
		return func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			backend, closeRecord, err := open(ctx, home, "test")
			if err != nil {
				return nil, nil, err
			}
			handler := service.NewAPIHandler(backend)
			client, err := apiclient.Local(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/usage") {
					query = r.URL.Query()
					queries = append(queries, query)
				}
				handler.ServeHTTP(w, r)
			}))
			if err != nil {
				return nil, nil, errors.Join(err, closeRecord())
			}
			return client, closeRecord, nil
		}
	}
	read, write := connect(service.OpenReadBackend), connect(service.OpenBackend)
	run := func(t *testing.T, stdout io.Writer, args ...string) string {
		t.Helper()
		var stderr bytes.Buffer
		root := cli.New(read, write, stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		if status := cli.Run(t.Context(), root, args); status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, &stderr)
		}
		return stderr.String()
	}

	return home, run, &query, &queries
}

// TestDuBucketRefreshNote dates the rows actually shown after a prefix refresh.
func TestDuBucketRefreshNote(t *testing.T) {
	home, run, _, _ := duRunner(t)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := r.URL.Query().Get("prefix")
		fmt.Fprintf(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>fixture-bucket</Name><Prefix>%s</Prefix><IsTruncated>false</IsTruncated>`, prefix)
		for _, item := range []struct {
			key  string
			size int
		}{
			{"fresh/a", 2048},
			{"fresh/b", 2048},
			{"older/a", 1024},
			{"tiny/a", 1},
		} {
			if strings.HasPrefix(item.key, prefix) {
				fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>2025-01-01T00:00:00Z</LastModified><ETag>"e"</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`, item.key, item.size)
			}
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer endpoint.Close()
	run(t, io.Discard, "storage", "add", "s3://fixture-bucket", "--slug", "archive",
		"--s3-region", "us-east-1", "--endpoint-url", endpoint.URL, "--s3-path-style", "--anonymous", "--live-listing")
	run(t, io.Discard, "register", "archive:fresh/", "--no-refresh")
	run(t, io.Discard, "register", "archive:tiny/", "--no-refresh")
	run(t, io.Discard, "inventory", "create", "archive")

	view := func() string {
		terminal, written := openTerminal(t, 120)
		run(t, terminal, "du", "archive:")
		return written()
	}
	const note = " (some rows are newer)"
	var refreshed bytes.Buffer
	run(t, &refreshed, "refresh", "archive:fresh/", "-o", "json")
	var refresh apiv1.RefreshResult
	if err := json.Unmarshal(refreshed.Bytes(), &refresh); err != nil {
		t.Fatal(err)
	}
	out := view()
	t.Logf("adaptive output after refreshing fresh/:\n%s", out)
	lines := strings.Split(out, "\n")
	if !strings.Contains(out, " fresh/") || len(lines) < 3 || !strings.HasSuffix(lines[0], note) || strings.Count(out, note) != 1 {
		t.Errorf("the displayed refreshed prefix must say on the source line that some rows are newer:\n%s", out)
	}

	// The fixed table is one table, whatever standard output is: a pipe
	// receives what a terminal shows, ages aside, which a second apart
	// differ. Its source line says once that some rows are newer, and it
	// dates every row and prints those under TARGET relative to it.
	terminal, written := openTerminal(t, 120)
	run(t, terminal, "du", "archive:", "-d", "1")
	var piped bytes.Buffer
	run(t, &piped, "du", "archive:", "-d", "1")
	ages := regexp.MustCompile(`[0-9]+[smhd] ago`)
	table := written()
	if shown, received := ages.ReplaceAllString(table, "AGE"), ages.ReplaceAllString(piped.String(), "AGE"); shown != received {
		t.Errorf("the terminal shows:\n%s\na pipe receives:\n%s", shown, received)
	}
	lines = strings.Split(table, "\n")
	if len(lines) < 3 || !strings.HasSuffix(lines[0], note) || strings.Count(table, note) != 1 || !strings.Contains(lines[1], "OBSERVED") ||
		!regexp.MustCompile(`(?m)^fresh/ +2 `).MatchString(table) {
		t.Errorf("the fixed table must say once on its source line that some rows are newer, show OBSERVED, and print a row relative to TARGET:\n%s", table)
	}
	piped.Reset()
	run(t, &piped, "du", "archive:", "-d", "0")
	if table := piped.String(); strings.Contains(table, note) || strings.Contains(table, "OBSERVED") {
		t.Errorf("hidden refreshed rows dated the table:\n%s", table)
	}

	var classes bytes.Buffer
	run(t, &classes, "du", "archive:fresh/", "--by", "class")
	if out := classes.String(); !strings.Contains(out, "STANDARD") || strings.Contains(out, note) {
		t.Errorf("the displayed class row must use the listing time:\n%s", out)
	}

	t.Run("read times on the wire", func(t *testing.T) {
		backend, closeRecord, err := service.OpenReadBackend(t.Context(), home, "test")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = closeRecord() }()
		client, err := apiclient.Local(service.NewAPIHandler(backend))
		if err != nil {
			t.Fatal(err)
		}
		params := apiv1.GetUsageParams{Depth: new(0), View: new(apiv1.UsageViewLargest)}
		response, err := client.GetUsageWithResponse(t.Context(), "archive", &params)
		if err != nil {
			t.Fatal(err)
		}
		answer := response.JSON200
		if answer == nil || answer.Largest == nil {
			t.Fatalf("usage report has no largest entries: %s", response.Body)
		}

		dates := make(map[string]*apiv1.Timestamp)
		for _, row := range *answer.Largest {
			dates[row.Path] = row.ObservedAt
		}
		for _, key := range []string{"fresh/", "fresh/a", "fresh/b", "older/", "older/a", ""} {
			want := answer.ObservedAt.Time
			if strings.HasPrefix(key, "fresh/") {
				want = refresh.ObservedAt.Time
			}
			if got := dates[key]; got == nil || !got.Equal(want) {
				t.Errorf("largest entry %q observed at %v, want %v", key, got, want)
			}
		}
	})

	run(t, io.Discard, "inventory", "create", "archive")
	run(t, io.Discard, "refresh", "archive:tiny/")
	if out := view(); !strings.Contains(out, "(1 more)") || strings.Contains(out, note) {
		t.Errorf("a refresh confined to the fold must leave the listing source line alone:\n%s", out)
	}
}

// TestDuViewLeavesItsNotesOnScreen draws a priced Bucket on a terminal of
// 24 lines: the source line, the header, the rows, the empty line and the
// notes under them, wrapped at its width, and the prompt fit in it.
func TestDuViewLeavesItsNotesOnScreen(t *testing.T) {
	_, run, _, _ := duRunner(t)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>fixture-bucket</Name><IsTruncated>false</IsTruncated>`)
		for i := range 30 {
			fmt.Fprintf(w, `<Contents><Key>p%02d/a</Key><LastModified>2025-01-01T00:00:00Z</LastModified><ETag>"e"</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`, i, 1024*(30-i))
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer endpoint.Close()
	run(t, io.Discard, "storage", "add", "s3://fixture-bucket", "--slug", "archive",
		"--s3-region", "us-east-1", "--endpoint-url", endpoint.URL, "--s3-path-style", "--anonymous")
	run(t, io.Discard, "inventory", "create", "archive")

	const height, width = 24, 80
	terminal, written := openTerminal(t, width)
	if err := unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: width, Row: height}); err != nil {
		t.Fatal(err)
	}
	stderr := run(t, terminal, "du", "archive:")
	out := written()
	notes := 1
	for line := range strings.Lines(stderr) {
		notes += 1 + max(0, len([]rune(strings.TrimSuffix(line, "\n")))-1)/width
	}
	shown := strings.Count(out, "\n")
	if notes < 4 || shown+notes+1 > height || shown < 2+7 {
		t.Fatalf("%d lines of view and %d of notes and the prompt on a terminal of %d lines:\n%s%s", shown, notes+1, height, out, stderr)
	}
}

// TestDuDrawsTheViewOnATerminal runs du with standard output a
// pseudo-terminal: without --depth, --by and --sort, with table or wide,
// it asks for depth 0 and view largest and draws the view, with COST/MO
// and the mark of the registered ia/, its dates in UTC whatever the local
// zone. With --depth, --by, --sort or tsv on that terminal, and in table
// form into a buffer, it asks for no view and prints the fixed table.
func TestDuDrawsTheViewOnATerminal(t *testing.T) {
	home, run, queried, _ := duRunner(t)
	zone := time.Local
	time.Local = time.FixedZone("EST", -5*60*60)
	t.Cleanup(func() { time.Local = zone })

	var added bytes.Buffer
	run(t, &added, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "-o", "json")
	id := addedStorageID(t, added.Bytes())
	fixture, err := filepath.Abs("../service/testdata/s3-classes")
	if err != nil {
		t.Fatal(err)
	}
	if err := useFixture(t.Context(), home, id, fixture); err != nil {
		t.Fatal(err)
	}
	run(t, io.Discard, "register", "archive:ia/", "--no-refresh")

	for _, format := range []string{"table", "wide"} {
		t.Run("view "+format, func(t *testing.T) {
			terminal, written := openTerminal(t, 120)
			*queried = nil
			stderr := run(t, terminal, "du", "archive:", "-o", format)
			out := written()
			query := *queried
			if query.Get("view") != "largest" || query.Get("depth") != "0" {
				t.Fatalf("usage report query = %v, want depth 0 and view largest", query)
			}

			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			if len(lines) < 3 || !strings.HasPrefix(lines[0], "Inventory as of ") {
				t.Fatalf("view:\n%s", out)
			}
			heading := strings.Fields(lines[1])
			if strings.Join(heading, " ") != "size files share newest COST/MO REG path" {
				t.Fatalf("view heading = %q\n%s", lines[1], out)
			}
			if !strings.Contains(lines[2], " UTC ") {
				t.Fatalf("total row = %q, want its date in UTC\n%s", lines[2], out)
			}
			ia := ""
			for _, line := range lines[2:] {
				if strings.HasSuffix(line, " ia/") {
					ia = line
				}
			}
			fields := strings.Fields(ia)
			if len(fields) < 4 || fields[len(fields)-2] != "yes" || !strings.HasPrefix(fields[len(fields)-3], "$") && fields[len(fields)-3] != "<$1" {
				t.Fatalf("row of ia/ = %q, want its cost and the mark\n%s", ia, out)
			}
			if !strings.Contains(stderr, " list prices, in USD; bills and savings may differ.") {
				t.Fatalf("stderr = %q", stderr)
			}
		})
	}

	t.Run("view no header", func(t *testing.T) {
		terminal, written := openTerminal(t, 120)
		stderr := run(t, terminal, "du", "archive:", "--no-header")
		out := written()
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if len(lines) < 2 || !strings.HasPrefix(lines[0], "Inventory as of ") || !strings.Contains(lines[1], " UTC ") {
			t.Fatalf("want the source line, then the total row:\n%s", out)
		}
		if strings.Contains(out, "COST/MO") || !strings.Contains(stderr, " list prices, in USD; bills and savings may differ.") {
			t.Fatalf("want no view heading and the note of COST/MO under --no-header:\n%s\nstderr %q", out, stderr)
		}
		if !regexp.MustCompile(`(?m) yes +ia/$`).MatchString(out) {
			t.Fatalf("want the row of ia/:\n%s", out)
		}
	})

	t.Run("view too narrow for COST/MO", func(t *testing.T) {
		terminal, written := openTerminal(t, 20)
		stderr := run(t, terminal, "du", "archive:")
		out := written()
		if strings.Contains(out, "COST/MO") || strings.Contains(stderr, "Monthly storage estimate") || strings.Contains(stderr, "Deleting these objects") {
			t.Fatalf("want no cost and no note of one:\n%s\nstderr %q", out, stderr)
		}
	})

	for _, tc := range []struct {
		name     string
		args     []string
		terminal bool
		depth    string
	}{
		{"depth on a terminal", []string{"-d", "1"}, true, "1"},
		{"by class on a terminal", []string{"--by", "class"}, true, "0"},
		{"sort on a terminal", []string{"--sort", "size"}, true, "1"},
		{"tsv on a terminal", []string{"-o", "tsv"}, true, "1"},
		{"table into a buffer", nil, false, "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			*queried = nil
			var out string
			if tc.terminal {
				terminal, written := openTerminal(t, 120)
				run(t, terminal, append([]string{"du", "archive:"}, tc.args...)...)
				out = written()
			} else {
				var buffer bytes.Buffer
				run(t, &buffer, append([]string{"du", "archive:"}, tc.args...)...)
				out = buffer.String()
			}
			query := *queried
			if query.Has("view") || query.Get("depth") != tc.depth {
				t.Fatalf("usage report query = %v, want depth %s and no view", query, tc.depth)
			}
			if strings.Contains(out, "share") || strings.Contains(out, "REG") {
				t.Fatalf("not the fixed table:\n%s", out)
			}
		})
	}
}

// TestDuDrawsAFilesystemView checks a non-root target, joined rows, and
// disk folds whose overlapping file identities are absent from the answer.
func TestDuDrawsAFilesystemView(t *testing.T) {
	_, run, _, queries := duRunner(t)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	lab := testtemp.ResolvedDir(t)
	data := filepath.Join(lab, "data")
	file := filepath.Join(data, "linked", "left")
	writeDuFile(t, file, strings.Repeat("a", 32768))
	for i := range 24 {
		if err := os.Link(file, filepath.Join(data, "linked", fmt.Sprintf("right%02d", i))); err != nil {
			t.Fatal(err)
		}
	}
	// Keep the sparse branch visible beside the linked names in the row budget.
	// Its file holds more data than the linked one, so the order by allocated
	// bytes does not depend on directories having blocks (tmpfs gives none).
	sparse := filepath.Join(data, "sparse", "nested", "hole")
	writeDuFile(t, sparse, strings.Repeat("a", 40960))
	if err := os.Truncate(sparse, 1<<16); err != nil {
		t.Fatal(err)
	}
	run(t, io.Discard, "storage", "add", lab, "--slug", "lab")
	run(t, io.Discard, "inventory", "create", "lab")
	run(t, io.Discard, "register", "lab:data/sparse/nested")

	terminal, written := openTerminal(t, 120)
	*queries = nil
	run(t, terminal, "du", "lab:data")
	asked := *queries
	out := written()
	if len(asked) != 1 || asked[0].Get("view") != "largest" || asked[0].Get("depth") != "0" {
		t.Fatalf("usage report queries = %v, want one, at depth 0 and with view=largest", asked)
	}
	if !strings.Contains(out, "on disk") || !strings.Contains(out, "lab:data") ||
		!regexp.MustCompile(`(?m)^ *[0-9.]+ [KM]iB +1 .*yes + +sparse/nested/hole$`).MatchString(out) ||
		!regexp.MustCompile(`(?m)^ +\([0-9]+ more\)$`).MatchString(out) {
		t.Fatalf("want on-disk figures, a registered joined row, and a fold with no figures or bar:\n%s", out)
	}

	// Redirected output uses the same fixed view as an explicit depth 1.
	for _, format := range []string{"tsv", "json"} {
		t.Run(format, func(t *testing.T) {
			var redirected, fixed bytes.Buffer
			*queries = nil
			run(t, &redirected, "du", "lab:data", "-o", format)
			run(t, &fixed, "du", "lab:data", "-o", format, "-d", "1")
			for _, query := range *queries {
				if query.Has("view") || query.Get("depth") != "1" {
					t.Fatalf("usage report query = %v, want depth 1 without a view", query)
				}
			}
			if !bytes.Equal(redirected.Bytes(), fixed.Bytes()) {
				t.Fatalf("redirected output differs from depth 1:\n%s\n%s", &redirected, &fixed)
			}
		})
	}

	// Without --sort a Filesystem's rows are ordered by space on disk too:
	// the server orders by size, the figure a row is shown by.
	for _, test := range []struct {
		args []string
		sort string
	}{{[]string{"--sort", "size"}, "size"}, {[]string{"-d", "1"}, ""}} {
		args, sort := test.args, test.sort
		terminal, written = openTerminal(t, 120)
		*queries = nil
		run(t, terminal, append([]string{"du", "lab:data"}, args...)...)
		out = written()
		asked = *queries
		if len(asked) != 1 || asked[0].Has("view") || asked[0].Get("depth") != "1" || asked[0].Get("sort") != sort {
			t.Fatalf("du %v: usage report queries = %v, want one, at depth 1 sorted by %q and with no view", args, asked, sort)
		}
		if sparse, linked := strings.Index(out, "\nsparse "), strings.Index(out, "\nlinked "); sparse < 0 || linked <= sparse {
			t.Fatalf("du %v: want the fixed table ordered by allocated bytes:\n%s", args, out)
		}
	}

	t.Run("unread entries only", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("chmod 000 does not deny root")
		}
		locked := filepath.Join(data, "locked")
		writeDuFile(t, filepath.Join(locked, "hidden"), "hidden")
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(locked, 0o755); err != nil {
				t.Error(err)
			}
		})
		run(t, io.Discard, "inventory", "create", "lab")
		terminal, written := openTerminal(t, 120)
		stderr := run(t, terminal, "du", "lab:data")
		out := written()
		if !strings.Contains(out, "on disk") || strings.Contains(out, "≥") ||
			stderr != "note: 1 entry could not be read in this inventory\n" {
			t.Fatalf("want the adaptive view with bare figures and one unread-entry note:\n%s\nstderr: %s", out, stderr)
		}
	})
}

// TestDuDrawsATruncatedView checks the lower-bound figures from the
// first and only usage report response.
func TestDuDrawsATruncatedView(t *testing.T) {
	home, run, _, queries := duRunner(t)

	var added bytes.Buffer
	run(t, &added, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "-o", "json")
	id := addedStorageID(t, added.Bytes())
	fixture, err := filepath.Abs("../service/testdata/s3-classes")
	if err != nil {
		t.Fatal(err)
	}
	if err := useFixtureCoverage(t.Context(), home, id, fixture, storage.InventoryCoverageTruncated); err != nil {
		t.Fatal(err)
	}

	terminal, written := openTerminal(t, 120)
	*queries = nil
	stderr := run(t, terminal, "du", "archive:")
	out := written()
	asked := *queries
	if len(asked) != 1 || asked[0].Get("view") != "largest" || asked[0].Get("depth") != "0" {
		t.Fatalf("usage report queries = %v, want one, at depth 0 with view=largest", asked)
	}
	if !regexp.MustCompile(`(?m)^ *≥.* +≥12 .*≥\$.*archive:$`).MatchString(out) {
		t.Fatalf("want ≥ before the count, size and cost of archive::\n%s", out)
	}
	if !strings.Contains(stderr, "the listing is not complete") {
		t.Fatalf("stderr = %q", stderr)
	}

	// The unpriced count and size of a truncated answer are lower bounds
	// too: in the note, and in the UNPRICED cell of -o wide.
	if !regexp.MustCompile(`(?m)^note: ≥1 file, ≥3 B under archive: have no price`).MatchString(stderr) {
		t.Fatalf("want ≥ before the unpriced count and size in the note:\n%s", stderr)
	}
	var wide bytes.Buffer
	run(t, &wide, "du", "archive:", "-o", "wide")
	if !regexp.MustCompile(`(?m)^archive: .* ≥1 file, ≥3 B$`).MatchString(wide.String()) {
		t.Fatalf("want ≥ before the unpriced count and size of archive::\n%s", wide.String())
	}
}

func addedStorageID(t *testing.T, body []byte) extid.StorageID {
	t.Helper()
	var added apiv1.CreateStorageResult
	if err := json.Unmarshal(body, &added); err != nil {
		t.Fatal(err)
	}
	typed, err := extid.Parse(added.Storage.ID)
	if err != nil {
		t.Fatal(err)
	}

	return extid.StorageID{ID: typed}
}

// TestDuViewWritesTheNoteItCounted draws the view on a terminal against a
// record where a refresh lands between two reads of the paths measured
// after the inventory: du reads them once, counts that note's lines into
// the view's height and writes that same note under the rows.
func TestDuViewWritesTheNoteItCounted(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("NO_COLOR", "1")
	const listed = "2026-11-29T09:00:00.000000000Z"
	storage := `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`
	usage := `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj", "kind": "directory", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "observed_at": "` + listed + `", "coverage": "full", "subtree": {"file_count": 1, "size_bytes": 4096, "allocated_bytes": 4096}, "children": [], "classes": [], "registered": [], ` +
		`"largest": [{"path": "proj", "kind": "directory", "entry_count": 1, "registered": false, "estimated_storage_cost": null, "last_modified_at": null, "subtree": {"file_count": 1, "size_bytes": 4096, "allocated_bytes": 4096}}, ` +
		`{"path": "proj/run-1", "kind": "file", "entry_count": 0, "registered": true, "estimated_storage_cost": null, "last_modified_at": null, "subtree": {"file_count": 1, "size_bytes": 4096, "allocated_bytes": 4096}}]}`
	inventory := `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "result": {"coverage": "full", "file_count": 1, "listing_finished_at": "` + listed + `"}}`
	answers := []string{
		`{"items": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj/run-1"}], "next_cursor": null, "total": 1}`,
		`{"items": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj/run-1"}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj/run-2"}], "next_cursor": null, "total": 2}`,
	}
	var asked int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/storage/work" || r.URL.Path == "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0":
			_, _ = io.WriteString(w, storage)
		case strings.HasSuffix(r.URL.Path, "/usage"):
			_, _ = io.WriteString(w, usage)
		case r.URL.Path == "/api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0":
			_, _ = io.WriteString(w, inventory)
		case r.URL.Path == "/api/v1/paths/query", r.URL.Path == "/api/v1/paths":
			_, _ = io.WriteString(w, answers[min(asked, len(answers)-1)])
			asked++
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error": {"code": "NOT_FOUND", "message": "no route", "details": {}, "request_id": null}}`)
		}
	}))
	t.Cleanup(server.Close)

	terminal, written := openTerminal(t, 120)
	var stderr bytes.Buffer
	root := cli.New(nil, nil, terminal, &stderr, cli.BuildInfo{}, cli.Runners{})
	status := cli.Run(t.Context(), root, []string{"du", "work:proj", "--endpoint", server.URL})
	out := written()
	if status != 0 || !strings.Contains(out, "run-1") {
		t.Fatalf("du exited %d:\n%s%s", status, out, &stderr)
	}
	if want := "note: 1 registered path here was measured after this inventory (run-1)"; asked != 1 || !strings.Contains(stderr.String(), want) {
		t.Errorf("%d reads of the paths measured after the inventory, notes:\n%s\nwant one read and its note %q", asked, &stderr, want)
	}
}

// TestAnonymousBucketCommands checks the requests that reach the provider,
// including an explicit first reading in a batch.
func TestAnonymousBucketCommands(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	_, run, _, _ := duRunner(t)
	var requests atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Amz-Security-Token") != "" || r.URL.Query().Has("X-Amz-Credential") {
			t.Error("provider received credentials")
		}
		fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	defer provider.Close()
	run(t, io.Discard, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style")
	file := filepath.Join(t.TempDir(), "paths.json")
	if err := os.WriteFile(file, []byte(`{"items":[{"path":"batch/","refresh":true}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"du", "archive:"}, {"summary", "archive:"}, {"ls", "archive:"}, {"register", "archive:first/"}, {"edit", "archive:second/", "-d", "description"}, {"tag", "archive:third/", "site=lab"}, {"register", "archive:", "-f", file}} {
		before := requests.Load()
		run(t, io.Discard, append(args, "--anonymous")...)
		if requests.Load() == before {
			t.Errorf("%s made no provider request", args)
		}
	}
}

func TestDuLiveBucketClasses(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	_, run, _, _ := duRunner(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<ListBucketResult><Contents><Key>a</Key><Size>9</Size><StorageClass>GLACIER</StorageClass><LastModified>2025-01-01T00:00:00Z</LastModified></Contents><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	defer provider.Close()
	run(t, io.Discard, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style")
	for _, format := range []string{"json", "tsv"} {
		var previous string
		for _, mode := range []string{"--live", "--anonymous"} {
			var out bytes.Buffer
			run(t, &out, "du", "archive:", mode, "--by", "class", "-o", format)
			body := out.String()
			if format == "json" {
				var usage apiv1.PathUsage
				if err := json.Unmarshal(out.Bytes(), &usage); err != nil {
					t.Fatal(err)
				}
				cost := usage.EstimatedStorageCost
				if len(usage.Classes) != 1 || usage.Classes[0].Subtree.SizeBytes == nil || *usage.Classes[0].Subtree.SizeBytes != 9 ||
					cost == nil || cost.MonthlyUsd == nil || cost.BillableBytes != 9+40*1024 || cost.PriceBasis == nil || *cost.PriceBasis != apiv1.PriceBasisAssumed {
					t.Fatalf("%s classes or cost: %s", mode, body)
				}
				data, err := json.Marshal(usage.Classes)
				if err != nil {
					t.Fatal(err)
				}
				body = string(data)
			}
			if !strings.Contains(body, "GLACIER") || previous != "" && body != previous {
				t.Errorf("%s %s classes %q, previous %q", mode, format, body, previous)
			}
			previous = body
		}
	}
}

// TestDuNamesTheFolderItRead: du of archive:ia, a Bucket key that names
// its key prefix ia/, on a terminal, where the view of the largest items is
// refused as needing every file, or more folders than a read holds, reads
// ia/'s folders instead, and its note names archive:ia/, the path the
// usage report answered for, and why.
func TestDuNamesTheFolderItRead(t *testing.T) {
	for _, refusal := range []struct{ details, note string }{
		{`{"reason":"not_in_stored_totals","limit_files":1000000}`, "note: the largest items under archive:ia/ need each file, and it holds more than 1,000,000; these are its folders"},
		{`{"reason":"many_folders","limit_files":100000000,"limit_folders":1000000}`, "note: the largest items under archive:ia/ need more folders than a read holds, 1,000,000; these are its folders"},
	} {
		duNamesTheFolderItRead(t, refusal.details, refusal.note)
	}
}

func duNamesTheFolderItRead(t *testing.T, details, want string) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	connect := func(open func(context.Context, service.Home, string) (server.Backend, func() error, error)) cli.Connect {
		return func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			backend, closeRecord, err := open(ctx, home, "test")
			if err != nil {
				return nil, nil, err
			}
			handler := service.NewAPIHandler(backend)
			client, err := apiclient.Local(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/usage") && r.URL.Query().Get("view") == "largest" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = io.WriteString(w, `{"error":{"code":"USAGE_READ_LIMIT","message":"too many files","details":`+details+`,"request_id":null}}`)
					return
				}
				handler.ServeHTTP(w, r)
			}))
			if err != nil {
				return nil, nil, errors.Join(err, closeRecord())
			}
			return client, closeRecord, nil
		}
	}
	run := func(stdout io.Writer, args ...string) string {
		t.Helper()
		var stderr bytes.Buffer
		root := cli.New(connect(service.OpenReadBackend), connect(service.OpenBackend), stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		if status := cli.Run(t.Context(), root, args); status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, &stderr)
		}
		return stderr.String()
	}

	var added bytes.Buffer
	run(&added, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "-o", "json")
	fixture, err := filepath.Abs("../service/testdata/s3-classes")
	if err != nil {
		t.Fatal(err)
	}
	if err := useFixture(t.Context(), home, addedStorageID(t, added.Bytes()), fixture); err != nil {
		t.Fatal(err)
	}

	terminal, written := openTerminal(t, 120)
	stderr := run(terminal, "du", "archive:ia")
	_ = written()
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}

	// On one terminal the note follows the folders it explains.
	shared, sharedWritten := openTerminal(t, 120)
	root := cli.New(connect(service.OpenReadBackend), connect(service.OpenBackend), shared, shared, cli.BuildInfo{}, cli.Runners{})
	if status := cli.Run(t.Context(), root, []string{"du", "archive:ia"}); status != 0 {
		t.Fatalf("du exited %d", status)
	}
	screen := sharedWritten()
	note := strings.Index(screen, "note: the largest items under")
	if folders := strings.Index(screen, "archive:ia/"); note < 0 || folders < 0 || note < folders {
		t.Errorf("terminal = %q, want the note after the folders", screen)
	}
}
