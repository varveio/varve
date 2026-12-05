package docs

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// Model pages: the pages that follow style.md and that a new page is
// matched to.
var modelPages = []string{
	"guide/getting-started.md",
	"guide/tag-a-path.md",
	"guide/list-a-storage.md",
	"concepts/inventories.md",
}

// A page kind of style.md with the most prose words a page of it may have.
type pageKind struct {
	name       string
	match      func(page string) bool
	limit      int
	entryLimit int
}

// pageKinds are tried in order; a page of no kind has no limit. The
// generated reference and the internals have none here: the reference's
// length is the contracts', and internals are for contributors.
var pageKinds = []pageKind{
	{"getting started", func(p string) bool { return p == "guide/getting-started.md" }, 1200, 0},
	{"known limits", func(p string) bool { return p == "guide/known-limits.md" }, 1200, 150},
	{"troubleshooting", func(p string) bool { return p == "guide/troubleshooting.md" }, 0, 150},
	{"how-to", func(p string) bool { return strings.HasPrefix(p, "guide/") && !isIndex(p) }, 1200, 0},
	{"concept", func(p string) bool { return strings.HasPrefix(p, "concepts/") && !isIndex(p) }, 1000, 0},
}

func isIndex(page string) bool { return strings.HasSuffix(page, "/README.md") }

var (
	htmlComment  = regexp.MustCompile(`(?s)<!--.*?-->`)
	fenceLine    = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	entryHeading = regexp.MustCompile(`^ {0,3}##(?:[ \t]+(.*)|$)`)
	listMarker   = regexp.MustCompile(`^(?:[-*+]|\d+[.)])(?:\s+|$)`)
)

// proseSection holds the prose under one second-level heading. The first
// section holds the introduction and has an empty heading.
type proseSection struct {
	heading string
	words   int
}

// proseWords counts the words of a page that style.md's limits count: not
// those of code blocks, tables, headings or comments, and not a list
// item's marker. A fence closes on a line of the same character at least
// as long as the one that opened it.
func proseWords(body string) int {
	words := 0
	for _, section := range proseSections(body) {
		words += section.words
	}
	return words
}

func proseSections(body string) []proseSection {
	body = htmlComment.ReplaceAllString(body, "")
	sections := []proseSection{{}}
	var fence string
	for _, line := range strings.Split(body, "\n") {
		if open := fenceLine.FindStringSubmatch(strings.TrimLeft(line, " ")); open != nil {
			switch {
			case fence == "":
				fence = open[1]
				continue
			case open[1][0] == fence[0] && len(open[1]) >= len(fence) && strings.TrimSpace(line) == open[1]:
				fence = ""
				continue
			}
		}
		if fence != "" {
			continue
		}
		if heading := entryHeading.FindStringSubmatch(line); heading != nil {
			sections = append(sections, proseSection{heading: strings.TrimSpace(heading[1])})
		}
		trimmed := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), ">"))
		if strings.HasPrefix(trimmed, "|") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		trimmed = listMarker.ReplaceAllString(trimmed, "")
		sections[len(sections)-1].words += len(strings.Fields(trimmed))
	}
	return sections
}

// TestProseWords pins what proseWords counts.
func TestProseWords(t *testing.T) {
	for _, c := range []struct {
		name, body string
		want       int
	}{
		{"prose", "One two three.\n\nFour five.\n", 5},
		{"heading and table", "# A title\n\n| a | b |\n|---|---|\n| c | d |\n\nOne two.\n", 2},
		{"fence", "One.\n\n```console\n$ varve du x\nmany words of output here\n```\n\nTwo.\n", 2},
		{"longer fence holds a shorter one", "````md\n```\nnot prose\n```\nstill not\n````\nOne.\n", 1},
		{"tilde fence is not closed by backticks", "~~~\ncode\n```\nmore code\n~~~\nOne.\n", 1},
		{"list markers", "- One two\n- Three\n1. Four five\n", 5},
		{"code in a list", "- One:\n\n  ```sh\n  varve ls\n  ```\n", 1},
		{"comment", "<!-- a marker for the test -->\nOne two.\n", 2},
	} {
		if got := proseWords(c.body); got != c.want {
			t.Errorf("%s: %d words, want %d", c.name, got, c.want)
		}
	}
}

func TestProseSections(t *testing.T) {
	body := "Intro.\n## First\n" + strings.Repeat("word ", 150) +
		"\n```text\n## Example heading\n```\n<!--\n## Hidden\n-->\n" +
		"### Detail\nOne.\n## Second\nTwo words.\n"
	want := []proseSection{{"", 1}, {"First", 151}, {"Second", 2}}
	if got := proseSections(body); !slices.Equal(got, want) {
		t.Errorf("sections = %v, want %v", got, want)
	}
}

// TestEntryPages checks that entries have prose and the linkable sections remain.
func TestEntryPages(t *testing.T) {
	for _, page := range []string{"guide/known-limits.md", "guide/troubleshooting.md"} {
		body, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		var headings []string
		for _, section := range proseSections(string(body))[1:] {
			headings = append(headings, section.heading)
			if section.words == 0 {
				t.Errorf("%s: empty entry %q", page, section.heading)
			}
		}
		if page == "guide/known-limits.md" {
			want := []string{"Other accounts can have write access to a record home", "A stored measurement can be incomplete", "Varve imports only Swath listings", "Windows arm64 lacks a native CI run", "Experimental commands"}
			for _, heading := range want {
				if !slices.Contains(headings, heading) {
					t.Errorf("%s: missing linkable section %q", page, heading)
				}
			}
		} else if len(headings) != 27 {
			t.Errorf("%s: %d entries, want 27", page, len(headings))
		}
	}
}

// TestPageLimits holds each manual page to the word limit of its kind
// (style.md, Page kinds).
func TestPageLimits(t *testing.T) {
	pages, err := publishedPages()
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(pages)

	seen := make(map[string]bool)
	for _, page := range pages {
		if strings.HasPrefix(page, "../") {
			continue // a published file outside docs/
		}
		var kind *pageKind
		for i := range pageKinds {
			if pageKinds[i].match(page) {
				kind = &pageKinds[i]
				break
			}
		}
		if kind == nil {
			continue
		}
		body, err := os.ReadFile(filepath.FromSlash(page))
		if err != nil {
			t.Fatal(err)
		}
		sections := proseSections(string(body))
		words := 0
		for i, section := range sections {
			words += section.words
			if kind.entryLimit > 0 && i > 0 {
				key := page + " / " + section.heading
				checkWordLimit(t, key, "entry", section.words, kind.entryLimit)
			}
		}
		if kind.limit > 0 {
			checkWordLimit(t, page, kind.name, words, kind.limit)
			seen[page] = true
		}
	}
	for _, page := range modelPages {
		if !seen[page] {
			t.Errorf("%s: a model page is a published page within its limit", page)
		}
	}
}

func checkWordLimit(t *testing.T, page, kind string, words, limit int) {
	t.Helper()
	if words > limit {
		t.Errorf("%s: %d prose words; %s limit is %d (style.md). Split it or cut it.", page, words, kind, limit)
	}
}
