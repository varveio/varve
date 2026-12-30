// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/pathcond"
)

func TestParseSort(t *testing.T) {
	cases := []struct {
		text string
		sort pathcond.PathQuerySortField
		key  string
	}{
		{text: "path", sort: pathcond.PathQuerySortPath},
		{text: "file_size", sort: pathcond.PathQuerySortSizeBytes},
		{text: "my-core.pipeline", sort: pathcond.PathQuerySortTag, key: "my-core.pipeline"},
		{text: `"size"`, sort: pathcond.PathQuerySortTag, key: "size"},
		{text: `"direct"`, sort: pathcond.PathQuerySortTag, key: "direct"},
		{text: `"size_bytes"`, sort: pathcond.PathQuerySortTag, key: "size_bytes"},
		{text: `"file-size"`, sort: pathcond.PathQuerySortTag, key: "file-size"},
		{text: `"ext"`, sort: pathcond.PathQuerySortTag, key: "ext"},
		{text: "@task.peak-rss-bytes", sort: pathcond.PathQuerySortAttribute, key: "task.peak-rss-bytes"},
		{text: "@size", sort: pathcond.PathQuerySortAttribute, key: "size"},
	}
	for _, test := range cases {
		sort, key, err := ParseSort(test.text)
		if err != nil || sort != test.sort || key != test.key {
			t.Errorf("ParseSort(%s) = %s %q, %v; want %s %q", test.text, sort, key, err, test.sort, test.key)
		}
	}

	for _, text := range []string{"", "Size", "nope!", "refresh", "direct", "direct:owner", "cost", "size_bytes", "observed_at", "file-size", "on-disk", "is", "has", "@", `""`, `"a`, "@@a", strings.Repeat("a", 129)} {
		var invalid *Error
		if sort, key, err := ParseSort(text); !errors.As(err, &invalid) || invalid.start != -1 {
			t.Errorf("ParseSort(%q) = %s %q, %v; want an *Error with no position", text, sort, key, err)
		}
	}
	// A file's field is no order of paths; its key is a tag's, quoted.
	if _, _, err := ParseSort("ext"); err == nil || err.Error() != `ext is a file's field; quote it, as "ext", to order by the tag` {
		t.Errorf("ParseSort(ext) = %v", err)
	}
}

// TestQuoteValueRoundTrips reads KEY:QuoteValue(s) for random text s:
// the term is always one value, s to the letter, and what else a tag's
// filter means by s.
func TestQuoteValueRoundTrips(t *testing.T) {
	alphabet := []rune(`ab ,*"\()-:.<>=@é😀` + "\t\n")
	random := rand.New(rand.NewPCG(1, 2))
	for range 5000 {
		runes := make([]rune, random.IntN(12))
		for index := range runes {
			runes[index] = alphabet[random.IntN(len(alphabet))]
		}
		text := string(runes)
		query, err := Parse("k:"+QuoteValue(text), time.Now())
		if err != nil {
			t.Fatalf("k:%s: %v", QuoteValue(text), err)
		}
		if got := query.Tags["k"]; !slices.Equal(got, pathcond.TagValuesMeant(text)) {
			t.Fatalf("k:%s reads as %q, want %q", QuoteValue(text), got, text)
		}
	}
}

func TestTagField(t *testing.T) {
	for key, want := range map[string]string{"env": "env", "size": `"size"`, "direct": `"direct"`, "cost": `"cost"`, "file_count": `"file_count"`, "team.owner": "team.owner"} {
		if got := TagField(key); got != want {
			t.Errorf("TagField(%s) = %s, want %s", key, got, want)
		}
	}
}

// TestAndKeepsATrailingEscapeAnError joins a query that cannot be split,
// as one ending in \ or in an open quote, so that it is still refused:
// it never swallows the term joined to it.
func TestAndKeepsATrailingEscapeAnError(t *testing.T) {
	for _, broken := range []string{`p/a\`, `a OR p/a\`, `note:"open`} {
		for _, joined := range []string{And(broken, "owner:x"), And("owner:x", broken)} {
			if _, err := Parse(joined, time.Now()); err == nil {
				t.Errorf("And of %q and owner:x = %q, which is read", broken, joined)
			}
		}
	}
}

func TestAndParenthesisesOr(t *testing.T) {
	cases := []struct{ query, term, want string }{
		{"", "a:b", "a:b"},
		{"a:b", "", "a:b"},
		{"a:b", "c:d", "a:b c:d"},
		{"a:b OR c:d", "e:f", "(a:b OR c:d) e:f"},
		{"e:f", "a:b OR c:d", "e:f (a:b OR c:d)"},
		{"(a:b OR c:d)", "e:f", "(a:b OR c:d) e:f"},
		{"-(a:b OR c:d) e:f", "g:h", "-(a:b OR c:d) e:f g:h"},
		{`"OR" x:y`, "e:f", `"OR" x:y e:f`},
	}
	for _, test := range cases {
		got := And(test.query, test.term)
		if got != test.want {
			t.Errorf("And(%q, %q) = %q, want %q", test.query, test.term, got, test.want)
		}
		if _, err := Parse(got, time.Now()); err != nil {
			t.Errorf("And(%q, %q) = %q does not parse: %v", test.query, test.term, got, err)
		}
	}
}

// TestResponseNamesPointToTheWord refuses each response's name for a
// figure, in a query and as a field, with the word to write instead.
func TestResponseNamesPointToTheWord(t *testing.T) {
	for name, word := range map[string]string{
		"shown_bytes": "size", "size_bytes": "file_size", "allocated_bytes": "on_disk", "file_count": "files",
		"last_modified_at": "modified", "registered_at": "registered", "observed_at": "refreshed",
	} {
		want := name + " is the response's name; in a query write " + word
		var invalid *Error
		if _, err := Parse(name+":>1", time.Now()); !errors.As(err, &invalid) || invalid.message != want {
			t.Errorf("%s:>1 = %v, want %q", name, err, want)
		}
		if _, _, err := ParseSort(name); !errors.As(err, &invalid) || invalid.message != want {
			t.Errorf("ParseSort(%s) = %v, want %q", name, err, want)
		}
		if _, err := Parse(`"`+name+`":x`, time.Now()); err != nil {
			t.Errorf(`"%s":x = %v, want a tag`, name, err)
		}
	}
}

// TestDashedWordsPointToTheWord refuses the CLI's old spellings of two
// fields, in a query and as a field, with the word to write instead; in
// quotes each is a tag.
func TestDashedWordsPointToTheWord(t *testing.T) {
	for name, word := range map[string]string{"file-size": "file_size", "on-disk": "on_disk"} {
		want := name + " is written " + word
		var invalid *Error
		if _, err := Parse(name+":>1", time.Now()); !errors.As(err, &invalid) || invalid.message != want {
			t.Errorf("%s:>1 = %v, want %q", name, err, want)
		}
		if _, _, err := ParseSort(name); !errors.As(err, &invalid) || invalid.message != want {
			t.Errorf("ParseSort(%s) = %v, want %q", name, err, want)
		}
		if got := TagField(name); got != `"`+name+`"` {
			t.Errorf("TagField(%s) = %s, want it quoted", name, got)
		}
	}
}

// TestSortWordNamesTheWordForAResponsesName gives the word a closed sort
// list takes for each response's name, the cost's included, and none for a
// word, a dashed spelling or a tag.
func TestSortWordNamesTheWordForAResponsesName(t *testing.T) {
	for name, want := range map[string]string{
		"shown_bytes": "size", "size_bytes": "file_size", "allocated_bytes": "on_disk", "file_count": "files",
		"last_modified_at": "modified", "registered_at": "registered", "observed_at": "refreshed", "monthly_usd": "cost",
		"size": "", "file-size": "", "owner": "",
	} {
		if got := SortWord(name); got != want {
			t.Errorf("SortWord(%s) = %q, want %q", name, got, want)
		}
	}
}
