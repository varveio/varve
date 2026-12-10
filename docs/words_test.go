// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package docs

import (
	"bufio"
	"bytes"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestGlossaryWords checks published prose and examples against the glossary.
// Inline code spans can name identifiers, including the words in the table.
func TestGlossaryWords(t *testing.T) {
	glossary, err := os.ReadFile("glossary.md")
	if err != nil {
		t.Fatal(err)
	}
	const header = "## Words Varve does not use\n\n| Word | Use instead |\n|---|---|\n"
	_, rows, ok := strings.Cut(strings.ReplaceAll(string(glossary), "\r\n", "\n"), header)
	if !ok {
		t.Fatal("glossary.md: missing vocabulary table")
	}
	rows, _, _ = strings.Cut(rows, "\n\n")
	type rule struct {
		word *regexp.Regexp
		use  string
	}
	var rules []rule
	for row := range strings.SplitSeq(strings.TrimSuffix(rows, "\n"), "\n") {
		cells := strings.Split(row, "|")
		if len(cells) != 4 || strings.TrimSpace(cells[1]) == "" || strings.TrimSpace(cells[2]) == "" {
			t.Fatalf("glossary.md: expected a word and its replacement in %q", row)
		}
		word := strings.Trim(strings.TrimSpace(cells[1]), "`")
		// A word in bold is a name in the UI, such as a tab's; only its bold spelling is checked,
		// so the ordinary word stays free.
		if name, ok := strings.CutPrefix(word, "**"); ok && strings.HasSuffix(name, "**") {
			rules = append(rules, rule{regexp.MustCompile(regexp.QuoteMeta(word)), strings.TrimSpace(cells[2])})
			continue
		}
		pattern := strings.Join(strings.Fields(regexp.QuoteMeta(word)), `\s+`)
		switch {
		case strings.HasSuffix(word, "y"):
			pattern = strings.TrimSuffix(pattern, "y") + "(?:y|ies)"
		case !strings.HasSuffix(word, "s"):
			pattern += "s?"
		}
		rules = append(rules, rule{regexp.MustCompile(`(?i)\b` + pattern + `\b`), strings.TrimSpace(cells[2])})
	}

	pages, err := publishedPages()
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range pages {
		body, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		maskMarkdownCode(body, false)
		for _, rule := range rules {
			for _, at := range rule.word.FindAllIndex(body, -1) {
				line := 1 + bytes.Count(body[:at[0]], []byte("\n"))
				t.Errorf("%s:%d: for %q use %s", page, line, body[at[0]:at[1]], rule.use)
			}
		}
	}
}

var (
	// lowercaseSwath is swath's name in lowercase as a word. Running text
	// writes the name capitalized, "Swath"; lowercase is the command, the Go
	// package, the module path or a URL.
	lowercaseSwath = regexp.MustCompile(`\bswath\b`)

	// swathInLiteral is swath's name in lowercase in a decoded Go string
	// literal, unless it is quoted or part of a path, a flag or a dotted
	// key, such as `json:"swath"`, "github.com/varveio/swath/reader",
	// "--from-swath" or "extensions.swath".
	swathInLiteral = regexp.MustCompile(`(?:^|[^\w./"-])swath(?:$|[^\w./"-])`)

	// swathInCode is swath's name in lowercase in a contract or a UI source
	// file, unless it is part of an identifier, a path, a flag, a file name
	// or a class name, such as swathRunSuffix, "./swath", "--from-swath" or
	// "swath-progress". The submatch is the name.
	swathInCode = regexp.MustCompile(`(?:^|[^\w./-])(swath)(?:$|[^\w./-])`)

	// swathCommand is the command: its usage line, its arguments in
	// capitals, and the command after varve in an example.
	swathCommand = regexp.MustCompile(`\bswath (?:\[|[A-Z]{2,})|varve swath\b`)

	// swathAlone is the name alone, quoted or as a YAML list item, such as
	// the hidden command of the CLI contract.
	swathAlone = regexp.MustCompile("\"swath\"|'swath'|`swath`|(?m:^[ \t]*-[ \t]+swath[ \t]*$)")

	// scriptComment is a comment of a TypeScript file: a block comment, and
	// a line comment after a space or at the start of a line, which leaves
	// out the "//" of a URL.
	scriptComment = regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:(?:^|[ \t])//.*$)`)

	fenceOpen       = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	blankLine       = regexp.MustCompile(`\n[ \t]*\n`)
	linkDestination = regexp.MustCompile(`\]\((?:<[^>\n]*>|[^)\s]*)|(?m)^ {0,3}\[[^\]]+\]:[ \t]*(?:<[^>\n]*>|\S+)`)
	addressLike     = regexp.MustCompile(`(?:https?://|github\.com/)[^\s)>]*`)
)

// swathLiterals lists the decoded Go string literals that hold swath's
// name in lowercase and are not Varve's message, each with the reason.
var swathLiterals = map[string]string{
	"another swath process owns this output directory": "swath's own error, matched in its report",
}

// TestSwathIsCapitalized fails on "swath" in lowercase in running text: a
// published page but the owner's README.md, NOTICE, the prose of the API
// contracts, the messages of the UI source outside tests and the messages
// of the Go source outside tests. On a page, NOTICE and a contract, a fenced
// code block, a code span, a link destination, a URL and the module path
// are not running text; in a contract and the UI source, neither is the
// name alone or inside an identifier, a path, a flag or a class name, nor
// the command, nor a UI comment. In the Go source, a decoded literal that is
// the name alone, or the name inside a path, a flag or a dotted key, is not
// a message, and neither is the command, nor a literal swathLiterals lists.
func TestSwathIsCapitalized(t *testing.T) {
	pages, err := publishedPages()
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range append(pages, "../NOTICE") {
		if page == "../README.md" {
			continue
		}
		reportSwath(t, page, lowercaseSwathLines)
	}

	contracts, err := filepath.Glob("../api/v1/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(contracts) == 0 {
		t.Fatal("no API contract under ../api/v1")
	}
	for _, contract := range contracts {
		reportSwath(t, contract, contractSwathLines)
	}

	err = filepath.WalkDir("../ui/src", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || strings.Contains(name, ".test.") {
			return err
		}
		if ext := filepath.Ext(name); ext == ".ts" || ext == ".tsx" {
			reportSwath(t, name, scriptSwathLines)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, root := range []string{"../cmd", "../internal"} {
		err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return err
			}
			source, err := os.ReadFile(name)
			if err != nil {
				return err
			}

			files := token.NewFileSet()
			var words scanner.Scanner
			words.Init(files.AddFile(name, -1, len(source)), source, nil, 0)
			for {
				at, kind, literal := words.Scan()
				if kind == token.EOF {
					return nil
				}
				if kind == token.STRING && swathMessage(literal) {
					t.Errorf("%s: write Swath capitalized in %s", files.Position(at), literal)
				}
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// reportSwath reads the file name and fails the test at each line that
// lines returns.
func reportSwath(t *testing.T, name string, lines func(string) []int) {
	t.Helper()
	body, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range lines(string(body)) {
		t.Errorf("%s:%d: write Swath capitalized in running text", name, line)
	}
}

// swathMessage reports whether a Go string literal, once decoded, is a
// message with swath's name in lowercase.
func swathMessage(literal string) bool {
	text, err := strconv.Unquote(literal)
	if err != nil {
		text = literal
	}
	if text == "swath" || swathLiterals[text] != "" {
		return false
	}
	return swathInLiteral.MatchString(swathCommand.ReplaceAllString(text, ""))
}

// TestSwathPinReadsGoLiterals checks which Go string literals swathMessage
// reads as a message.
func TestSwathPinReadsGoLiterals(t *testing.T) {
	for literal, want := range map[string]bool{
		`"swath inventory refused"`:         true,
		"`swath listing`":                   true,
		`"the listing swath wrote"`:         true,
		`"Swath inventory refused"`:         false,
		`"swath"`:                           false,
		"`json:\"swath\"`":                  false,
		`"github.com/varveio/swath/reader"`: false,
		`"--from-swath"`:                    false,
		`"extensions.swath"`:                false,
		`"swath [flags]"`:                   false,
		`"run varve swath list"`:            false,
		`"another swath process owns this output directory"`: false,
	} {
		if got := swathMessage(literal); got != want {
			t.Errorf("swathMessage(%s) = %v, want %v", literal, got, want)
		}
	}
}

// TestSwathPinReadsMarkdown checks what lowercaseSwathLines reads as running
// text, on one page with each kind of text it leaves out and two lines of
// prose with the name in lowercase, one of them the visible text of a link.
func TestSwathPinReadsMarkdown(t *testing.T) {
	page := strings.Join([]string{
		"Swath writes the listing; see [Swath](https://github.com/varveio/swath) and [notes](swath-notes.md).",
		"Run `swath",
		"list` from github.com/varveio/swath/command, or read the [guide](<one swath path>).",
		"",
		"```sh",
		"swath list s3://bucket",
		"```",
		"",
		"[home]: https://github.com/varveio/swath",
		"[local]: <one swath path>",
		"A listing made by swath is read.",
		"Read [the swath guide](<one swath path>).",
	}, "\n")

	got := lowercaseSwathLines(page)
	if !slices.Equal(got, []int{11, 12}) {
		t.Errorf("lowercase swath in running text found on lines %v, want [11 12]", got)
	}
}

// TestSwathPinReadsContracts checks what contractSwathLines reads as
// running text, on one contract with each kind of text it leaves out and
// one line of prose with the name in lowercase.
func TestSwathPinReadsContracts(t *testing.T) {
	contract := strings.Join([]string{
		"# Not in the help: `varve swath ARGS…`.",
		"hidden:",
		"  - swath",
		"renamed:",
		"  - ['swath ARGS…', 'hidden']",
		"  - ['refresh --from-swath DIR', 'gone']",
		"description: |",
		"  Swath, the lister, writes the dataset (see github.com/varveio/swath).",
		"  The listings swath writes are read.",
	}, "\n")

	got := contractSwathLines(contract)
	if !slices.Equal(got, []int{9}) {
		t.Errorf("lowercase swath in contract prose found on lines %v, want [9]", got)
	}
}

// TestSwathPinReadsScripts checks what scriptSwathLines reads as a message,
// on one UI source file with each kind of text it leaves out and two
// messages with the name in lowercase, rendered text and a string.
func TestSwathPinReadsScripts(t *testing.T) {
	source := strings.Join([]string{
		"/** ImportForm records an existing swath dataset. */",
		`import { swathRunSuffix } from "./swath";`,
		"// formatElapsed writes a duration as swath does.",
		`const kind = "swath"; // the swath kind`,
		`<p className="swath-progress">A Swath dataset in an <code>s3://</code> folder.</p>`,
		"<p>A swath dataset in a folder.</p>",
		`const title = "swath listing";`,
	}, "\n")

	got := scriptSwathLines(source)
	if !slices.Equal(got, []int{6, 7}) {
		t.Errorf("lowercase swath in UI messages found on lines %v, want [6 7]", got)
	}
}

// lowercaseSwathLines returns the line numbers, from 1, of each lowercase
// "swath" in the running text of a Markdown page.
func lowercaseSwathLines(body string) []int {
	return matchLines([]byte(proseText(body)), lowercaseSwath)
}

// contractSwathLines returns the line numbers, from 1, of each lowercase
// "swath" in the prose of a YAML contract, whose descriptions are Markdown.
func contractSwathLines(body string) []int {
	text := []byte(proseText(body))
	maskMatches(text, swathCommand, swathAlone)
	return matchLines(text, swathInCode)
}

// scriptSwathLines returns the line numbers, from 1, of each lowercase
// "swath" in the messages of a TypeScript file: its rendered text and its
// strings, its comments left out.
func scriptSwathLines(body string) []int {
	text := []byte(body)
	maskMatches(text, scriptComment, swathCommand, swathAlone)
	return matchLines(text, swathInCode)
}

// maskMatches masks each match of each pattern in text, in turn.
func maskMatches(text []byte, patterns ...*regexp.Regexp) {
	for _, pattern := range patterns {
		for _, at := range pattern.FindAllIndex(text, -1) {
			mask(text[at[0]:at[1]])
		}
	}
}

// matchLines returns the line number, from 1, of each match of pattern in
// text, at its first submatch when it has one.
func matchLines(text []byte, pattern *regexp.Regexp) []int {
	var lines []int
	for _, at := range pattern.FindAllSubmatchIndex(text, -1) {
		start := at[len(at)-2]
		lines = append(lines, 1+bytes.Count(text[:start], []byte("\n")))
	}
	return lines
}

// proseText returns body with what is not running text made into
// underscores, a word character, keeping each line break so that line
// numbers and word boundaries hold: fenced code blocks, code spans, also
// those that run over a line break, link destinations, URLs and module
// paths.
func proseText(body string) string {
	text := []byte(body)
	maskMarkdownCode(text, true)
	maskMatches(text, linkDestination, addressLike)
	return string(text)
}

// maskMarkdownCode masks inline code spans and optionally fenced blocks.
func maskMarkdownCode(text []byte, maskBlocks bool) {
	var fence string
	start := 0
	for offset := 0; offset < len(text); {
		end := offset + bytes.IndexByte(text[offset:], '\n') + 1
		if end == offset {
			end = len(text)
		}
		line := strings.TrimRight(string(text[offset:end]), "\r\n")

		switch {
		case fence == "":
			if open := fenceOpen.FindStringSubmatch(line); open != nil {
				maskCodeSpans(text[start:offset])
				fence = open[1]
				start = offset
			}
		case strings.HasPrefix(strings.TrimLeft(line, " "), fence) && strings.Trim(line, " \t"+fence[:1]) == "":
			if maskBlocks {
				mask(text[start:end])
			}
			start = end
			fence = ""
		}
		offset = end
	}
	if fence == "" {
		maskCodeSpans(text[start:])
	} else if maskBlocks {
		mask(text[start:])
	}
}

// maskCodeSpans masks each code span of text: a run of backticks up to the
// next run of the same length within the same paragraph. A run with no such
// closer is text, as Markdown reads it.
func maskCodeSpans(text []byte) {
	for i := 0; i < len(text); {
		if text[i] != '`' {
			i++
			continue
		}
		open := backtickRun(text, i)
		closer := -1
		for j := i + open; j < len(text); {
			if text[j] != '`' {
				j++
				continue
			}
			run := backtickRun(text, j)
			if run == open {
				closer = j
				break
			}
			j += run
		}

		if closer < 0 || blankLine.Match(text[i:closer]) {
			i += open
			continue
		}
		mask(text[i : closer+open])
		i = closer + open
	}
}

// backtickRun returns the number of backticks in the run at text[at].
func backtickRun(text []byte, at int) int {
	n := 0
	for at+n < len(text) && text[at+n] == '`' {
		n++
	}
	return n
}

// mask makes each byte of text but a line break an underscore.
func mask(text []byte) {
	for i, b := range text {
		if b != '\n' {
			text[i] = '_'
		}
	}
}

// publishedPages lists the Markdown pages of docs/published.txt relative to
// docs/, once each: each listed file, and each file under a listed
// directory.
func publishedPages() ([]string, error) {
	list, err := os.Open("published.txt")
	if err != nil {
		return nil, err
	}
	defer list.Close()

	var pages []string
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(list)
	for scanner.Scan() {
		listed := filepath.Join("..", filepath.FromSlash(scanner.Text()))
		err := filepath.WalkDir(listed, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			page := strings.TrimPrefix(filepath.ToSlash(name), "../docs/")
			if !entry.IsDir() && strings.EqualFold(filepath.Ext(name), ".md") && !seen[page] {
				seen[page] = true
				pages = append(pages, page)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return pages, scanner.Err()
}
