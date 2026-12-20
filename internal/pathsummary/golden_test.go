// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The pinned TSV inventories contain size and key, separated by the first tab.
func TestPinnedTables(t *testing.T) {
	replayed := map[string]bool{}
	run := func(name string, replay func(*testing.T)) {
		replayed[name+".txt"] = true
		t.Run(name, replay)
	}

	for _, name := range []string{"1000G_2504_high_coverage", "data", "release", "bids", "cmip6"} {
		run(name, func(t *testing.T) {
			checkTable(t, name, tsvScan(name), TableOptions{})
		})
	}
	// At 80 columns, as the summary note's mocks of these two are.
	for _, name := range []string{"1000G_2504_high_coverage", "release"} {
		options := TableOptions{Width: 80, FolderCommand: func(folder string) string { return "varve summary " + name + ":" + folder + "/" }}
		run(name+".80", func(t *testing.T) {
			checkTable(t, name+".80", tsvScan(name), options)
		})
	}

	// Large inventories use the prototype's recounted answer as renderer input.
	for _, name := range []string{"all", "phase3", "pilot_data", "technical", "ml"} {
		run(name, func(t *testing.T) {
			f, err := os.Open(filepath.Join("testdata", "inputs", name+".json.gz"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			z, err := gzip.NewReader(f)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			var summary Summary
			if err := json.NewDecoder(z).Decode(&summary); err != nil {
				t.Fatal(err)
			}
			summary.Matched = Measure{Count: summary.Total.Count - summary.Outside.Measure.Count, Size: summary.Total.Size - summary.Outside.Measure.Size}
			numberGroups(summary.Top) // The prototype answer predates numbered groups.
			checkRenderedTable(t, name, summary, TableOptions{Filesystem: name == "ml"})
		})
	}

	run("reserve", func(t *testing.T) {
		checkTable(t, "reserve", func(add func(string, int64) error) error {
			for i := range 66000 {
				if err := add(fmt.Sprintf("part-%06d.csv", i), 1); err != nil {
					return err
				}
			}
			// Both hashes start with ffff, beyond this inventory's uniform sample.
			for _, name := range []string{"heavy-00023753.bin", "heavy-00106842.bin"} {
				if err := add(name, 999999); err != nil {
					return err
				}
			}
			return nil
		}, TableOptions{})
	})
	run("suffix", func(t *testing.T) {
		var rows []Example
		for _, ext := range []string{"bam", "csv", "tsv", "txt", "json"} {
			for n := 10; n < 14; n++ {
				rows = append(rows, Example{Key: fmt.Sprintf("part-%02d.%s", n, ext), Size: 1})
			}
		}
		checkTable(t, "suffix", fromRows(rows), TableOptions{})
	})

	tables, err := filepath.Glob("testdata/tables/*.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if !replayed[filepath.Base(table)] {
			t.Errorf("no replay for %s", table)
		}
	}
}

// tsvScan reads the pinned inventory name: size and key on each line,
// separated by the first tab.
func tsvScan(name string) Scan {
	return func(add func(string, int64) error) error {
		f, err := os.Open(filepath.Join("testdata", "inputs", name+".tsv.gz"))
		if err != nil {
			return err
		}
		defer f.Close()
		z, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer z.Close()
		lines := bufio.NewScanner(z)
		for lines.Scan() {
			raw, key, ok := strings.Cut(lines.Text(), "\t")
			if !ok {
				return fmt.Errorf("missing key")
			}
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return err
			}
			if err := add(key, n); err != nil {
				return err
			}
		}
		return lines.Err()
	}
}

func checkTable(t *testing.T, name string, scan Scan, options TableOptions) {
	t.Helper()
	summary, err := Compute(context.Background(), scan)
	if err != nil {
		t.Fatal(err)
	}
	checkRenderedTable(t, name, summary, options)
}

func checkRenderedTable(t *testing.T, name string, summary Summary, options TableOptions) {
	t.Helper()
	bare := regexp.MustCompile(`^\{[^{} ·]+\.\.[^{} ·]+\}$`)
	for _, row := range summary.Top {
		for _, field := range row.Fields {
			st := field.Statistics
			if st == nil {
				t.Fatalf("%s lacks field statistics", row.Template)
			}
			if st.Distinct > 0 && st.Distinct <= 4 || (field.Type == "COUNTER" || field.Type == "YEAR") && st.Range != "complete" {
				field.SameAsField = 0
				position := Row{Template: "{1}", Fields: []Evidence{field}}
				if title := position.Display(); bare.MatchString(title) {
					t.Fatalf("%s field %d printed %s", row.Template, field.Position, title)
				}
			}
		}
	}
	var got bytes.Buffer
	label, _, _ := strings.Cut(name, ".")
	if err := WriteTable(&got, summary, label, "fixture", options); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "tables", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		if os.Getenv("VARVE_UPDATE_TABLES") != "" {
			if err := os.WriteFile(filepath.Join("testdata", "tables", name+".txt"), got.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
		t.Errorf("table changed:\n%s", got.String())
	}
}

// numberGroups gives each row the number of its group in TableGroups, from 1.
func numberGroups(rows []Row) {
	for g, members := range TableGroups(rows) {
		for _, i := range members {
			rows[i].Group = g + 1
		}
	}
}
