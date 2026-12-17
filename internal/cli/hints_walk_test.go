// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
)

// hintLine is a step the CLI prints under an error, a warning or a note
// that names a varve command: "  to do this: varve …".
var hintLine = regexp.MustCompile(`(?m)^  [a-z][^:\n]*: (varve [^\n]*)$`)

// costStep is the step show's Cost line ends with where it has none:
// "Cost:  not known: …; run varve …".
var costStep = regexp.MustCompile(`(?m)^Cost: .*; run (varve [^\n]*)$`)

// TestEveryHintOfAUsageReadWorks runs du, ls --sort, show and find
// --group-by on a Bucket in each state that made them refuse or leave
// figures out, and every step they print that names a varve command,
// pasted as printed, under a message or at the end of show's Cost line:
// each step must succeed, and on a read-only server none may write. The
// states are those of an upgraded record whose inventory the record
// counts above the limit a count registers folders by, with and without
// stored figures counted, of a read above the limit of a request, and of
// a read-only server, which prints no step that writes; and, on a
// read-only server, of a folder of more folders than a read holds, not
// registered, and registered and counted.
func TestEveryHintOfAUsageReadWorks(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	scan, read := storage.ScanFileLimit, storage.UsageReadLimit
	t.Cleanup(func() { storage.ScanFileLimit, storage.UsageReadLimit = scan, read })

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	connect := func(open func(context.Context, service.Home, string) (server.Backend, func() error, error)) cli.Connect {
		return func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			backend, closeRecord, err := open(ctx, home, "test")
			if err != nil {
				return nil, nil, err
			}
			client, err := apiclient.Local(service.NewAPIHandler(backend))
			if err != nil {
				return nil, nil, errors.Join(err, closeRecord())
			}
			return client, closeRecord, nil
		}
	}
	readRecord, writeRecord := connect(service.OpenReadBackend), connect(service.OpenBackend)
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		status := cli.Run(t.Context(), cli.New(readRecord, writeRecord, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{}), args)
		return status, stdout.String(), stderr.String()
	}
	must := func(args ...string) string {
		t.Helper()
		status, stdout, stderr := run(args...)
		if status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, stderr)
		}
		return stdout
	}

	var added apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(must("storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "--no-live-listing", "-o", "json")), &added); err != nil {
		t.Fatal(err)
	}
	id, err := extid.Parse(added.Storage.ID)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := filepath.Abs("../service/testdata/s3-classes")
	if err != nil {
		t.Fatal(err)
	}
	if err := useFixture(t.Context(), home, extid.StorageID{ID: id}, fixture); err != nil {
		t.Fatal(err)
	}
	must("register", "archive:mixed/", "--tag", "team=a")
	// later/ is registered after the imported listing, which lists
	// nothing there: find --group-by has no figure for it.
	must("register", "archive:later/", "--tag", "team=b", "--no-refresh")

	// The reads whose steps write come last, as a step that runs changes
	// the state the reads after it see.
	reads := [][]string{
		{"ls", "archive:", "--sort", "size"},
		{"ls", "archive:", "--sort", "files"},
		{"du", "archive:", "-d", "2"},
		{"du", "archive:", "-q", "ext:csv"},
		{"du", "archive:", "--sort", "name"},
		{"du", "archive:nope/"},
		{"du", "archive:", "-o", "tsv"},
		{"show", "archive:mixed/"},
		{"show", "archive:ia/"},
		{"show", "archive:later/"},
		{"find", "archive:", "--group-by", "team"},
		{"du", "archive:mixed/"},
		{"du", "archive:"},
	}
	// readOnly serves the record read-only, as varve serve --read-only
	// does, for the flags that read through it.
	readOnly := func() []string {
		t.Helper()
		backend, closeRecord, err := service.OpenReadBackend(t.Context(), home, "test")
		if err != nil {
			t.Fatal(err)
		}
		backend.ReadOnly = true
		endpoint := httptest.NewServer(service.NewAPIHandler(backend))
		t.Cleanup(func() {
			endpoint.Close()
			_ = closeRecord()
		})
		return []string{"--endpoint", endpoint.URL}
	}
	// A step printed through a read-only server names that server
	// (--endpoint), which refuses any write with READ_ONLY. show's Cost
	// line ends with its step: "; run varve …".
	walkReads := func(state string, reads [][]string, flags ...string) {
		t.Helper()
		for _, args := range reads {
			_, stdout, stderr := run(append(slices.Clone(flags), args...)...)
			for _, hint := range append(hintLine.FindAllStringSubmatch(stderr, -1), costStep.FindAllStringSubmatch(stdout, -1)...) {
				words := strings.Fields(hint[1])[1:]
				for _, word := range words {
					if word == strings.ToUpper(word) && strings.Trim(word, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_") == "" {
						t.Errorf("%s: %v prints %q, which names %s, no value to paste", state, args, hint[1], word)
					}
				}
				if len(flags) > 0 && !slices.Contains(words, flags[len(flags)-1]) {
					t.Errorf("%s: %v prints %q, which does not name the read-only server it was printed through", state, args, hint[1])
				}
				status, _, out := run(words...)
				if strings.Contains(out, "READ_ONLY") || strings.Contains(out, "read-only") {
					t.Errorf("%s: %v prints %q, a step that writes, through a read-only server: %s", state, args, hint[1], out)
				} else if status != 0 {
					t.Errorf("%s: %v prints %q, which exits %d: %s", state, args, hint[1], status, out)
				}
			}
		}
	}

	walk := func(state string, flags ...string) {
		t.Helper()
		walkReads(state, reads, flags...)
	}

	// The record counts every path above the limit a count registers by,
	// and has no stored figures: each read is of a few objects.
	storage.ScanFileLimit = 1
	walk("uncounted, read-only", readOnly()...)
	walk("uncounted")

	// A request reads less than the path holds: refused, on a read-only
	// server with no step that writes.
	storage.UsageReadLimit = 1
	walk("uncounted, read-only, above a read", readOnly()...)
	walk("uncounted, above a read")

	// Putting the inventory out of use and back clears the stored figures:
	// show's Cost line of a path above a read gives the count as its step,
	// which a step of the reads above ran first.
	var inUse apiv1.Storage
	if err := json.Unmarshal([]byte(must("storage", "show", "archive", "-o", "json")), &inUse); err != nil || inUse.InventoryID == nil {
		t.Fatalf("storage show: %v, %v", inUse.InventoryID, err)
	}
	must("storage", "edit", "archive", "--no-inventory")
	must("inventory", "use", string(*inUse.InventoryID))
	if _, stdout, _ := run("show", "archive:mixed/"); !costStep.MatchString(stdout) {
		t.Errorf("show archive:mixed/ prints no step on its Cost line for the walk to run: %s", stdout)
	}
	walkReads("uncounted again, above a read", [][]string{{"show", "archive:mixed/"}})

	must("inventory", "count", "archive")
	storage.UsageReadLimit = read
	walk("counted")
	storage.UsageReadLimit = 1
	walk("counted, above a read")
	walk("counted, read-only, above a read", readOnly()...)

	// A Bucket whose many/ and counted/ hold more folders than a read
	// holds, each of one object, counted/ registered and counted: on a
	// read-only server every step works, and no message advises what the
	// walk shows refused.
	storage.ScanFileLimit, storage.UsageReadLimit = scan, read
	folders := storage.UsageFolderLimit
	t.Cleanup(func() { storage.UsageFolderLimit = folders })
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := r.URL.Query().Get("prefix")
		fmt.Fprintf(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>fixture-bucket</Name><Prefix>%s</Prefix><IsTruncated>false</IsTruncated>`, prefix)
		for _, top := range []string{"counted", "many"} {
			for folder := range 300 {
				if key := fmt.Sprintf("%s/f%03d/x.dat", top, folder); strings.HasPrefix(key, prefix) {
					fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>2025-01-01T00:00:00Z</LastModified><ETag>"e"</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`, key, 1+folder*37%300)
				}
			}
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	t.Cleanup(provider.Close)
	must("storage", "add", "s3://fixture-bucket", "--slug", "wide", "--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style", "--anonymous")
	must("inventory", "create", "wide")
	must("register", "wide:counted/", "--no-refresh")
	must("inventory", "count", "wide")
	storage.UsageFolderLimit = 20

	// advice is what a refusal may advise in its sentence, with the read
	// that would show it works.
	advice := map[string]func(args []string) []string{
		"fewer levels": func(args []string) []string { return []string{"du", args[1], "--depth", "0"} },
		"ask by depth": func(args []string) []string { return []string{"du", args[1], "--depth", "1"} },
	}
	server := readOnly()
	readFolders := func(state string, terminal bool, reads [][]string, check func(args []string, status int, stderr string)) {
		t.Helper()
		if terminal {
			// A step is pasted on the terminal it was printed on.
			defer cli.UseTerminal(100, 40)()
		}
		for _, args := range reads {
			status, _, stderr := run(append(slices.Clone(server), args...)...)
			check(args, status, stderr)
			for _, hint := range hintLine.FindAllStringSubmatch(stderr, -1) {
				if status, _, out := run(strings.Fields(hint[1])[1:]...); status != 0 {
					t.Errorf("%s: %v prints %q, which exits %d: %s", state, args, hint[1], status, out)
				}
			}
			for words, read := range advice {
				if !strings.Contains(stderr, words) {
					continue
				}
				if status, _, out := run(append(slices.Clone(server), read(args)...)...); status != 0 {
					t.Errorf("%s: %v advises %q, and %v exits %d: %s", state, args, words, read(args), status, out)
				}
			}
		}
	}
	readFolders("more folders than a read holds, not registered, read-only", false, [][]string{
		{"du", "wide:many/"},
		{"du", "wide:many/", "-d", "0"},
		{"du", "wide:many/", "-d", "2"},
		{"du", "wide:many/", "-o", "tsv"},
		{"du", "wide:many/", "-o", "json"},
	}, func(args []string, status int, stderr string) {
		if answers := slices.Contains(args, "0"); answers != (status == 0) {
			t.Errorf("%v exits %d: %s", args, status, stderr)
		}
	})
	readFolders("more folders than a read holds, not registered, read-only, the largest view", true, [][]string{
		{"du", "wide:many/"},
	}, func(args []string, status int, stderr string) {
		if status == 0 || !strings.Contains(stderr, "has more folders than a read holds") {
			t.Errorf("%v on a terminal exits %d: %s", args, status, stderr)
		}
	})

	// Its stored figures name the 256 largest folders of counted/: what
	// they do not answer is refused for what it is.
	readFolders("more folders than a read holds, registered and counted, read-only", false, [][]string{
		{"du", "wide:counted/"},
		{"du", "wide:counted/", "--sort", "name"},
		{"du", "wide:counted/", "-d", "2"},
		{"du", "wide:counted/", "-o", "tsv"},
	}, func(args []string, status int, stderr string) {
		switch {
		case len(args) == 2 && status != 0:
			t.Errorf("%v exits %d: %s", args, status, stderr)
		case slices.Contains(args, "name") && (status == 0 || !strings.Contains(stderr, "its stored figures name only its 256 largest folders, which cannot be put in name order")):
			t.Errorf("%v exits %d, and does not say its stored figures name the largest: %s", args, status, stderr)
		}
	})
	readFolders("more folders than a read holds, registered and counted, read-only, the largest view", true, [][]string{
		{"du", "wide:counted/"},
	}, func(args []string, status int, stderr string) {
		if status != 0 || !strings.Contains(stderr, "note: 44 more folders hold 44 files") {
			t.Errorf("%v on a terminal exits %d: %s", args, status, stderr)
		}
	})
}
