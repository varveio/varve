// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathsource

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
)

// answers is what ask learns from one lister: the keys and kinds it pages,
// walks and looks up. Sizes and times are left out,
// since a live tree and an inventory listed from another copy of it differ
// there.
type answers struct {
	Pages   map[string][]string
	DirSelf string
	Lookups map[string]string
	Walk    []string
	Unread  int64
}

// ask is one varve-side function asking a lister every question it
// answers, as browse and refresh do.
func ask(ctx context.Context, lister Lister) (answers, error) {
	result := answers{Pages: map[string][]string{}, Lookups: map[string]string{}}

	for _, prefix := range []string{"", "dir/"} {
		request := listing.PageRequest{Prefix: []byte(prefix), Limit: 3}
		for {
			page, err := lister.Page(ctx, request)
			if err != nil {
				return answers{}, fmt.Errorf("page %q: %w", prefix, err)
			}
			for _, entry := range page.Entries {
				result.Pages[prefix] = append(result.Pages[prefix], describe(entry))
			}
			if prefix != "" && page.Self != nil {
				result.DirSelf = describe(*page.Self)
			}
			if page.Next == "" {
				break
			}
			request.Token = page.Next
		}
	}

	for _, key := range []string{"dir", "a.txt", "missing", "link/x"} {
		found, err := lister.Lookup(ctx, []byte(key))
		if err != nil {
			return answers{}, fmt.Errorf("lookup %q: %w", key, err)
		}
		result.Lookups[key] = lookupAnswer(found)
	}

	summary, err := lister.Walk(ctx, listing.WalkRequest{}, func(batch listing.WalkBatch) error {
		for _, entry := range batch.Entries {
			result.Walk = append(result.Walk, describe(entry))
		}
		return nil
	})
	if err != nil {
		return answers{}, fmt.Errorf("walk: %w", err)
	}
	sort.Strings(result.Walk)
	result.Unread = summary.Unread

	return result, nil
}

func lookupAnswer(found listing.LookupResult) string {
	switch {
	case found.State == listing.LookupPresent:
		return "present " + describe(*found.Entry)
	case found.State == listing.LookupAbsent:
		return "absent"
	case errors.Is(found.Reason, listing.ErrNotDirectory):
		return "unknown: not a directory"
	default:
		return fmt.Sprintf("unknown: %v", found.Reason)
	}
}

// expectedAnswers is what ask learns from the tree that
// internal/swathtest/testdata/gen.sh lists into local-entries.
var expectedAnswers = answers{
	Pages: map[string][]string{
		"": {
			`file "a.txt"`,
			`dir "bad\xfedir/"`,
			`file "bad\xffname.txt"`,
			`dir "dir/"`,
			`dir "empty/"`,
			`other "fifo"`,
			`symlink "link"`,
			`file "z.txt"`,
		},
		"dir/": {
			`file "dir/b.txt"`,
			`dir "dir/nested/"`,
		},
	},
	DirSelf: `dir "dir/"`,
	Lookups: map[string]string{
		"dir":     `present dir "dir/"`,
		"a.txt":   `present file "a.txt"`,
		"missing": "absent",
		"link/x":  "unknown: not a directory",
	},
	Walk: []string{
		`dir "bad\xfedir/"`,
		`dir "dir/"`,
		`dir "dir/nested/"`,
		`dir "empty/"`,
		`file "a.txt"`,
		`file "bad\xfedir/inner.txt"`,
		`file "bad\xffname.txt"`,
		`file "dir/b.txt"`,
		`file "dir/nested/c.bin"`,
		`file "z.txt"`,
		`other "fifo"`,
		`symlink "link"`,
	},
}

// TestOneFunctionAsksLiveAndInventory asks the same questions of a live
// local tree and of the committed inventory swath listed from the same
// tree, through Open, and expects the same answers from both. Where the
// live tree cannot hold names that are not UTF-8, it expects the live
// answers without them and still the inventory's in full.
func TestOneFunctionAsksLiveAndInventory(t *testing.T) {
	ctx := context.Background()

	tree, allNames := fixtureTree(t)
	wantLive := expectedAnswers
	if !allNames {
		wantLive = utf8Only(expectedAnswers)
	}
	root, err := os.OpenFile(tree, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	live, err := Open(ctx, Request{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	dataset, err := reader.OpenDir(ctx, filepath.Join("..", "swathtest", "testdata", "local-entries"), seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer dataset.Close()
	if err := dataset.CheckSchema(ctx); err != nil {
		t.Fatal(err)
	}

	inventory, err := OpenInventory(dataset)
	if err != nil {
		t.Fatal(err)
	}
	defer inventory.Close()

	for name, check := range map[string]struct {
		lister Lister
		want   answers
	}{
		"live":      {live, wantLive},
		"inventory": {inventory, expectedAnswers},
	} {
		got, err := ask(ctx, check.lister)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(got, check.want) {
			t.Errorf("%s answers:\n got %#v\nwant %#v", name, got, check.want)
		}
	}
}

// fixtureTree builds, in a temporary directory, the local tree that
// internal/swathtest/testdata/gen.sh lists into local-entries. On a volume that
// refuses names that are not UTF-8, as APFS does, it leaves those entries
// out and reports false.
func fixtureTree(t *testing.T) (string, bool) {
	t.Helper()
	tree := t.TempDir()

	allNames := true
	if err := os.Mkdir(filepath.Join(tree, "bad\xfedir"), 0o755); errors.Is(err, syscall.EILSEQ) {
		t.Logf("this filesystem refuses a name that is not UTF-8 (%v); the live tree leaves those entries out", err)
		allNames = false
	} else if err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{"dir/nested", "empty"} {
		if err := os.MkdirAll(filepath.Join(tree, directory), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"a.txt":                "hello",
		"dir/b.txt":            "0123456789",
		"dir/nested/c.bin":     string(make([]byte, 100)),
		"bad\xffname.txt":      "abc",
		"bad\xfedir/inner.txt": "xy",
		"z.txt":                "123456789",
	}
	for name, content := range files {
		if !allNames && !utf8.ValidString(name) {
			continue
		}
		if err := os.WriteFile(filepath.Join(tree, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("dir/b.txt", filepath.Join(tree, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(tree, "fifo"), 0o644); err != nil {
		t.Fatal(err)
	}

	return tree, allNames
}

// utf8Only returns want without the entries whose key is not UTF-8, which
// describe quotes with a \x escape.
func utf8Only(want answers) answers {
	keep := func(entries []string) []string {
		var kept []string
		for _, entry := range entries {
			if !strings.Contains(entry, `\x`) {
				kept = append(kept, entry)
			}
		}
		return kept
	}

	result := want
	result.Pages = map[string][]string{}
	for prefix, entries := range want.Pages {
		result.Pages[prefix] = keep(entries)
	}
	result.Walk = keep(want.Walk)

	return result
}
