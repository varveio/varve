// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The prototype's full pinned inventory is larger than the scoped repository fixtures.
func TestGenomesRoot(t *testing.T) {
	path := os.Getenv("VARVE_GENOMES_TSV")
	if path == "" {
		t.Skip("set VARVE_GENOMES_TSV to the prototype eval/all.tsv")
	}
	result, err := Compute(context.Background(), func(add func(string, int64) error) error {
		f, e := os.Open(path)
		if e != nil {
			return e
		}
		defer f.Close()
		lines := bufio.NewScanner(f)
		for lines.Scan() {
			raw, key, ok := strings.Cut(lines.Text(), "\t")
			if !ok {
				return fmt.Errorf("missing inventory key")
			}
			size, e := strconv.ParseInt(raw, 10, 64)
			if e != nil {
				return e
			}
			if e := add(key, size); e != nil {
				return e
			}
		}
		return lines.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total.Count != 477714 {
		t.Fatalf("unexpected root inventory: %d files", result.Total.Count)
	}

	var table bytes.Buffer
	options := TableOptions{FolderCommand: func(name string) string { return "varve summary g1k:" + name + "/" }}
	if err := WriteTable(&table, result, "g1k:", "fixture", options); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(table.String(), "\n")
	t.Log("\n" + table.String())
	for _, want := range []string{
		"  technical/ · 118663 files · 266.14 TB · 112.61 TB unexplained · rows explain 57.69% of its bytes. Summarize this folder alone to explore its patterns. varve summary g1k:technical/",
		"  phase1/ · 21748 files · 97.94 TB · 79.58 TB unexplained · rows explain 18.74% of its bytes. Summarize this folder alone to explore its patterns. varve summary g1k:phase1/",
		"  phase3/ · 280114 files · 259.07 TB · 59.33 TB unexplained · rows explain 77.10% of its bytes. Summarize this folder alone to explore its patterns. varve summary g1k:phase3/",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("missing recounted guidance %q", want)
		}
	}
}
