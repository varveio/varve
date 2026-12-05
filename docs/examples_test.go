// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

// Package docs holds the tests of the hand-written documentation.
//
// TestExamples runs the command examples of the repository's README and of
// the published guide and concept pages against the built varve binary. It
// compares the output each page shows with the real output. A page marks every
// example it runs with an HTML comment on the line before the fence:
//
//	<!-- example: seed=empty -->     start a fresh work directory and record
//	<!-- example: seed=disk -->      start with synthetic checkouts and session logs
//	<!-- example: continue -->       resume the current seed's shell
//	<!-- example: continue exit=1 -->
//	<!-- example: second-terminal -->  run in a new shell in the same work
//	                                   directory, as a second terminal would;
//	                                   the next example continues the first
//
// A marker may also stand in for what the test cannot reach:
//
//	bucket=NAME     a typed s3://NAME is listed from a stand-in for that
//	                bucket on this machine (bucket_test.go).
//	bucket-away     the stand-in is stopped before the fence runs, so a
//	                command that would read the bucket fails
//	disk=PATH       substitute the corresponding folder in the disk fixture
//	                for the example disk path beginning with / or ~/
//	real-run        a provider read in a seed with a bucket stand-in. Its
//	                counts, paths and sizes can differ. Compare their forms,
//	                preserving table headings, literal cells and row counts.
//	real-run=disk   allocated sizes in a README fence may differ by filesystem.
//
// A console fence holds commands after "$ " (a line ending in a backslash
// continues on the next line), the standard output after each command as
// plain lines, and its standard error as lines beginning "stderr> ". Each
// line of a sh fence is one command, except that a fence opening with "("
// runs whole as a subshell; a sh fence checks exits alone.
//
// The README's console fences show what a terminal shows instead: standard
// output, then standard error, as plain lines. The test runs no terminal,
// so it leaves out of the comparison what only a terminal adds: the count
// of rows after a table (note: 2 rows) and the empty line before the first
// note. Empty lines that end a README command's output are left out.
// The disk example shows paths relative to its example home folder.
// Each command must exit 0 unless its fence names another exit. Every
// console and sh fence of a listed page must be marked.
//
// The comparison ignores what differs between machines and runs, and
// nothing else:
//
//   - a run of spaces is one space, so a column may be wider or narrower;
//   - "…" in a shown line stands for any text of the real line; alone it
//     stands for any number of lines, including none, in the same stream.
//     A trailing "stderr> …" accepts any new warning. A gap beside a line
//     whose presence, absence or completeness the prose asserts loses that proof;
//   - an ID (inv_ and 20 characters) or a UTC time stands for any ID or time,
//     and each shown value stands for the same real value wherever it is
//     shown on the page, so a page that shows one inventory twice is checked
//     to show one inventory twice; two IDs shown differently must be two
//     real IDs, while two times shown differently may be one real time,
//     because two events can fall in one minute;
//   - an age such as "0s ago" stands for any age.
//
// An example inventories the whole mount that holds its work directory. The
// work directory is made under TMPDIR, which must be on a mount this user can
// read whole and that holds few entries, so that the listing leaves nothing
// out and the sizes shown are the files' sizes. When it is not, the test is
// skipped and says why, unless VARVE_REQUIRE_EXAMPLES is set: a job that
// provides such a mount sets it, and there the test fails instead, and fails
// too when a listed page did not run, as under a -run filter, or when no
// page ran an example.
//
// The binary is VARVE_BIN when it is set, and otherwise built by the test.
package docs

import (
	"bufio"
	"bytes"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/testtemp"
)

// readme is the repository's README, relative to docs/.
const readme = "../README.md"

// examplePages returns the pages whose every example runs, relative to
// docs/: the README, and each Markdown page under guide/ or concepts/
// that published.txt names, itself or by its folder.
func examplePages() ([]string, error) {
	manifest, err := os.ReadFile("published.txt")
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{readme: true}
	for _, entry := range strings.Fields(string(manifest)) {
		rel, ok := strings.CutPrefix(entry, "docs/")
		dir, _, _ := strings.Cut(rel, "/")
		if !ok || (dir != "guide" && dir != "concepts") {
			continue
		}
		pages := []string{rel}
		if strings.HasSuffix(rel, "/") {
			if pages, err = filepath.Glob(rel + "*.md"); err != nil {
				return nil, err
			}
		}
		for _, page := range pages {
			seen[page] = true
		}
	}

	return slices.Sorted(maps.Keys(seen)), nil
}

// commandTimeout bounds one command of an example.
const commandTimeout = 2 * time.Minute

// maxMountEntries is the most files and folders a mount that holds the work
// directory may have, so that listing it whole stays quick.
const maxMountEntries = 200000

func TestExamples(t *testing.T) {
	// A skip does not show in go test's summary, so a job that provides a
	// qualifying mount opts in to fail instead, and to fail when no page ran.
	required := os.Getenv("VARVE_REQUIRE_EXAMPLES") != ""

	base := testtemp.ResolvedDir(t)
	if err := readableWhole(base); err != nil {
		reason := fmt.Sprintf("cannot prove the examples on this machine: %v; run the test with TMPDIR on a small mount this user can read whole, such as a tmpfs of its own", err)
		if required {
			t.Fatal(reason)
		}
		t.Skip(reason)
	}

	pages, err := examplePages()
	if err != nil {
		t.Fatal(err)
	}
	bin := varveBinary(t)

	var entered []string
	ran := 0
	for _, page := range pages {
		t.Run(page, func(t *testing.T) {
			entered = append(entered, page)
			content, err := os.ReadFile(page)
			if err != nil {
				t.Fatal(err)
			}

			examples, err := parseExamples(string(content))
			if err != nil {
				t.Fatalf("%s: %v", page, err)
			}

			runExamples(t, page, bin, base, examples)
			if len(examples) > 0 {
				ran++
			}
		})
	}

	if !required {
		return
	}
	missing := slices.DeleteFunc(slices.Clone(pages), func(page string) bool {
		return slices.Contains(entered, page)
	})
	if len(missing) > 0 {
		t.Errorf("VARVE_REQUIRE_EXAMPLES is set, but %d of %d listed pages did not run: %s", len(missing), len(pages), strings.Join(missing, ", "))
	}
	if ran == 0 {
		t.Errorf("VARVE_REQUIRE_EXAMPLES is set, but no page ran an example; %d pages are listed", len(pages))
	}
}

func TestBindingsTakeTwoTimesAsOneTimeButNotTwoIDsAsOneID(t *testing.T) {
	b := newBindings()
	shown := []string{"Added: 2026-11-28 15:20 UTC", "Measured: 2026-11-28 15:21 UTC"}
	real := []string{"Added: 2026-01-02 03:04 UTC", "Measured: 2026-01-02 03:04 UTC"}
	if diff := b.compare(shown, real, false); diff != "" {
		t.Errorf("two shown times for one real time:\n%s", diff)
	}

	b = newBindings()
	shown = []string{"inv_aaaaaaaaaaaaaaaaaaaa", "inv_bbbbbbbbbbbbbbbbbbbb"}
	real = []string{"inv_cccccccccccccccccccc", "inv_cccccccccccccccccccc"}
	if diff := b.compare(shown, real, false); diff == "" {
		t.Error("two shown IDs matched one real ID")
	}
}

func TestGuideOutput(t *testing.T) {
	for _, tc := range []struct {
		name, shown, real string
		realRun, want     bool
	}{
		{"gap spans lines", "first\n…\nlast", "first\na\nb\nlast", false, true},
		{"gap spans no lines", "first\n…\nlast", "first\nlast", false, true},
		{"gap preserves order", "first\n…\nlast", "last\na\nfirst", false, false},
		{"extra line needs a gap", "first", "first\nlast", false, false},
		{"exact outside real-run", "9 files", "2 files", false, false},
		{"renamed row", "VALUE  PATHS\ndana  3", "VALUE  PATHS\nlee  3", true, false},
		{"invented row", "PATH  SIZE\na/  1 GiB\nb/  2 GiB", "PATH  SIZE\na/  1 GiB", true, false},
		{"changed word", "COUNT  KIND\n3  prefix", "COUNT  KIND\n3  object", true, false},
		{"table words stay literal after a number", "COUNT  NAME\n3  runs", "COUNT  NAME\n3  run", true, false},
		{"unit in a separate cell", "COUNT  LABEL\n3  B", "COUNT  LABEL\n3  KiB", true, false},
		{"changed table number", "VALUE  PATHS\ndana  3", "VALUE  PATHS\ndana  4", false, false},
		{"table gap", "VALUE  SIZE\n…\ndana  1 TiB", "VALUE  SIZE\n—  4 GiB\nlee  3 GiB\ndana  2 GiB", true, true},
		{"real-run size", "9 files, 2 TiB", "2 files, 1 MiB", true, true},
		{"real-run still needs a size", "9 files, 2 TiB", "2 files, 1", true, false},
		{"real-run still needs the header", "NAME SIZE", "PATH SIZE", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diff := newBindings().compare(outputLines(tc.shown), outputLines(tc.real), tc.realRun)
			if (diff == "") != tc.want {
				t.Fatalf("match = %t, want %t\n%s", diff == "", tc.want, diff)
			}
		})
	}
}

func TestRealRunNeedsBucketInCurrentSeed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		markers []string
		valid   bool
	}{
		{"same fence", []string{"seed=empty bucket=demo real-run"}, true},
		{"continuation", []string{"seed=empty", "continue bucket=demo", "continue real-run"}, true},
		{"missing", []string{"seed=empty real-run"}, false},
		{"new seed", []string{"seed=empty bucket=demo", "seed=empty", "continue real-run"}, false},
		{"stopped", []string{"seed=empty bucket=demo", "continue bucket-away", "continue real-run"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var page strings.Builder
			for _, marker := range tc.markers {
				fmt.Fprintf(&page, "<!-- example: %s -->\n```console\n$ varve inventory create demo\n```\n", marker)
			}
			if _, err := parseExamples(page.String()); (err == nil) != tc.valid {
				t.Errorf("parse error = %v, want valid = %t", err, tc.valid)
			}
		})
	}
}

func TestModelPagesRunExamples(t *testing.T) {
	pages, err := examplePages()
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range modelPages {
		if !slices.Contains(pages, model) {
			t.Errorf("%s: model page missing from the example suite", model)
		}
	}
}

func TestShFenceRunsEachLineButASubshellWhole(t *testing.T) {
	page := "<!-- example: seed=empty -->\n```sh\nvarve help storage add\n\nvarve help targets\n```\n" +
		"<!-- example: continue -->\n```sh\n(\nset -eu\nvarve help output\n)\n```\n"
	examples, err := parseExamples(page)
	if err != nil {
		t.Fatal(err)
	}

	var got [][]string
	for _, ex := range examples {
		var texts []string
		for _, cmd := range ex.commands {
			texts = append(texts, cmd.text)
		}
		got = append(got, texts)
	}
	want := [][]string{
		{"varve help storage add", "varve help targets"},
		{"(\nset -eu\nvarve help output\n)"},
	}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("commands = %q, want %q", got, want)
	}
}

// example is one marked fence of a page.
type example struct {
	line           int
	seed           string
	secondTerminal bool
	exit           int
	compare        bool
	bucket         string
	bucketAway     bool
	disk           string
	realRun        bool
	diskSizes      bool
	commands       []command
}

// command is one command of an example with the output the page shows.
type command struct {
	line   int
	text   string
	stdout []string
	stderr []string
}

var markerPattern = regexp.MustCompile(`^<!-- example: (.*) -->$`)

// parseExamples reads the marked fences of a page and refuses a console or
// sh fence that has no marker, and a marker that no fence follows.
func parseExamples(content string) ([]example, error) {
	lines := strings.Split(content, "\n")
	var examples []example
	var marker string
	markerLine := 0
	hasBucket := false

	for i := 0; i < len(lines); i++ {
		line := lines[i]

		if m := markerPattern.FindStringSubmatch(line); m != nil {
			marker, markerLine = m[1], i+1
			continue
		}

		if !strings.HasPrefix(line, "```") {
			if marker != "" && strings.TrimSpace(line) != "" {
				return nil, fmt.Errorf("line %d: example marker is not followed by a fence", markerLine)
			}
			continue
		}

		lang := strings.TrimPrefix(line, "```")
		end := i + 1
		for end < len(lines) && lines[end] != "```" {
			end++
		}
		if end == len(lines) {
			return nil, fmt.Errorf("line %d: fence is not closed", i+1)
		}
		body := lines[i+1 : end]
		fenceLine := i + 1
		i = end

		if lang != "console" && lang != "sh" {
			if marker != "" {
				return nil, fmt.Errorf("line %d: example marker on a %q fence", markerLine, lang)
			}
			continue
		}
		if marker == "" {
			return nil, fmt.Errorf("line %d: %s fence has no example marker", fenceLine, lang)
		}

		ex, err := parseExample(marker, lang == "console", fenceLine, body)
		if err != nil {
			return nil, fmt.Errorf("line %d: %v", markerLine, err)
		}
		if len(examples) == 0 && ex.seed == "" {
			return nil, fmt.Errorf("line %d: the first example names no seed", markerLine)
		}

		if ex.seed != "" {
			hasBucket = false
		}
		if ex.bucket != "" {
			hasBucket = true
		}
		if ex.bucketAway {
			hasBucket = false
		}
		if ex.realRun && !hasBucket {
			return nil, fmt.Errorf("line %d: real-run requires a bucket= stand-in in this seed", markerLine)
		}

		examples = append(examples, ex)
		marker = ""
	}

	if marker != "" {
		return nil, fmt.Errorf("line %d: example marker is not followed by a fence", markerLine)
	}
	return examples, nil
}

// parseExample reads one fence under its marker's words.
func parseExample(marker string, console bool, fenceLine int, body []string) (example, error) {
	ex := example{line: fenceLine, compare: console}

	for _, word := range strings.Fields(marker) {
		key, value, _ := strings.Cut(word, "=")
		switch {
		case key == "continue" && value == "":
		case key == "seed" && (value == "empty" || value == "disk"):
			ex.seed = value
		case key == "second-terminal" && value == "":
			ex.secondTerminal = true
		case key == "bucket" && value != "":
			ex.bucket = value
		case key == "bucket-away" && value == "":
			ex.bucketAway = true
		case key == "disk" && (strings.HasPrefix(value, "/") || strings.HasPrefix(value, "~/")):
			ex.disk = value
		case key == "real-run" && value == "":
			ex.realRun = true
		case key == "real-run" && value == "disk":
			ex.diskSizes = true
		case key == "exit":
			code, err := strconv.Atoi(value)
			if err != nil {
				return ex, fmt.Errorf("exit %q is not a number", value)
			}
			ex.exit = code
		default:
			return ex, fmt.Errorf("unknown example word %q", word)
		}
	}

	if ex.seed != "" && ex.secondTerminal {
		return ex, fmt.Errorf("a seed example cannot run in a second terminal")
	}

	if !console {
		ex.commands = scriptCommands(fenceLine, body)
		body = nil
	}
	for j := 0; j < len(body); j++ {
		line := body[j]
		lineNo := fenceLine + 1 + j

		if strings.HasPrefix(line, "$ ") {
			text := strings.TrimPrefix(line, "$ ")
			for strings.HasSuffix(text, `\`) && j+1 < len(body) {
				j++
				text += "\n" + body[j]
			}
			ex.commands = append(ex.commands, command{line: lineNo, text: text})
			continue
		}

		if len(ex.commands) == 0 {
			return ex, fmt.Errorf("line %d: output before the first command", lineNo)
		}
		last := &ex.commands[len(ex.commands)-1]
		if rest, ok := strings.CutPrefix(line, "stderr> "); ok {
			last.stderr = append(last.stderr, rest)
		} else {
			last.stdout = append(last.stdout, line)
		}
	}

	if len(ex.commands) == 0 {
		return ex, fmt.Errorf("fence has no command")
	}
	if ex.exit != 0 && len(ex.commands) != 1 {
		return ex, fmt.Errorf("an exit is named for a fence of %d commands", len(ex.commands))
	}
	return ex, nil
}

// scriptCommands returns the commands of a sh fence: each line that is not
// blank, so that a command's exit is never hidden by the next one's, or the
// whole fence when its first line opens a subshell whose syntax spans lines.
func scriptCommands(fenceLine int, body []string) []command {
	if len(body) > 0 && body[0] == "(" {
		return []command{{line: fenceLine + 1, text: strings.Join(body, "\n")}}
	}

	var commands []command
	for j, line := range body {
		if strings.TrimSpace(line) != "" {
			commands = append(commands, command{line: fenceLine + 1 + j, text: line})
		}
	}
	return commands
}

// runExamples runs a page's examples in order, one shell for each seed and
// the examples that continue it, and a new shell beside it for each example
// in a second terminal. The page's bucket stand-in starts at the first
// example that names one in a seed and stops at bucket-away or the next seed.
func runExamples(t *testing.T, page, bin, base string, examples []example) {
	b := newBindings()
	var sh *shell
	var stand *bucketStandIn

	defer func() {
		if sh != nil {
			sh.close(t)
		}
	}()

	for _, ex := range examples {
		if ex.seed != "" {
			if stand != nil {
				stand.Close()
				stand = nil
			}
			if sh != nil {
				sh.close(t)
			}
			sh = startShell(t, bin, base)
			if ex.seed == "disk" {
				seedDisk(t, filepath.Join(sh.root, "work"))
			}
		}

		if ex.bucket != "" && stand == nil {
			stand = startBucketStandIn(t, ex.bucket)
		}
		fenceStand := stand
		if ex.bucketAway && stand != nil {
			stand.Close()
			stand = nil
		}

		if !ex.secondTerminal {
			runExample(t, sh, page, ex, b, fenceStand)
			continue
		}
		func() {
			second := sh.secondTerminal(t)
			defer second.close(t)
			runExample(t, second, page, ex, b, fenceStand)
		}()
	}
}

// seedDisk builds three synthetic checkouts and a session log layout.
func seedDisk(t *testing.T, work string) {
	t.Helper()

	files := map[string]int{
		"code/axios/.git/HEAD": 8, "code/axios/node_modules/package.js": 16,
		"code/chalk/.git/HEAD": 4, "code/chalk/node_modules/package.js": 8,
		"code/express/.git/HEAD": 2, "code/express/node_modules/package.js": 4,
	}
	for n := 1; n <= 30; n++ {
		date := fmt.Sprintf("2026-05-%02d", n)
		name := fmt.Sprintf("rollout-%sT09-14-13-019e4ef6-bbfa-7340-aad5-%012d.jsonl", date, n)
		files[filepath.Join(".codex", "sessions", "2026", "05", date[8:], name)] = 1
	}

	for name, kib := range files {
		path := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, kib*1024), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// runExample runs the commands of one example in sh and compares their
// output with what the page shows.
func runExample(t *testing.T, sh *shell, page string, ex example, b *bindings, stand *bucketStandIn) {
	for _, cmd := range ex.commands {
		where := fmt.Sprintf("%s:%d", page, cmd.line)
		var readsBefore int64
		if ex.realRun {
			readsBefore = stand.reads.Load()
		}
		text := ex.standIns(cmd.text, sh, stand)
		// A reader pastes the ID printed by create into inventory show.
		if id, ok := strings.CutPrefix(text, "varve inventory show "); ok && idPattern.MatchString(id) {
			if actual, bound := b.real[id]; bound {
				text = "varve inventory show " + actual
			}
		}
		got := sh.run(t, text)
		if ex.realRun && stand.reads.Load() == readsBefore {
			t.Errorf("%s: %q did not read the bucket stand-in; remove real-run", where, cmd.text)
		}

		if got.exit != ex.exit {
			t.Errorf("%s: %q exited %d, want %d\nstdout:\n%s\nstderr:\n%s",
				where, cmd.text, got.exit, ex.exit, got.stdout, got.stderr)
		}
		if !ex.compare {
			continue
		}

		if stand != nil {
			cmd = withStandInPrices(cmd)
		}
		if page == readme {
			compareTerminal(t, where, sh, cmd, got, b, ex)
			continue
		}
		if diff := b.compare(cmd.stdout, outputLines(got.stdout), ex.realRun); diff != "" {
			t.Errorf("%s: standard output of %q:\n%s", where, cmd.text, diff)
		}
		stderr := outputLines(got.stderr)
		if diff := b.compare(cmd.stderr, stderr, ex.realRun); diff != "" {
			t.Errorf("%s: standard error of %q:\n%s", where, cmd.text, diff)
		}
	}
}

// rowCountPattern matches the count of rows a terminal prints after a table.
var rowCountPattern = regexp.MustCompile(`^note: [\d,]+ rows?$`)

// diskSizePattern matches an allocated size at the end of a table row or in a registration line.
var diskSizePattern = regexp.MustCompile(`( {2,}|, )\d+(?:\.\d+)? (?:B|[KMGTPE]iB)($| on disk\)$)`)

// compareTerminal compares the output a README console fence shows, as a
// terminal shows it, with the command's standard output and standard error,
// or only their forms for a real run.
func compareTerminal(t *testing.T, where string, sh *shell, cmd command, got result, b *bindings, ex example) {
	t.Helper()

	var shown []string
	for i, line := range cmd.stdout {
		next := ""
		if i+1 < len(cmd.stdout) {
			next = cmd.stdout[i+1]
		}
		switch {
		case rowCountPattern.MatchString(line):
		case line == "" && (strings.HasPrefix(next, "note: ") || strings.HasPrefix(next, "warning: ")):
		default:
			shown = append(shown, line)
		}
	}
	for len(shown) > 0 && shown[len(shown)-1] == "" {
		shown = shown[:len(shown)-1]
	}

	work := filepath.Join(sh.root, "work")
	top, _, err := mountTop(work)
	if err != nil {
		t.Fatal(err)
	}
	workAddress := "home:" + strings.TrimPrefix(work, strings.TrimRight(top, "/")+"/") + "/"
	shown = append(shown, cmd.stderr...)
	real := append(outputLines(got.stdout), outputLines(got.stderr)...)
	for i, line := range real {
		real[i] = strings.ReplaceAll(line, workAddress, "home:")
	}

	if strings.HasPrefix(cmd.text, "varve du ./") && len(shown) >= 3 && len(real) >= 3 {
		compareReadmeDuHeader(t, where, shown[1], real[1], real[2], ex.diskSizes)
	}
	if ex.diskSizes {
		for _, lines := range [][]string{shown, real} {
			for i, line := range lines {
				lines[i] = diskSizePattern.ReplaceAllString(line, `${1}<size>${2}`)
			}
		}
	}
	if diff := b.compare(shown, real, ex.realRun); diff != "" {
		t.Errorf("%s: output of %q:\n%s", where, cmd.text, diff)
	}
}

var (
	tableHeading = regexp.MustCompile(`^[A-Z][A-Z/-]*( [A-Z][A-Z/-]*)+$`)
	columnGap    = regexp.MustCompile(` {2,}|\t+`)
	sizeUnit     = regexp.MustCompile(`^(?:B|KiB|MiB|GiB|TiB|PiB)\b`)
	pluralS      = regexp.MustCompile(`^(\pL+)s\b`)
)

// forms returns the form of each line of a real run's output, as the
// real-run marker describes it. Each line still has to match.
// A table's rows follow its heading up to a blank line or a note.
func forms(lines []string) []string {
	var out []string
	inTable := false
	for _, raw := range lines {
		line := normalize(raw)
		switch {
		case line == "…":
		case line == "" || strings.HasPrefix(line, "note: "):
			inTable = false
		case tableHeading.MatchString(strings.TrimSpace(line)):
			inTable = true
		case inTable:
			cells := columnGap.Split(strings.TrimSpace(raw), -1)
			for i, cell := range cells {
				cells[i] = wordForm(cell, true)
			}
			line = strings.Join(cells, " ")
		default:
			line = wordForm(line, false)
		}
		out = append(out, line)
	}
	return out
}

// wordForm preserves literal words and distinguishes a size from a bare count.
// Outside tables a count can change the following word from singular to plural.
func wordForm(text string, tableCell bool) string {
	var words []string
	for _, word := range strings.Fields(text) {
		afterNumber := len(words) > 0 && words[len(words)-1] == "#"
		if unit := sizeUnit.FindString(word); afterNumber && unit != "" {
			words[len(words)-1] = "#size" + word[len(unit):]
			continue
		}
		value := word
		if !tableCell {
			value = strings.TrimRight(word, ":") // Preserve labels such as "Inventory:".
		}
		switch {
		case strings.ContainsAny(value, "0123456789/:"):
			word = "#"
		case strings.HasPrefix(word, "#"):
			word = "#" + word // Escape a literal placeholder.
		case afterNumber && !tableCell:
			word = pluralS.ReplaceAllString(word, "$1")
		}
		words = append(words, word)
	}
	return strings.Join(words, " ")
}

// compareReadmeDuHeader checks the exact heading after the work address in
// the first row has been shortened. FILES and its first value are both
// right-aligned, so the shortened row gives the new end of that column.
func compareReadmeDuHeader(t *testing.T, where, shown, header, firstRow string, diskSizes bool) {
	t.Helper()

	_, rest, _ := strings.Cut(firstRow, " ")
	values := strings.TrimLeft(rest, " ")
	count, _, _ := strings.Cut(values, " ")
	countEnd := len(firstRow) - len(values) + len(count)
	padding := countEnd - len("PATH") - len("FILES")
	files := strings.Index(header, "FILES")
	if files < len("PATH")+2 || padding < 2 || count == "" {
		t.Errorf("%s: cannot align du table heading %q with %q", where, header, firstRow)
		return
	}
	want := header[:len("PATH")] + strings.Repeat(" ", padding) + header[files:]
	if diskSizes {
		// Right alignment lets the size column's width change with its values.
		shown, _, _ = strings.Cut(shown, "  ON DISK")
		want, _, _ = strings.Cut(want, "  ON DISK")
		shown, want = strings.TrimRight(shown, " "), strings.TrimRight(want, " ")
	}
	if shown != want {
		t.Errorf("%s: du table heading = %q, want %q", where, shown, want)
	}
}

// standIns returns a command's text with the stand-ins of its example in
// place, substituting the corresponding fixture folder for a disk
// placeholder and adding a bucket stand-in endpoint after its s3:// URI.
func (ex example) standIns(text string, sh *shell, stand *bucketStandIn) string {
	if ex.disk != "" {
		dir := filepath.Join(sh.root, "work", "code")
		if strings.HasSuffix(ex.disk, "/sessions") {
			dir = filepath.Join(sh.root, "work", ".codex", "sessions")
		}
		text = strings.ReplaceAll(text, ex.disk, dir)
	}
	if ex.bucket != "" {
		uri := "s3://" + ex.bucket
		endpoint := uri + " --endpoint-url " + stand.URL + " --s3-path-style"
		if ex.bucket == "example-archive" {
			endpoint += " --anonymous" // Only the loopback stand-in is public.
		}
		text = strings.ReplaceAll(text, uri, endpoint)
	}
	return text
}

// outputLines splits a command's output into its lines.
func outputLines(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\n"), "\n")
}

// varveBinary returns VARVE_BIN made absolute, or a varve built for the test.
func varveBinary(t *testing.T) string {
	if bin := os.Getenv("VARVE_BIN"); bin != "" {
		abs, err := filepath.Abs(bin)
		if err != nil {
			t.Fatal(err)
		}
		return abs
	}

	bin := filepath.Join(t.TempDir(), "varve")
	build := exec.Command("go", "build", "-o", bin, "../cmd/varve")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// shell is one sh that runs the commands of a seed's examples in a private
// work directory, so that a variable or a cd carries to the next command.
// Its commands' output goes to files in streams.
type shell struct {
	root    string
	streams string
	cmd     *exec.Cmd
	stdin   *bufio.Writer
	stdinW  *os.File
	control *bufio.Reader
	ctrlR   *os.File
	own     bytes.Buffer
	count   int
}

// result is what one command did.
type result struct {
	exit   int
	stdout string
	stderr string
}

// readableWhole reports why a listing of the mount that holds dir would
// leave something out or take long: a folder on it cannot be opened,
// another mount is below it, or it holds more than maxMountEntries entries.
// It asks the system, not Varve, and does not follow symbolic links.
func readableWhole(dir string) error {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	top, dev, err := mountTop(dir)
	if err != nil {
		return err
	}

	entries := 0
	return filepath.WalkDir(top, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%s is on mount %s, and %v", dir, top, err)
		}
		entries++
		if entries > maxMountEntries {
			return fmt.Errorf("%s is on mount %s, which holds more than %d entries", dir, top, maxMountEntries)
		}
		if !d.IsDir() || path == top {
			return nil
		}

		below, err := deviceOf(path)
		if err != nil {
			return fmt.Errorf("%s is on mount %s, and %v", dir, top, err)
		}
		if below != dev {
			return fmt.Errorf("%s is on mount %s, which has another mount below it at %s", dir, top, path)
		}
		return nil
	})
}

// mountTop returns the highest folder above dir, dir itself included, on the
// same device, and that device.
func mountTop(dir string) (string, uint64, error) {
	dev, err := deviceOf(dir)
	if err != nil {
		return "", 0, err
	}

	top := dir
	for top != "/" {
		parent := filepath.Dir(top)
		up, err := deviceOf(parent)
		if err != nil {
			return "", 0, err
		}
		if up != dev {
			break
		}
		top = parent
	}
	return top, dev, nil
}

// deviceOf returns the device that holds path, without following a symbolic
// link.
func deviceOf(path string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return 0, &os.PathError{Op: "lstat", Path: path, Err: err}
	}
	return uint64(st.Dev), nil
}

// startShell starts sh in a new empty work directory under base with its own
// home, record and temporary folder, and varve first on its PATH.
func startShell(t *testing.T, bin, base string) *shell {
	root, err := os.MkdirTemp(base, "varve-docs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })

	work := filepath.Join(root, "work")
	binDir := filepath.Join(root, "bin")
	for _, dir := range []string{work, binDir, filepath.Join(root, "home"), filepath.Join(root, "tmp")} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	testtemp.Symlink(t, bin, filepath.Join(binDir, "varve"))
	return openShell(t, root, root)
}

// secondTerminal starts another sh in the work directory of sh, with the
// same environment and none of the variables sh has set.
func (sh *shell) secondTerminal(t *testing.T) *shell {
	streams, err := os.MkdirTemp(sh.root, "terminal-")
	if err != nil {
		t.Fatal(err)
	}
	return openShell(t, sh.root, streams)
}

// openShell starts sh in the work directory under root, its commands' output
// going to files in streams.
func openShell(t *testing.T, root, streams string) *shell {
	work := filepath.Join(root, "work")
	binDir := filepath.Join(root, "bin")

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctrlR, ctrlW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	sh := &shell{root: root, streams: streams, stdinW: stdinW, ctrlR: ctrlR}
	sh.cmd = exec.Command("sh")
	sh.cmd.Dir = work
	sh.cmd.Env = []string{
		"PATH=" + binDir + ":/usr/bin:/bin",
		"HOME=" + filepath.Join(root, "home"),
		"VARVE_HOME=" + filepath.Join(root, "varve-home"),
		"TMPDIR=" + filepath.Join(root, "tmp"),
		"TZ=UTC",
		"LC_ALL=C.UTF-8",
		"NO_COLOR=1",
		"TERM=dumb",
	}
	sh.cmd.Stdin = stdinR
	sh.cmd.Stdout = &sh.own
	sh.cmd.Stderr = &sh.own
	sh.cmd.ExtraFiles = []*os.File{ctrlW}
	if err := sh.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stdinR.Close()
	ctrlW.Close()

	sh.stdin = bufio.NewWriter(stdinW)
	sh.control = bufio.NewReader(ctrlR)
	return sh
}

// run runs one command in the shell, its streams sent to files of their own
// and its exit code to the control descriptor 3.
func (sh *shell) run(t *testing.T, text string) result {
	sh.count++
	out := filepath.Join(sh.streams, fmt.Sprintf("out.%d", sh.count))
	errOut := filepath.Join(sh.streams, fmt.Sprintf("err.%d", sh.count))

	fmt.Fprintf(sh.stdin, "{ %s\n} >'%s' 2>'%s' </dev/null 3>&-; echo $? >&3\n", text, out, errOut)
	if err := sh.stdin.Flush(); err != nil {
		t.Fatalf("write to sh: %v", err)
	}

	sh.ctrlR.SetReadDeadline(time.Now().Add(commandTimeout))
	line, err := sh.control.ReadString('\n')
	if err != nil {
		t.Fatalf("%q did not end: %v\nsh said: %s", text, err, sh.own.String())
	}
	code, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("exit code of %q: %v", text, err)
	}

	stdout, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.ReadFile(errOut)
	if err != nil {
		t.Fatal(err)
	}
	return result{exit: code, stdout: string(stdout), stderr: string(stderr)}
}

// close ends the shell and fails the test if it wrote anything of its own.
func (sh *shell) close(t *testing.T) {
	sh.stdinW.Close()

	done := make(chan error, 1)
	go func() { done <- sh.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("sh: %v", err)
		}
	case <-time.After(commandTimeout):
		sh.cmd.Process.Kill()
		<-done
		t.Errorf("sh did not end")
	}
	sh.ctrlR.Close()

	if sh.own.Len() > 0 {
		t.Errorf("sh wrote outside a command: %s", sh.own.String())
	}
}

// volatilePattern finds, in a shown line, the parts that stand for something
// else: an elision, an ID, a UTC time and an age.
var volatilePattern = regexp.MustCompile(`…|\b[a-z]{2,3}_[0-9a-v]{20}\b|\b\d{4}-\d\d-\d\d \d\d:\d\d UTC\b|\b\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z\b|\b\d+[smhd] ago\b`)

var (
	idPattern   = regexp.MustCompile(`^([a-z]{2,3}_)[0-9a-v]{20}$`)
	spaceRun    = regexp.MustCompile(`[ \t]+`)
	agePattern  = regexp.MustCompile(`^\d+[smhd] ago$`)
	minutePart  = `\d{4}-\d\d-\d\d \d\d:\d\d UTC`
	instantPart = `\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z`
)

// bindings holds, for one page, the real value each shown ID or time stands
// for, in both directions.
type bindings struct {
	real  map[string]string
	shown map[string]string
}

func newBindings() *bindings {
	return &bindings{real: map[string]string{}, shown: map[string]string{}}
}

// compare returns a description of how the real lines differ from the shown
// ones, or "" when they match.
func (b *bindings) compare(shown, real []string, realRun bool) string {
	if realRun {
		shown, real = forms(shown), forms(real)
	}
	if b.matchGaps(shown, real) {
		return ""
	}
	return lineDiff(shown, real)
}

var finalAmount = regexp.MustCompile(`\s[<≥]?\$[0-9,]+$`)

// withStandInPrices expects the extra mark and note that the local endpoint
// adds to a public bucket's price table. The amounts must still match exactly.
func withStandInPrices(cmd command) command {
	if !slices.ContainsFunc(cmd.stdout, func(line string) bool { return strings.HasSuffix(line, " COST/MO") }) ||
		!slices.ContainsFunc(cmd.stdout, finalAmount.MatchString) {
		return cmd
	}
	cmd.stdout = slices.Clone(cmd.stdout)
	for i, line := range cmd.stdout {
		if finalAmount.MatchString(line) {
			cmd.stdout[i] += "*"
		}
	}
	note := "note: * estimated at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ"
	if strings.Contains(cmd.text, "--group-by") {
		note = "note: * includes amounts estimated using a fallback price list or an assumed tariff; actual prices may differ"
	}
	cmd.stderr = append(slices.Clone(cmd.stderr), note)
	return cmd
}

// matchGaps reports whether the real lines are the shown ones, a shown line
// that is only "…" standing for any number of real lines, and binds the
// shown IDs and times only when they are.
func (b *bindings) matchGaps(shown, real []string) bool {
	if len(shown) == 0 {
		return len(real) == 0
	}

	try := b.clone()
	if shown[0] == "…" {
		for skip := 0; skip <= len(real); skip++ {
			if try.matchGaps(shown[1:], real[skip:]) {
				*b = *try
				return true
			}
			try = b.clone()
		}
		return false
	}
	if len(real) == 0 || !try.match(shown[0], real[0]) || !try.matchGaps(shown[1:], real[1:]) {
		return false
	}
	*b = *try
	return true
}

// clone returns a copy of b that can bind values without changing b.
func (b *bindings) clone() *bindings {
	return &bindings{real: maps.Clone(b.real), shown: maps.Clone(b.shown)}
}

// match reports whether a real line is the shown line, and binds the shown
// line's IDs and times to the real values.
func (b *bindings) match(shown, real string) bool {
	shown = normalize(shown)
	real = normalize(real)

	var pattern strings.Builder
	var bound []string
	pattern.WriteString("^")
	last := 0

	for _, loc := range volatilePattern.FindAllStringIndex(shown, -1) {
		pattern.WriteString(regexp.QuoteMeta(shown[last:loc[0]]))
		part := shown[loc[0]:loc[1]]
		last = loc[1]

		switch {
		case part == "…":
			pattern.WriteString("(?:.+?)")
		case agePattern.MatchString(part):
			pattern.WriteString(`(?:\d+[smhd] ago)`)
		case idPattern.MatchString(part):
			prefix := idPattern.FindStringSubmatch(part)[1]
			pattern.WriteString("(" + regexp.QuoteMeta(prefix) + "[0-9a-v]{20})")
			bound = append(bound, part)
		case strings.HasSuffix(part, " UTC"):
			pattern.WriteString("(" + minutePart + ")")
			bound = append(bound, part)
		default:
			pattern.WriteString("(" + instantPart + ")")
			bound = append(bound, part)
		}
	}
	pattern.WriteString(regexp.QuoteMeta(shown[last:]))
	pattern.WriteString("$")

	m := regexp.MustCompile(pattern.String()).FindStringSubmatch(real)
	if m == nil {
		return false
	}

	for i, part := range bound {
		value := m[i+1]
		if want, ok := b.real[part]; ok && want != value {
			return false
		}
		if want, ok := b.shown[value]; ok && want != part && idPattern.MatchString(part) {
			return false
		}
		b.real[part] = value
		b.shown[value] = part
	}
	return true
}

// normalize makes every run of spaces one space and drops trailing space.
func normalize(line string) string {
	return strings.TrimRight(spaceRun.ReplaceAllString(line, " "), " ")
}

// lineDiff shows the shown and the real lines one above the other.
func lineDiff(shown, real []string) string {
	var out strings.Builder
	out.WriteString("shown on the page:\n")
	for _, line := range shown {
		out.WriteString("  | " + line + "\n")
	}
	out.WriteString("real output:\n")
	for _, line := range real {
		out.WriteString("  | " + line + "\n")
	}
	return out.String()
}
