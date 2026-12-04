// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestWriteAlignedUsesTerminalCells(t *testing.T) {
	rows := [][]string{
		{"NAME", "KIND", "SIZE"},
		{"報告", "file", "1 B"},
		{"plain", "file", "3 B"},
		{"a\u0301", "file", "2 B"},
	}
	var out bytes.Buffer
	if err := writeAligned(&out, rows); err != nil {
		t.Fatal(err)
	}

	want := "NAME   KIND  SIZE\n報告   file  1 B\nplain  file  3 B\na\u0301      file  2 B\n"
	if got := out.String(); got != want {
		t.Errorf("table = %q, want %q", got, want)
	}
}

func TestWriteListFormatsNumericColumns(t *testing.T) {
	columns := []column[[]string]{
		valueColumn("NAME", "name", func(row []string) any { return row[0] }),
		valueColumn("REFRESHED", "refreshed", func(row []string) any { return row[1] }),
		{
			header:   "FILES",
			tsvNames: []string{"file_count"},
			text:     func(row []string) string { return row[2] },
			tsv:      func(row []string) []string { return []string{row[3]} },
		},
		{
			header:   "SIZE",
			tsvNames: []string{"size_bytes"},
			show:     wideOnly,
			text:     func(row []string) string { return row[4] },
			tsv:      func(row []string) []string { return []string{row[5]} },
		},
	}
	rows := [][]string{
		{"報告", "never", "≥1204311", "1204311", "4.0 KiB", "4096"},
		{"notes", "3m ago", "—", tsvNull, "—", tsvNull},
	}
	for _, tc := range []struct {
		name    string
		format  outputFormat
		options listOptions
		want    string
	}{
		{"table", formatTable, listOptions{}, "NAME   REFRESHED       FILES\n報告   never      ≥1,204,311\nnotes  3m ago              —\n"},
		{"wide", formatWide, listOptions{}, "NAME   REFRESHED       FILES     SIZE\n報告   never      ≥1,204,311  4.0 KiB\nnotes  3m ago              —        —\n"},
		{"no header", formatTable, listOptions{noHeader: true}, "報告   never   ≥1,204,311\nnotes  3m ago           —\n"},
		{"tsv", formatTSV, listOptions{}, "name\trefreshed\tfile_count\tsize_bytes\n報告\tnever\t1204311\t4096\nnotes\t3m ago\t\\N\t\\N\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := writeList(&out, tc.format, tc.options, columns, rows); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); got != tc.want {
				t.Errorf("list = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWriteListEscapesHostileValues(t *testing.T) {
	columns := []column[string]{
		valueColumn("NAME", "name", func(value string) any { return value }),
	}
	for _, tc := range []struct {
		name   string
		format outputFormat
		value  string
		want   string
	}{
		{"TSV escape", formatTSV, "evil\x1b[31m", `evil\u{1B}[31m`},
		{"TSV short escapes", formatTSV, "\t\n\r\\", `\t\n\r\\`},
		{"TSV C1 control", formatTSV, "\u009b", `\u{9B}`},
		{"TSV format character", formatTSV, "zero\u200bwidth", "zero\u200bwidth"},
		{"table format character", formatTable, "zero\u200bwidth", `zero\u{200B}width`},
		{"table bidirectional control", formatTable, "\u202e", `\u{202E}`},
		{"table line separator", formatTable, "\u2028", `\u{2028}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			options := listOptions{noHeader: true}
			if err := writeList(&out, tc.format, options, columns, []string{tc.value}); err != nil {
				t.Fatal(err)
			}
			if got, want := out.String(), tc.want+"\n"; got != want {
				t.Errorf("list = %q, want %q", got, want)
			}
		})
	}
}

func TestWriteListWithNoRow(t *testing.T) {
	columns := []column[string]{
		valueColumn("SLUG", "slug", func(value string) any { return value }),
		valueColumn("ID", "id", func(value string) any { return value }),
	}
	for _, tc := range []struct {
		name    string
		format  outputFormat
		options listOptions
		want    string
	}{
		{"table", formatTable, listOptions{}, ""},
		{"wide", formatWide, listOptions{}, ""},
		{"tsv", formatTSV, listOptions{}, "slug\tid\n"},
		{"tsv no header", formatTSV, listOptions{noHeader: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := writeList(&out, tc.format, tc.options, columns, nil); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); got != tc.want {
				t.Errorf("list = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWriteJSONEscapesC1Controls(t *testing.T) {
	body := []byte(`{"name":"evil` + "\u009b" + `31m","note":"café\u001b"}`)
	var out bytes.Buffer
	if err := writeJSON(&out, body); err != nil {
		t.Fatal(err)
	}

	want := "{\n  \"name\": \"evil\\u009b31m\",\n  \"note\": \"café\\u001b\"\n}\n"
	if got := out.String(); got != want {
		t.Errorf("json = %q, want %q", got, want)
	}

	var decoded struct{ Name, Note string }
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Name != "evil\u009b31m" || decoded.Note != "café\u001b" {
		t.Errorf("decoded = %+v, want the strings sent", decoded)
	}
}
