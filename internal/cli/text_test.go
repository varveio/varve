// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestPrintable(t *testing.T) {
	for text, want := range map[string]string{
		"two\nlines\tand\r":  `two\u{A}lines\u{9}and\u{D}`,
		`C:\runs`:            `C:\runs`,
		"bell\a\x1b[31m":     `bell\u{7}\u{1B}[31m`,
		"c1\u0085 sep\u2028": `c1\u{85} sep\u{2028}`,
	} {
		if got := printable(text); got != want {
			t.Errorf("printable(%q) = %s, want %s", text, got, want)
		}
	}
}

// TestPrintableTarget checks how a TARGET prints
// (api/v1/spec/cli/output-names.md#hostile-names, *Hostile names*): its
// slug as printable writes it, and in its path a space that begins or ends
// a component as \u{20}, every other space as it is.
func TestPrintableTarget(t *testing.T) {
	for target, want := range map[string]string{
		"lab:x ":          `lab:x\u{20}`,
		"lab: x":          `lab:\u{20}x`,
		"lab: my runs/x ": `lab:\u{20}my runs/x\u{20}`,
		"lab:x /y ":       `lab:x\u{20}/y\u{20}`,
		"lab:my runs/x":   "lab:my runs/x",
		"lab:  ":          `lab:\u{20}\u{20}`,
		"lab: ":           `lab:\u{20}`,
		"lab:x\t ":        `lab:x\u{9}\u{20}`,
		"lab:a/why?\tnot": `lab:a/why?\u{9}not`,
		"/srv/x /y":       `/srv/x\u{20}/y`,
		"s3://bucket/x ":  `s3://bucket/x\u{20}`,
		"mix /":           `mix\u{20}/`,
	} {
		if got := printableTarget(target); got != want {
			t.Errorf("printableTarget(%q) = %s, want %s", target, got, want)
		}
	}
}

func TestWriteFieldsEscapesEachLine(t *testing.T) {
	var written strings.Builder
	if err := writeFields(&written, []field{{"Label", "red\x1b[31m\nbell\a"}}); err != nil {
		t.Fatal(err)
	}

	want := "Label:  red\\u{1B}[31m\n        bell\\u{7}\n"
	if got := written.String(); got != want {
		t.Errorf("writeFields = %q, want %q", got, want)
	}
}

func TestFormatBytes(t *testing.T) {
	for _, tc := range []struct {
		size int64
		want string
	}{
		{55845312266240, "50.8 TiB"},
		{(1 << 20) - 51, "1.0 MiB"},
		{1152, "1.1 KiB"},
	} {
		if got := formatBytes(tc.size); got != tc.want {
			t.Errorf("formatBytes(%d) = %q, want %q", tc.size, got, tc.want)
		}
	}
}

// TestFormToTypeOfAnEndSpace checks the form to type of a TARGET in which a
// space begins or ends a component (api/v1/spec/cli/output-names.md#the-form-to-type, *The form to
// type*): single quotes with the space as it is, or $'…' with the space as
// it is when another character is replaced; a space inside a component
// gives no form.
func TestFormToTypeOfAnEndSpace(t *testing.T) {
	cases := []struct {
		name   string
		target string
		want   string
	}{
		{"space ending a key", "archive:runs/x ", "'archive:runs/x '"},
		{"space beginning a key", "archive: x", "'archive: x'"},
		{"space beginning a later component", "archive:runs/ x", "'archive:runs/ x'"},
		{"two spaces and a quote", "archive:it's  ", `'archive:it'\''s  '`},
		{"space inside a component", "archive:my runs/x", ""},
		{"space beside another replacement", "archive:x\x1b ", `$'archive:x\033 '`},
	}

	bash, err := exec.LookPath("bash")
	if err != nil || runtime.GOOS == "windows" {
		bash = ""
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := formToType(c.target)
			if got != c.want {
				t.Fatalf("formToType(%q) = %q, want %q", c.target, got, c.want)
			}
			if got == "" || bash == "" {
				return
			}

			out, err := exec.Command(bash, "-c", "printf %s "+got).Output()
			if err != nil {
				t.Fatalf("bash -c 'printf %%s %s': %v", got, err)
			}
			if string(out) != c.target {
				t.Fatalf("bash reads %q back as %q, want %q", got, out, c.target)
			}
		})
	}
}

// TestOutputsEscapeAnEndSpace checks that each output that prints a TARGET
// or a path prints it as printableTarget does, a space that ends a
// component as \u{20} (api/v1/spec/cli/output-names.md#hostile-names,
// *Hostile names*), and that a table counts such a path as one that cannot
// be typed as printed and gives its form to type in wide output. JSON
// keeps the path as it is.
func TestOutputsEscapeAnEndSpace(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	const (
		id    = "fs_d6jc2s8fctc5g3p2m7g0"
		lab   = `{"id": "` + id + `", "slug": "lab", "kind": "filesystem", "inventory_id": "` + standInInventoryID + `", "filesystem": {"path": "/srv/lab", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
		labID = "GET /api/v1/storage/" + id
		// archive is a Bucket with an inventory in use, whose cost show reads.
		bucket  = "bk_d6jc2u0fctc5g3p2m7hg"
		archive = `{"id": "` + bucket + `", "slug": "archive", "kind": "bucket", "reader": "server", "inventory_id": "` + standInInventoryID + `"}`
		at      = "2026-11-24T03:10:00.000000000Z"
	)
	usage := func(path string) string {
		return `{"storage_id": "` + id + `", "path": "` + path + `", "kind": "directory", "inventory_id": "` + standInInventoryID + `", "observed_at": "` + at + `", "coverage": "full",
			"subtree": {"file_count": 1, "size_bytes": 1, "allocated_bytes": 8192}, "children": [], "classes": [], "registered": []}`
	}
	entries := `{"path": "", "items": [
		{"path": "x", "display_name": "x", "kind": "file", "entry": {"size_bytes": 1, "allocated_bytes": 4096, "last_modified_at": null}},
		{"path": "x ", "display_name": "x ", "kind": "file", "entry": {"size_bytes": 2, "allocated_bytes": 4096, "last_modified_at": null}}],
		"listing": {"source": "live", "coverage": "full", "observed_at": "` + at + `"}, "total": 2, "next_cursor": null, "warnings": []}`

	cases := []struct {
		name   string
		routes map[string][]standInAnswer
		// local runs the command as it runs with no endpoint.
		local bool
		args  []string
		want  commandRun
	}{
		{name: "ls --live", routes: map[string][]standInAnswer{labID + "/entries": {ok(entries)}},
			args: []string{"ls", "lab:", "--live"},
			want: commandRun{stdout: "Listed live at 03:10 UTC · one level\n" +
				"NAME     KIND  FILES  ON DISK  MODIFIED  REGISTERED\n" +
				"x        file      1  4.0 KiB  —         \n" +
				`x\u{20}  file      1  4.0 KiB  —         ` + "\n", stderr: "note: 1 path cannot be typed as printed; -o wide has the form to type\n"}},
		{name: "ls --live -o wide", routes: map[string][]standInAnswer{labID + "/entries": {ok(entries)}},
			args: []string{"ls", "lab:", "--live", "-o", "wide"},
			want: commandRun{stdout: "Listed live at 03:10 UTC · one level\n" +
				"NAME     KIND  FILES  ON DISK  MODIFIED  REGISTERED  SIZE  ISSUE  TYPE AS\n" +
				"x        file      1  4.0 KiB  —                      1 B  —      \n" +
				`x\u{20}  file      1  4.0 KiB  —                      2 B  —      'lab:x '` + "\n"}},
		{name: "du", routes: map[string][]standInAnswer{labID + "/usage": {ok(usage("x "))}},
			args: []string{"du", "lab:x "},
			want: commandRun{stdout: "Inventory as of 2026-11-24 03:10 UTC · @AGE@\n" +
				"PATH         FILES  ON DISK\n" +
				`lab:x\u{20}      1  8.0 KiB` + "\n", stderr: "note: 1 path cannot be typed as printed; -o wide has the form to type\n"}},
		{name: "du -o wide", routes: map[string][]standInAnswer{labID + "/usage": {ok(usage("x "))}},
			args: []string{"du", "lab:x ", "-o", "wide"},
			want: commandRun{stdout: "Inventory as of 2026-11-24 03:10 UTC · @AGE@\n" +
				"PATH         FILES  ON DISK  SIZE  COVERAGE  UNPRICED  TYPE AS\n" +
				`lab:x\u{20}      1  8.0 KiB   1 B  full                'lab:x '` + "\n"}},
		{name: "du of a tab", routes: map[string][]standInAnswer{labID + "/usage": {ok(usage(`x\t`))}},
			args: []string{"du", "lab:x\t"},
			want: commandRun{stdout: "Inventory as of 2026-11-24 03:10 UTC · @AGE@\n" +
				"PATH        FILES  ON DISK\n" +
				`lab:x\u{9}      1  8.0 KiB` + "\n", stderr: "note: 1 path cannot be typed as printed; -o wide has the form to type\n"}},
		{name: "du of a tab -o wide", routes: map[string][]standInAnswer{labID + "/usage": {ok(usage(`x\t`))}},
			args: []string{"du", "lab:x\t", "-o", "wide"},
			want: commandRun{stdout: "Inventory as of 2026-11-24 03:10 UTC · @AGE@\n" +
				"PATH        FILES  ON DISK  SIZE  COVERAGE  UNPRICED  TYPE AS\n" +
				`lab:x\u{9}      1  8.0 KiB   1 B  full                $'lab:x\t'` + "\n"}},
		{name: "register receipt", routes: map[string][]standInAnswer{
			"POST /api/v1/storage/" + id + "/paths": {ok(`{"created": true, "changed": true, "refresh": {"outcome": "succeeded", "source": "live", "error": null},
				"registration": {"storage_id": "` + id + `", "path": " my runs/x ", "registered_at": "` + at + `", "observation": {"source": "live", "kind": "directory", "coverage": "full", "observed_at": "` + at + `",
					"subtree": {"file_count": 0, "size_bytes": 0, "allocated_bytes": 4096}}}}`)},
		},
			args: []string{"register", "lab: my runs/x "},
			want: commandRun{stdout: `Registered lab:\u{20}my runs/x\u{20} (0 files, 4.0 KiB on disk)` + "\n" +
				`Path:           lab:\u{20}my runs/x\u{20}` + "\n" +
				"Type as:        'lab: my runs/x '\n" +
				"Registered:     2026-11-24 03:10 UTC\n" +
				"Path measured:  2026-11-24 03:10 UTC, live\n" +
				"Kind:           directory\nCoverage:       full\nFiles:          0\nOn disk:        4.0 KiB\nSize:           0 B\n"}},
		{name: "register whose first reading failed", routes: map[string][]standInAnswer{
			"POST /api/v1/storage/" + id + "/paths": {ok(`{"created": true, "changed": true,
				"registration": {"storage_id": "` + id + `", "path": "x ", "registered_at": "` + at + `"},
				"refresh": {"outcome": "failed", "source": "live", "error": {"code": "STORAGE_UNREACHABLE", "message": "no route", "details": {}, "request_id": null}}}`)},
		},
			args: []string{"register", "lab:x "},
			want: commandRun{stdout: `Registered lab:x\u{20}` + "\n" +
				`Path:           lab:x\u{20}` + "\n" +
				"Type as:        'lab:x '\nRegistered:     2026-11-24 03:10 UTC\nPath measured:  never\n", stderr: `warning: the first reading of lab:x\u{20} failed: no route` + "\n"}},
		{name: "not registered, with the nearest registered path and the step", routes: map[string][]standInAnswer{
			labID + "/path": {
				refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", `{"storage_id": "`+id+`", "path": "x /y ", "nearest_registered_path": "x "}`),
				ok(`{"storage_id": "` + id + `", "path": "x ", "registered_at": "` + at + `"}`),
			},
		},
			args: []string{"show", "lab:x /y "},
			want: commandRun{exit: 1, stderr: "error: lab:x\\u{20}/y\\u{20} is not registered\n" +
				"  nearest registered path: lab:x\\u{20}\n" +
				"  to register it: varve register 'lab:x /y '\n"}},
		{name: "the warning of a cost that cannot be read", routes: map[string][]standInAnswer{
			"GET /api/v1/storage/archive":              {ok(archive)},
			"GET /api/v1/storage/" + bucket + "/path":  {ok(`{"storage_id": "` + bucket + `", "path": "mix /", "registered_at": "` + at + `"}`)},
			"GET /api/v1/storage/" + bucket + "/usage": {refusal(http.StatusConflict, "INVENTORY_NOT_USABLE", `{}`)},
		},
			args: []string{"show", "archive:mix /"},
			want: commandRun{stdout: `Path:           archive:mix\u{20}/` + "\n" +
				"Type as:        'archive:mix /'\nRegistered:     2026-11-24 03:10 UTC\nPath measured:  never\n", stderr: `warning: the cost of archive:mix\u{20}/ could not be read: the server's own words` + "\n"}},
		{name: "the Record line of status", local: true, routes: map[string][]standInAnswer{
			"GET /api/v1/record": {ok(`{"home_path": "/srv/record ", "own_machine": null, "server": {"read_only": false},
				"status": {"here": {"state": "outside_recorded_filesystem"}, "counts": {"filesystem_count": 0, "bucket_count": 0, "registered_path_count": 0}}}`)},
		},
			args: []string{"status"},
			want: commandRun{stdout: `Record:   /srv/record\u{20}` + "\n" +
				"Machine:  none yet\n" +
				"Here:     not in a recorded Filesystem\n" +
				"Record contains 0 Filesystems, 0 Buckets, 0 registered paths\n" +
				"To see this machine's disks, run varve machine mounts.\n"}},
		{name: "a path in no Filesystem", local: true, routes: map[string][]standInAnswer{
			"GET /api/v1/record": {ok(`{"own_machine": null}`)},
		},
			args: []string{"show", "/srv/x "},
			want: commandRun{exit: 1, stderr: `error: /srv/x\u{20} is not in a Filesystem of this record` + "\n" +
				"  to see this machine's disks: varve machine mounts\n"}},
		{name: "a path in no Filesystem -o json", local: true, routes: map[string][]standInAnswer{
			"GET /api/v1/record": {ok(`{"own_machine": null}`)},
		},
			args: []string{"show", "/srv/x ", "-o", "json"},
			want: commandRun{exit: 1, stderr: `{
  "error": {
    "code": "STORAGE_NOT_FOUND",
    "details": {
      "storage": "/srv/x "
    },
    "message": "/srv/x  is not in a Filesystem of this record",
    "request_id": null
  }
}
`}},
		{name: "a Bucket URI of no Bucket, under -o tsv", routes: map[string][]standInAnswer{
			"GET /api/v1/storage": {ok(`{"items": [], "total": 0, "next_cursor": null}`)},
		},
			args: []string{"ls", "-o", "tsv", "s3://unrecorded-example/x "},
			want: commandRun{exit: 1, stderr: `error: s3://unrecorded-example/x\u{20} names no Bucket of this record` + "\n" +
				"  to read a public Bucket once: varve ls --anonymous 's3://unrecorded-example/x '\n" +
				"  to add it: varve storage add s3://unrecorded-example --s3-region REGION\n" +
				"  then, to read it live: retry your command\n" +
				"  optional, for faster repeat or offline reads: varve inventory create SLUG\n"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			routes := map[string][]standInAnswer{
				"GET /api/v1/storage/lab":  {ok(lab)},
				labID:                      {ok(lab)},
				"POST /api/v1/paths/query": {ok(`{"items": [], "total": 0, "next_cursor": null, "groups": {}}`)},
			}
			for route, answers := range c.routes {
				routes[route] = answers
			}
			server, _ := serveRoutes(t, routes)

			var got commandRun
			if c.local {
				got = runLocal(t, posixHost(), server, c.args...)
			} else {
				got = runAgainstOn(t, posixHost(), server, c.args...)
			}
			want := c.want
			want.stdout = withInventoryAge(want.stdout, got.stdout)
			got.check(t, want)
		})
	}
}

// TestPlural checks a count and its noun: the noun takes an s unless the
// count is one, zero included, and the count has its thousands grouped.
func TestPlural(t *testing.T) {
	for _, tc := range []struct {
		count int64
		want  string
	}{
		{0, "0 files"},
		{1, "1 file"},
		{2, "2 files"},
		{1204, "1,204 files"},
	} {
		if got := plural(tc.count, "file"); got != tc.want {
			t.Errorf("plural(%d) = %q, want %q", tc.count, got, tc.want)
		}
	}
}
