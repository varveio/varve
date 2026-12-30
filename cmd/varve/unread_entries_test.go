// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestUnreadEntriesInventoryBinary(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read a mode-000 directory")
	}

	for _, tc := range []struct {
		unread int64
		note   string
	}{
		{1, "note: 1 entry could not be read in this inventory\n"},
		{2, "note: 2 entries could not be read in this inventory\n"},
	} {
		t.Run(fmt.Sprint(tc.unread), func(t *testing.T) {
			home, root := seedHome(t)
			for i := range tc.unread {
				dir := filepath.Join(root, "lab", fmt.Sprintf("locked%d", i))
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "hidden"), []byte("hidden"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dir, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.Chmod(dir, 0o700); err != nil {
						t.Error(err)
					}
				})
			}

			binary := func(args ...string) run {
				t.Helper()
				process := varveProcess(t, string(home), args)
				var stdout, stderr bytes.Buffer
				process.Stdout, process.Stderr = &stdout, &stderr
				if err := process.Run(); err != nil {
					t.Fatalf("%v: %v\nstdout: %s\nstderr: %s", args, err, stdout.String(), stderr.String())
				}
				return run{stdout: stdout.String(), stderr: stderr.String()}
			}

			created := binary("inventory", "create", "work")
			id, _, _ := strings.Cut(created.stdout, " ")
			checkText := func(args []string, figure string) {
				t.Helper()
				got := binary(args...)
				if got.stderr != tc.note {
					t.Errorf("%v stderr = %q, want %q", args, got.stderr, tc.note)
				}
				if !regexp.MustCompile(figure).MatchString(got.stdout) || strings.Contains(got.stdout, "≥") || strings.Contains(got.stdout, "at least") {
					t.Errorf("%v stdout = %q, want bare figure matching %q", args, got.stdout, figure)
				}
			}

			ls := []string{"ls", "work:lab"}
			du := []string{"du", "work:lab"}
			// The unread directories contribute their own blocks, but not their contents.
			paths := []string{"lab", "lab/atlas", "lab/atlas/README.md", "lab/atlas/runs", "lab/atlas/runs/42", "lab/atlas/runs/42/result.txt"}
			for i := range tc.unread {
				paths = append(paths, fmt.Sprintf("lab/locked%d", i))
			}
			var allocated int64
			for _, path := range paths {
				info, err := os.Stat(filepath.Join(root, path))
				if err != nil {
					t.Fatal(err)
				}
				allocated += int64(info.Sys().(*syscall.Stat_t).Blocks) * 512
			}

			human := func(n int64) string {
				size := fmt.Sprintf("%d B", n)
				if n >= 1024 {
					size = fmt.Sprintf("%.1f KiB", float64(n)/1024)
				}
				if n >= 1024*1024 {
					size = fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
				}
				return size
			}
			duFigure := `(?m)^work:lab +2 +` + regexp.QuoteMeta(human(allocated)) + `(?: +|$)`
			for _, format := range []string{"table", "wide"} {
				// ls leads with the space on disk; wide adds the 31 bytes.
				checkText(append(ls, "-o", format), `(?m)^atlas +directory +2 +[0-9.]+ (?:B|KiB|MiB)(?: +|$)`)
				checkText(append(du, "-o", format), duFigure)
			}

			for _, args := range [][]string{ls, du} {
				for _, format := range []string{"json", "tsv"} {
					got := binary(append(args, "-o", format)...)
					if got.stderr != "" {
						t.Errorf("%v %s stderr = %q, want empty", args, format, got.stderr)
					}
					if format == "tsv" {
						figure := `(?m)^atlas\tdirectory\t2\t31\t`
						if args[0] == "du" {
							figure = fmt.Sprintf(`(?m)^fs_[^\t]+\tlab\t2\t31\t[^\t]+\t[^\t]+\t%d\t`, allocated)
						}
						if !regexp.MustCompile(figure).MatchString(got.stdout) || strings.Contains(got.stdout, "≥") {
							t.Errorf("%v TSV = %q, want %q", args, got.stdout, figure)
						}
						continue
					}

					var data struct {
						Listing  *apiv1.EntryListing
						Items    []apiv1.Entry
						Warnings []apiv1.EntryWarning
						apiv1.PathUsage
					}
					if err := json.Unmarshal([]byte(got.stdout), &data); err != nil {
						t.Fatal(err)
					}
					coverage, unread, subtree := data.Coverage, data.UnreadEntriesOnly, &data.Subtree
					if data.Listing != nil {
						coverage, unread = data.Listing.Coverage, data.Listing.UnreadEntriesOnly
						subtree = nil
						for _, item := range data.Items {
							if item.Path != nil && *item.Path == "lab/atlas" && item.Subtree != nil {
								subtree = &apiv1.Measure{FileCount: &item.Subtree.FileCount, SizeBytes: item.Subtree.SizeBytes}
							}
						}
						if len(data.Warnings) != 1 || data.Warnings[0].Code != apiv1.EntryWarningCodeUnreadEntries || data.Warnings[0].Count != tc.unread {
							t.Errorf("ls warnings = %+v, want one unread_entries warning with count %d", data.Warnings, tc.unread)
						}
					}
					if coverage != apiv1.CoverageTruncated || unread == nil || *unread != tc.unread || subtree == nil ||
						subtree.FileCount == nil || *subtree.FileCount != 2 || subtree.SizeBytes == nil || *subtree.SizeBytes != 31 {
						t.Errorf("%v JSON = %s, want truncated coverage, %d unread, 2 files and 31 bytes", args, got.stdout, tc.unread)
					}
				}
			}

			// Cancel must return the completed managed listing, with one
			// unread-entry note in human output. The inventory's space on
			// disk adds the Filesystem root's own blocks to lab's.
			info, err := os.Stat(root)
			if err != nil {
				t.Fatal(err)
			}
			onDisk := human(allocated + int64(info.Sys().(*syscall.Stat_t).Blocks)*512)
			cancel := []string{"inventory", "cancel", id}
			got := binary(cancel...)
			wantNote := fmt.Sprintf("note: %d entries could not be read\n", tc.unread)
			if tc.unread == 1 {
				wantNote = "note: 1 entry could not be read\n"
			}
			if !strings.HasPrefix(got.stdout, id+" is not active; nothing changed\n"+id+" completed (2 files, "+onDisk+" on disk), in use\n") ||
				!regexp.MustCompile(`(?m)^Files: +2$
^On disk: +`+regexp.QuoteMeta(onDisk)+`$
^Size: +31 B$`).MatchString(got.stdout) || got.stderr != wantNote {
				t.Errorf("cancel text stderr = %q, want %q with bare figures in the receipt", got.stderr, wantNote)
				t.Logf("cancel stdout = %q", got.stdout)
			}
			for _, format := range []string{"json", "tsv"} {
				got := binary(append(cancel, "-o", format)...)
				if got.stderr != "" || strings.Contains(got.stdout, "could not be read") {
					t.Errorf("cancel %s emitted an unread-entry note or other diagnostic, stderr = %q", format, got.stderr)
				}
			}

			if tc.unread == 1 {
				binary("register", "work:lab", "--no-refresh")
				binary("storage", "edit", "work", "--no-live-listing")
				binary("refresh", "work:lab")
				checkText([]string{"show", "work:lab"}, `(?m)^Files: +2$`)

				// Summary accepts Bucket prefixes only. Supply the same measured
				// figures through its Bucket wire contract on loopback.
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case "/api/v1/storage/archive":
						fmt.Fprint(w, `{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","inventory_id":"inv_d6jf8q0fctc5g3p2m7k0"}`)
					case "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path-patterns":
						fmt.Fprint(w, `{"algorithm_version":"sample-frozen-22","path":"lab/","coverage":"truncated","unread_entries_only":1,"subtree":{"file_count":2,"size_bytes":31},"direct":{"file_count":2,"size_bytes":31},"covered":{"file_count":0,"size_bytes":0},"outside":{"file_count":2,"size_bytes":31},"descriptors":{"file_count":0,"size_bytes":0},"rows":[]}`)
					case "/api/v1/paths/query", "/api/v1/paths":
						fmt.Fprint(w, `{"items":[],"next_cursor":null,"total":0}`)
					default:
						http.NotFound(w, r)
					}
				}))
				t.Cleanup(server.Close)
				checkText([]string{"--endpoint", server.URL, "patterns", "archive:lab/"}, `(?m)^archive:lab/ +2 files · 31 B$`)
			}
		})
	}
}
