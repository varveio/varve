// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/varveio/swath/command"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storagepath"
)

func TestScopedFilesystemImportCLI(t *testing.T) {
	home, root := seedHome(t)
	connect := connectTo(t, home, false)
	if got := execute(t.Context(), connect, "storage", "edit", "work", "--no-live-listing"); got.status != 0 {
		t.Fatalf("disable live listing = %+v", got)
	}
	// On Windows, Swath includes the row device identity in the links tier.
	tier := "stat"
	if storagepath.NativeWindows {
		tier = "links"
	}
	location := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: filepath.Join(root, "lab"), Output: location, Metadata: tier, OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}

	// The listing has no entry for the folder itself. The receipt gives the
	// space on disk the listing records, the figure du gives the folder.
	imported := execute(t.Context(), connect, "inventory", "import", "work", location)
	usage := execute(t.Context(), connect, "du", "work:lab")
	onDisk := regexp.MustCompile(`(?m)^work:lab +2 +([0-9.]+ (?:B|[KMGTPE]iB))$`).FindStringSubmatch(usage.stdout)
	if usage.status != 0 || onDisk == nil {
		t.Fatalf("du work:lab = %+v, want 2 files and their space on disk", usage)
	}
	id := checkScopedReceipt(t, imported, "work:lab", "2 files, "+onDisk[1]+" on disk", true)
	for _, test := range []struct {
		path        string
		files, size int64
	}{
		{"lab", 2, 31},
		{"lab/atlas/runs/42", 1, 12},
	} {
		path := test.path
		t.Run(path, func(t *testing.T) {
			target := "work:" + path
			if got := execute(t.Context(), connect, "register", target, "--no-refresh"); got.status != 0 {
				t.Fatalf("register %s = %+v", target, got)
			}
			got := execute(t.Context(), connect, "refresh", target, "-o", "json")
			var result apiv1.RefreshResult
			err := json.Unmarshal([]byte(got.stdout), &result)
			observation := result.Registration.Observation
			if got.status != 0 || got.stderr != "" || err != nil || result.Registration.Path != path ||
				observation == nil || observation.InventoryID == nil || *observation.InventoryID != id ||
				observation.Kind != "directory" || observation.Subtree == nil ||
				observation.Subtree.FileCount != test.files || observation.Subtree.SizeBytes == nil ||
				*observation.Subtree.SizeBytes != test.size {
				t.Fatalf("refresh %s = %+v, want translated observation from %s", target, got, id)
			}
		})
	}
}

func TestScopedBucketImportCLI(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		prefix := r.URL.Query().Get("prefix")
		key := prefix + "a"
		if prefix == "" {
			key = "lab/a"
		}
		fmt.Fprintf(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>scope-fixture</Name><Prefix>%s</Prefix><KeyCount>1</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated><Contents><Key>%s</Key><Size>4</Size><LastModified>2026-11-24T03:10:00Z</LastModified><ETag>"e"</ETag><StorageClass>STANDARD</StorageClass></Contents></ListBucketResult>`, prefix, key)
	}))
	defer provider.Close()

	home, _ := seedHome(t)
	connect := connectTo(t, home, false)
	runOK := func(args ...string) run {
		t.Helper()
		got := execute(t.Context(), connect, args...)
		if got.status != 0 {
			t.Fatalf("%v = %+v", args, got)
		}
		return got
	}
	runOK("storage", "add", "s3://scope-fixture", "--slug", "archive", "--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style", "--anonymous", "--no-live-listing")

	for _, scope := range []string{"", "lab/", "lab/sub/"} {
		location := filepath.Join(t.TempDir(), "listing")
		if _, err := command.List(t.Context(), command.ListOptions{
			Source: "s3://scope-fixture/" + scope, Output: location,
			Connection: &source.Options{Endpoint: provider.URL, Anonymous: true, S3: source.S3Options{Region: "us-east-1", PathStyle: true}},
		}); err != nil {
			t.Fatal(err)
		}
		got := runOK("inventory", "import", "archive", location)
		switch scope {
		case "lab/":
			id := checkScopedReceipt(t, got, "archive:lab/", "1 file, 4 B", false)
			used := runOK("inventory", "use", id)
			if line, _, _ := strings.Cut(used.stdout, "\n"); line != "Using "+id+" for archive" {
				t.Fatalf("inventory use = %q", used.stdout)
			}

			for _, target := range []string{"archive:lab/", "archive:lab/a"} {
				runOK("register", target, "--no-refresh")
				refreshed := runOK("refresh", target)
				line, _, _ := strings.Cut(refreshed.stdout, "\n")
				prefix := "Refreshed " + target + " ("
				if !strings.HasPrefix(line, prefix) || !strings.Contains(line, ", from inventory "+id+" of ") {
					t.Fatalf("refresh line = %q, want %s from inventory %s", line, target, id)
				}
			}

			runOK("register", "archive:other/", "--no-refresh")
			outside := execute(t.Context(), connect, "refresh", "archive:other/")
			want := "error: archive:other/ is not covered by the inventory in use (scope: archive:lab/)\n" +
				"  to see what it covers: varve ls archive:lab/\n" +
				"  to see the listings of archive: varve inventory list archive\n"
			if outside != (run{status: 1, stderr: want}) {
				t.Errorf("refresh outside = %+v, want exit 1 and stderr %q", outside, want)
			}
		case "lab/sub/":
			runOK("register", "archive:lab/", "--no-refresh")
			above := execute(t.Context(), connect, "refresh", "archive:lab/")
			want := "error: archive:lab/ is not covered by the inventory in use (scope: archive:lab/sub/)\n" +
				"  to see what it covers: varve ls archive:lab/sub/\n" +
				"  to see the listings of archive: varve inventory list archive\n"
			if above != (run{status: 1, stderr: want}) {
				t.Errorf("refresh ancestor = %+v, want exit 1 and stderr %q", above, want)
			}
		}
	}

	client, _, err := connect(t.Context(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, path string
		status     int
		code       apierr.Code
		key, value string
	}{
		{"root", "", 400, apierr.CodeInvalidRequest, "field", "source"},
		{"ancestor", "lab/", 409, apierr.CodeInventoryNotUsable, "reason", "outside_prefix"},
		{"outside", "other/", 409, apierr.CodeInventoryNotUsable, "reason", "outside_prefix"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := client.RefreshPathWithResponse(t.Context(), "archive", &apiv1.RefreshPathParams{Path: test.path},
				apiv1.RefreshRequest{Source: new(apiv1.Source("inventory"))})
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.HTTPStatus() != test.status ||
				refusal.Code() != test.code || refusal.Details()[test.key] != test.value {
				t.Fatalf("refresh %q = %v, want %d %s %s=%s", test.path, err, test.status, test.code, test.key, test.value)
			}
		})
	}
}

func checkScopedReceipt(t *testing.T, got run, target, figures string, inUse bool) string {
	t.Helper()
	line, _, _ := strings.Cut(got.stdout, "\n")
	id, _, _ := strings.Cut(line, " ")
	wantLine := id + " completed (" + figures + ")"
	if inUse {
		wantLine += ", in use"
	}
	wantLine += ", of " + target
	if got.status != 0 || !strings.HasPrefix(id, "inv_") || line != wantLine {
		t.Fatalf("import receipt for %s = %+v", target, got)
	}
	inUseWord := "yes"
	var wantStderr string
	if strings.HasPrefix(target, "work:") {
		// A listing rooted at the folder does not measure the folder's own entry.
		wantStderr = "note: 1 entry under " + target + " has no recorded space on disk and is not in On disk\n"
	}
	if strings.HasPrefix(target, "archive:") {
		wantStderr = "note: this listing does not record which S3 partition or endpoint it was made against; it was matched to archive by name\n"
	}
	if !inUse {
		inUseWord = "no"
		slug, _, _ := strings.Cut(target, ":")
		wantStderr += "note: " + id + " was not put in use: " + slug + " has a listing of the whole storage in use\n" +
			"  to browse it: varve inventory use " + id + "\n"
	}
	if got.stderr != wantStderr {
		t.Fatalf("import stderr = %q, want %q", got.stderr, wantStderr)
	}
	for label, value := range map[string]string{"Prefix": target, "In use": inUseWord} {
		if !regexp.MustCompile("(?m)^" + label + ": +" + regexp.QuoteMeta(value) + "$").MatchString(got.stdout) {
			t.Fatalf("import %s = %q, want %s: %s", target, got.stdout, label, value)
		}
	}
	return id
}
