// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// writeReport computes the summary of keys and renders it as the CLI does.
func writeReport(t *testing.T, keys []Example, options TableOptions) (Summary, []string) {
	t.Helper()
	r, err := Compute(context.Background(), fromRows(keys))
	if err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if err := WriteTable(&out, r, "archive:runs", "fixture", options); err != nil {
		t.Fatal(err)
	}
	return r, strings.Split(out.String(), "\n")
}

func TestEmptyFirstComponentGetsGuidance(t *testing.T) {
	options := TableOptions{FolderCommand: func(name string) string { return "varve summary archive:runs" + name + "/" }}
	r, lines := writeReport(t, []Example{{Key: "/README", Size: 100}, {Key: "/notes.txt", Size: 50}}, options)

	if len(r.UncoveredBranches) != 1 || r.UncoveredBranches[0].Name != "" || r.UncoveredBranches[0].UnexplainedBytes != 150 {
		t.Fatalf("uncovered branches = %+v", r.UncoveredBranches)
	}
	for _, want := range []string{"          2       150 B  /", "  Next: varve summary archive:runs/"} {
		if !slices.Contains(lines, want) {
			t.Fatalf("missing %q in:\n%s", want, strings.Join(lines, "\n"))
		}
	}
}

func TestFolderMarkerCountsInItsFolder(t *testing.T) {
	r, lines := writeReport(t, []Example{{Key: "foo/README", Size: 100}, {Key: "foo/", Size: 0}}, TableOptions{})

	if len(r.Folders) != 1 || r.Folders[0].Name != "foo" || r.Folders[0].Measure.Count != 2 {
		t.Fatalf("immediate folders = %+v", r.Folders)
	}
	if len(r.UncoveredBranches) != 1 || r.UncoveredBranches[0].Total != r.Folders[0].Measure {
		t.Fatalf("guidance %+v disagrees with folder %+v", r.UncoveredBranches, r.Folders[0].Measure)
	}
	for _, want := range []string{"          2       100 B  foo/"} {
		if !slices.Contains(lines, want) {
			t.Fatalf("missing %q in:\n%s", want, strings.Join(lines, "\n"))
		}
	}
	if slices.ContainsFunc(r.Outside.Sample, func(x Example) bool { return x.Key == "foo/" }) {
		t.Fatalf("folder marker among outside examples: %+v", r.Outside.Sample)
	}
}

// A truncated listing bounds every count and size it adds up: in a line
// with at least before it, in a cell with ≥.
func TestTruncatedReportPrintsBounds(t *testing.T) {
	_, lines := writeReport(t, []Example{{Key: "README", Size: 100}, {Key: "logs/a.txt", Size: 5}, {Key: "logs/b.txt", Size: 7}}, TableOptions{Truncated: true})

	for _, want := range []string{
		"archive:runs  at least 3 files · at least 112 B · inventory of fixture",
		"         ≥2       ≥12 B  logs/",
		"  at least 1 file directly in this folder · at least 100 B",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("missing %q in:\n%s", want, strings.Join(lines, "\n"))
		}
	}
}

func TestUnreadFolderPreservesDirectFileFigures(t *testing.T) {
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "data"), []byte("123456"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "hidden"), []byte("1234567"), 0o600); err != nil {
		t.Fatal(err)
	}
	testtemp.Unreadable(t, locked)

	var keys []Example
	var unread int
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrPermission) && path == locked {
			unread++
			return nil
		}
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		key, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		keys = append(keys, Example{Key: filepath.ToSlash(key), Size: info.Size()})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if unread != 1 {
		t.Fatalf("unread entries = %d, want 1", unread)
	}

	_, lines := writeReport(t, keys, TableOptions{Filesystem: true, Incomplete: true})
	if want := "  1 file directly in this folder · 6 B"; !slices.Contains(lines, want) {
		t.Errorf("missing %q in:\n%s", want, strings.Join(lines, "\n"))
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "  All ") && strings.Contains(line, "directly in this folder") {
			t.Errorf("unexpected direct-file claim %q", line)
		}
	}
}

func TestCompleteReportClaimsOneDirectFile(t *testing.T) {
	_, lines := writeReport(t, []Example{{Key: "data", Size: 6}}, TableOptions{Filesystem: true})

	if want := "  All 1 file is directly in this folder, in no folder under it."; !slices.Contains(lines, want) {
		t.Errorf("missing %q in:\n%s", want, strings.Join(lines, "\n"))
	}
}

// TestSourceLineFirst prints the source line a terminal is given first,
// and the header without the clause that says the same.
func TestSourceLineFirst(t *testing.T) {
	_, lines := writeReport(t, []Example{{Key: "data", Size: 6}}, TableOptions{Source: "Inventory as of fixture"})
	if len(lines) < 2 || lines[0] != "Inventory as of fixture" || lines[1] != "archive:runs  1 file · 6 B" {
		t.Errorf("report begins %q, want the source line, then the header without its clause", lines)
	}
}
