// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
)

func TestOtherDiskOutput(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const observed = "2026-11-24T03:10:00Z"
	const one = "note: 1 folder here is on another disk and is not counted\n"
	const two = "note: 2 folders here are on other disks and are not counted\n"
	const mount = `{"path":"mount","kind":"directory","issue":"nested_mount","subtree":{"file_count":0,"size_bytes":0,"allocated_bytes":0},"children":[]}`
	const unknown = `{"path":"unknown","kind":"directory","issue":"entry_error","subtree":{"file_count":0,"size_bytes":0},"children":[]}`
	for _, fixture := range []struct {
		name, coverage, children, note string
		unread, mounts                 int
		args                           []string
	}{
		{"root", "full", mount, one, 0, 1, []string{"du", "work:", "-o", "wide"}},
		{"depth_zero", "full", "", one, 0, 1, []string{"du", "-d", "0", "work:"}},
		{"absent_with_row", "full", mount, "", 0, 0, []string{"du", "work:"}},
		{"default_depth", "full", `{"path":"data","kind":"directory","subtree":{"file_count":1,"size_bytes":2,"allocated_bytes":8192},"children":[]}`, "", 0, 0, []string{"du", "work:"}},
		{"mount_top", "full", "", "", 0, 0, []string{"du", "work:mount", "-d", "0"}},
		{"mount_top_json", "full", "", "", 0, 0, []string{"du", "work:mount", "-d", "0", "-o", "json"}},
		{"show", "full", "", one, 0, 1, []string{"show", "work:"}},
		{"register", "full", "", one, 0, 1, []string{"register", "work:"}},
		{"mixed", "truncated", mount + "," + unknown, one, 1, 1, []string{"du", "work:", "-o", "wide"}},
		{"unknown_device", "truncated", unknown, "", 0, 0, []string{"du", "work:", "-o", "wide"}},
		{"two_mounts", "full", mount + "," + strings.Replace(mount, `"mount"`, `"backup"`, 1), two, 0, 2, []string{"du", "work:", "-o", "wide"}},
		{"ls", "full", "", one, 0, 1, []string{"ls", "work:"}},
		{"grouped", "full", "", "", 0, 0, []string{"find", "--group-by", "owner", "-o", "wide"}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			connect := func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
				client, err := apiclient.Local(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case "/api/v1/storage":
						fmt.Fprintf(w, `{"items":[%s],"next_cursor":null}`, standInWork)
					case "/api/v1/storage/" + id, "/api/v1/storage/work":
						io.WriteString(w, standInWork)
					case "/api/v1/storage/" + id + "/usage":
						path := r.URL.Query().Get("path")
						extra := ""
						if fixture.mounts > 0 {
							extra = fmt.Sprintf(`,"nested_mount_count":%d`, fixture.mounts)
						}
						measure := `{"file_count":1,"size_bytes":2,"allocated_bytes":8192}`
						if path == "mount" {
							extra = `,"issue":"nested_mount"`
							measure = `{"file_count":0,"size_bytes":0,"allocated_bytes":0}`
							if r.URL.Query().Get("depth") != "0" {
								t.Error("selected mount must be requested at depth zero")
							}
						}
						fmt.Fprintf(w, `{"storage_id":%q,"inventory_id":%q,"observed_at":%q,"path":%q,"kind":"directory","coverage":%q,"unread_entries":%d,"children":[%s],"subtree":%s%s}`,
							id, standInInventoryID, observed, path, fixture.coverage, fixture.unread, fixture.children, measure, extra)
					case "/api/v1/storage/" + id + "/path", "/api/v1/storage/" + id + "/paths":
						if r.Method == http.MethodPost {
							w.WriteHeader(http.StatusCreated)
							io.WriteString(w, `{"created":true,"changed":true,"registration":`)
						}
						fmt.Fprintf(w, `{"storage_id":%q,"path":"","registered_at":%q,"observation":{"kind":"directory","source":"live","coverage":%q,"observed_at":%q,"subtree":{"file_count":1,"size_bytes":2,"allocated_bytes":8192},"exclusions":{"nested_mount":1}}}`, id, observed, fixture.coverage, observed)
						if r.Method == http.MethodPost {
							io.WriteString(w, `,"refresh":{"outcome":"succeeded","source":"live"}}`)
						}
					case "/api/v1/storage/" + id + "/entries":
						fmt.Fprintf(w, `{"items":[{"path":"mount","display_name":"mount","kind":"directory","issue":"nested_mount"}],"next_cursor":null,"total":1,"listing":{"source":"inventory","coverage":"full","observed_at":%q,"nested_mount_count":%d},"warnings":[]}`, observed, fixture.mounts)
					case "/api/v1/record":
						// The record's own machine is not work's, whose path is not read on this disk.
						io.WriteString(w, `{"own_machine":null}`)
					case "/api/v1/paths/query":
						io.WriteString(w, `{"items":[],"total":0,"next_cursor":null,"groups":{"owner":{"basis":"own","values":[{"value":"dana","path_count":1,"file_count":1}]}}}`)
					default:
						t.Errorf("unexpected request: %s %s", r.Method, r.URL)
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				return client, func() error { return nil }, err
			}
			var stdout, stderr bytes.Buffer
			command := New(connect, connect, &stdout, &stderr, BuildInfo{}, Runners{})
			exit := Run(t.Context(), command, fixture.args)
			out, diagnostic := stdout.String(), stderr.String()
			t.Logf("%s [%d]\nstdout:\n%s\nstderr:\n%s", strings.Join(fixture.args, " "), exit, out, diagnostic)
			if fixture.name == "mount_top_json" {
				var usage apiv1.PathUsage
				if err := json.Unmarshal(stdout.Bytes(), &usage); exit != 1 || err != nil || usage.Issue == nil || *usage.Issue != apiv1.EntryIssueNestedMount {
					t.Errorf("want JSON usage report with nested_mount issue, got exit %d, %s (%v)", exit, out, err)
				}
				return
			}
			if fixture.name == "mount_top" {
				const refusal = "error: work:mount is on another disk\n  to add that disk: varve storage add /mnt/work/mount\n"
				if exit != 1 || out != "" || diagnostic != refusal {
					t.Errorf("want depth-zero mount refusal %q without figures, got exit %d, %q, %q", refusal, exit, out, diagnostic)
				}
				return
			}
			if exit != 0 {
				t.Errorf("exit = %d, want success", exit)
			}
			if strings.Count(diagnostic, "not counted") != strings.Count(fixture.note, "not counted") || !strings.Contains(diagnostic, fixture.note) {
				t.Errorf("expected disk note %q, got %q", fixture.note, diagnostic)
			}
			if bounded := strings.Contains(out, "≥"); bounded != (fixture.coverage == "truncated") {
				t.Errorf("coverage %s: lower-bound mark present = %t", fixture.coverage, bounded)
			}
			if fixture.name == "root" && (!strings.Contains(out, "on another disk") || !strings.Contains(out, "full") || strings.Contains(diagnostic, "not complete")) {
				t.Errorf("expected labeled boundary and full coverage, got %q, %q", out, diagnostic)
			}
			if fixture.name == "mixed" && (!strings.Contains(diagnostic, "the listing is not complete") || strings.Contains(diagnostic, "entry could not be read")) {
				t.Errorf("expected incomplete-listing warning without unread-only note, got %q", diagnostic)
			}
			if fixture.name == "show" && (!strings.Contains(out, "On disk:") || strings.Contains(out, "nested_mount")) {
				t.Errorf("expected allocated figure and one mount diagnostic, got %q", out)
			}
		})
	}
}

func TestShowExclusionsContract(t *testing.T) {
	content, err := os.ReadFile("../../api/v1/spec/cli/commands/show.md")
	if err != nil {
		t.Fatal(err)
	}

	_, section, found := strings.Cut(string(content), "\n## The Exclusions line\n")
	if !found {
		t.Fatal("missing rule for the show Exclusions line")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	if !strings.Contains(section, "permission_denied, symlink, over_budget, io_error.") ||
		!strings.Contains(section, "positive nested_mount count in the [other-disks note]") {
		t.Fatalf("show Exclusions must reserve nested_mount for the disk note: %s", section)
	}
}
