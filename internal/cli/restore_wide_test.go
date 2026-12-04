// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestMachineMountsRendersTheProposal checks the wide mount table, the TSV projection, and the query sent with --all.
func TestMachineMountsRendersTheProposal(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const route = "GET /api/v1/machines/-/mounts"
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		route: {ok(`{"machine_id":null,"mounts":[
			{"path":"/","kind":"local","filesystem_type":"ext4","device":"/dev/sda1","recommendation":"add","storage_id":"` + id + `","omitted_mount_count":1,"space":{"total_bytes":2147483648,"available_bytes":536870912}},
			{"path":"/home/me","kind":"network","filesystem_type":"nfs4","device":"server:/home","recommendation":"skip"},
			{"path":"/home/me/cache","kind":"local","filesystem_type":"ext4","device":"/dev/sda1","recommendation":"skip","covered_by":"/home/me","docker_volume":"varve_cache"}
		]}`)},
		"GET /api/v1/storage/" + id: {ok(standInWork)},
	})

	runAgainst(t, server, "machine", "mounts", "-o", "wide").check(t, commandRun{
		stdout: "PATH            KIND     TYPE     SIZE       FREE  ADD   STORAGE  DEVICE        LABEL  MARKER  COVERED-BY  NOTES\n" +
			"/               local    ext4  2.0 GiB  512.0 MiB  add   work     /dev/sda1            —                   its walk leaves 1 mount out; 2.0 GiB, 512.0 MiB available\n" +
			"/home/me        network  nfs4        —          —  skip           server:/home         —                   —\n" +
			"/home/me/cache  local    ext4        —          —  skip           /dev/sda1            —       /home/me    Docker volume varve_cache\n",
	})
	got := runAgainst(t, server, "machine", "mounts", "--all", "-o", "tsv")
	lines := strings.Split(got.stdout, "\n")
	if got.exit != 0 || got.stderr != "" || len(lines) != 5 ||
		lines[0] != "path\tkind\tfilesystem_type\tspace.total_bytes\tspace.available_bytes\trecommendation\tstorage_id\tdevice\tlabel\tmarker_recommended\tcovered_by\tnotes" ||
		lines[3] != "/home/me/cache\tlocal\text4\t\\N\t\\N\tskip\t\\N\t/dev/sda1\t\\N\t\\N\t/home/me\tDocker volume varve_cache" {
		t.Errorf("mounts TSV = %+v", got)
	}
	if queries := strings.Join(stand.queries(route), "|"); queries != "|all=true" {
		t.Errorf("mount queries = %q, want |all=true", queries)
	}
}

// TestShowObservationExclusions checks that show prints nonzero exclusion counts
// and omits the line for empty or absent counts.
func TestShowObservationExclusions(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	for _, test := range []struct {
		name, kind, facts, exclusions, want, note string
	}{
		{"truncated directory", "directory", `"entry":null,"subtree":{"file_count":1,"size_bytes":2048,"allocated_bytes":null,"last_modified_at":null}`, `{"permission_denied":1,"nested_mount":2,"symlink":3,"over_budget":4,"io_error":5}`,
			"Exclusions:     permission_denied=1, symlink=3, over_budget=4, io_error=5\n",
			"note: 2 folders here are on other disks and are not counted\n"},
		{"absent", "absent", `"entry":null`, "null", "", ""},
		{"known zero", "file", `"entry":{"size_bytes":2048}`, "{}", "", ""},
		{"file with null exclusions", "file", `"entry":{"size_bytes":2048},"subtree":null`, "null", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInWork)},
				"GET /api/v1/storage/" + id + "/path": {ok(`{"storage_id":"` + id + `","path":"exact.txt","registered_at":"2026-08-17T14:33:00Z",
					"observation":{"kind":"` + test.kind + `","coverage":"truncated","observed_at":"2026-08-17T14:33:00Z",` + test.facts + `,"exclusions":` + test.exclusions + `}}`)},
			})
			got := runAgainst(t, server, "show", "work:exact.txt")
			if got.exit != 0 || got.stderr != test.note || !strings.Contains(got.stdout, "2026-08-17 14:33 UTC, live") ||
				(test.kind != "absent" && !strings.Contains(got.stdout, "Size:           at least 2.0 KiB\n")) ||
				(test.kind == "absent" && !strings.Contains(got.stdout, "Kind:           absent\n")) {
				t.Fatalf("show = %+v", got)
			}
			if test.want == "" && strings.Contains(got.stdout, "Exclusions:") ||
				test.want != "" && !strings.Contains(got.stdout, test.want) {
				t.Errorf("show = %q, want exclusion line %q", got.stdout, test.want)
			}
		})
	}
}

// TestStorageListWideRestoresCollectionDetails checks the wide headings, provider
// and Filesystem details, and redaction of endpoint secrets.
func TestStorageListWideRestoresCollectionDetails(t *testing.T) {
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()

	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"total":4,"next_cursor":null,"items":[
			{"id":"fs_d6jc2s8fctc5g3p2m7g0","slug":"work","kind":"filesystem","uri":` + strconv.Quote(locator) + `,"settings":{"marker_required":true},"created_at":"2026-08-18T10:00:00Z","updated_at":"2026-08-19T10:00:00Z"},
			{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","inventory_retention":"two","protocol":"s3","uri":"s3://archive","settings":{"region":"us-east-1","endpoint_url":"https://user:SECRET@example.invalid/bucket?sig=SECRET","profile":"archive\u202eread"}},
			{"id":"bk_01000000000000000000","slug":"backup-images","kind":"bucket","inventory_retention":"two","protocol":"azure_blob","uri":"az://backupstore/images","settings":{"storage_account":"backupstore"}},
			{"id":"bk_03000000000000000000","slug":"images","kind":"bucket","inventory_retention":"two","protocol":"azure_blob","uri":"az://mediastore/images","settings":{"storage_account":"mediastore"}}
		]}`)},
	})
	got := runAgainst(t, server, "storage", "list", "-o", "wide", "--no-truncate")
	if got.exit != 0 {
		t.Fatalf("storage list = %+v", got)
	}
	lines := strings.Split(got.stdout, "\n")
	if len(lines) != 6 {
		t.Fatalf("storage list = %q", got.stdout)
	}

	wantHeadings := []string{
		"ADDRESS", "KIND", "URI", "DESCRIPTION", "ID", "MACHINE", "PROTOCOL", "LIVE", "INVENTORY", "TAGS",
		"REGION", "ENDPOINT", "PROFILE", "CLOUD-ACCOUNT", "MARKER", "CREATED", "UPDATED",
		"STORAGE ACCOUNT", "PATH STYLE", "REDUNDANCY", "ACCOUNT KIND", "INVENTORY RETENTION",
	}
	headings := regexp.MustCompile(` {2,}`).Split(strings.TrimSpace(lines[0]), -1)
	if !slices.Equal(headings, wantHeadings) {
		t.Fatalf("storage list wide headings = %q, want %q", headings, wantHeadings)
	}

	for row, values := range [][]string{
		{"work", locator, "expected", "2026-08-18 10:00 UTC", "2026-08-19 10:00 UTC"},
		{"archive", "us-east-1", "https://[redacted]@example.invalid/bucket[redacted]", `archive\u{202E}read`},
		{"backup-images", "backupstore"},
		{"images", "mediastore"},
	} {
		for _, value := range values {
			if !strings.Contains(lines[row+1], value) {
				t.Errorf("row = %q, missing %q", lines[row+1], value)
			}
		}
	}

	start := strings.Index(lines[0], "STORAGE ACCOUNT")
	end := strings.Index(lines[0], "PATH STYLE")
	for row, want := range []string{"backupstore", "mediastore"} {
		line := []rune(lines[row+3])
		// Header positions are ASCII, while rows can contain wider runes.
		if len(line) < end || strings.TrimSpace(string(line[start:end])) != want {
			t.Errorf("storage account row = %q, want %q in STORAGE ACCOUNT", string(line), want)
		}
	}

	if strings.Contains(got.stdout+got.stderr, "SECRET") {
		t.Errorf("storage list disclosed the endpoint secret: %+v", got)
	}
}

// TestStorageListTSV checks the exact columns and rows, including Azure region
// and storage account values and a redacted S3 endpoint.
func TestStorageListTSV(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"total":2,"next_cursor":null,"items":[
			{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","inventory_retention":"two","protocol":"s3","uri":"s3://archive","settings":{"region":"us-east-1","endpoint_url":"https://user:SECRET@example.invalid/bucket?sig=SECRET#SECRET","profile":"archive-read"},"created_at":"2026-08-18T10:00:01.000000000Z","updated_at":"2026-08-19T10:00:02.000000000Z"},
			{"id":"bk_03000000000000000000","slug":"images","kind":"bucket","inventory_retention":"two","protocol":"azure_blob","uri":"az://mediastore/images","settings":{"region":"eastus","storage_account":"mediastore"},"created_at":"2026-08-18T10:00:03.000000000Z","updated_at":"2026-08-19T10:00:04.000000000Z"}
		]}`)},
	})
	runAgainst(t, server, "storage", "list", "-o", "tsv").check(t, commandRun{
		stdout: "slug\tkind\turi\tdescription\tid\tfilesystem.machine_id\tprotocol\tlive_listing\tinventory_id\ttags\tregion\tendpoint_url\ts3.profile\tcloud_account_id\tfilesystem.marker_required\tcreated_at\tupdated_at\tstorage_account\tpath_style\tredundancy\taccount_kind\tinventory_retention\tinventory_use.manifest_digest\tinventory_use.published_at\tinventory_use.put_in_use_at\n" +
			"archive\tbucket\ts3://archive\t\\N\tbk_d6jc2u0fctc5g3p2m7hg\t\\N\ts3\tfalse\t\\N\t\\N\tus-east-1\thttps://[redacted]@example.invalid/bucket[redacted]\tarchive-read\t\\N\t\\N\t2026-08-18T10:00:01.000000000Z\t2026-08-19T10:00:02.000000000Z\t\\N\tfalse\t\\N\t\\N\ttwo\t\\N\t\\N\t\\N\n" +
			"images\tbucket\taz://mediastore/images\t\\N\tbk_03000000000000000000\t\\N\tazure_blob\tfalse\t\\N\t\\N\teastus\t\\N\t\\N\t\\N\t\\N\t2026-08-18T10:00:03.000000000Z\t2026-08-19T10:00:04.000000000Z\tmediastore\t\\N\t\\N\t\\N\ttwo\t\\N\t\\N\t\\N\n",
	})
}
