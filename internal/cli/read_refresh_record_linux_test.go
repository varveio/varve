// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
)

func TestReadRefreshPreflightKeepsRecord(t *testing.T) {
	for _, name := range []string{
		"imported", "no inventory", "live listing off", "other machine", "root",
		"live flag", "duration flag", "read-large on disk", "r2 prefix refresh", "r2 read-large",
		"selection already changed", "file", "endpoint file", "symlink", "ancestor file", "endpoint ancestor file",
		"endpoint redacted ancestor file", "endpoint older ancestor file",
	} {
		t.Run(name, func(t *testing.T) {
			record := newReadRefreshRecord(t)
			args := []string{"du", "work:data/sub", "--refresh"}
			want, recovery, offer := "", "", ""
			recoveryTarget := "work:data"
			switch name {
			case "imported":
				created := record.success("inventory", "create", "work", "-o", "json")
				var result apiv1.InventoryChangeResult
				if err := json.Unmarshal([]byte(created), &result); err != nil {
					t.Fatal(err)
				}
				// Import a separate copy of the managed listing.
				location := filepath.Join(t.TempDir(), "listing")
				if err := os.CopyFS(location, os.DirFS(*result.Inventory.Location)); err != nil {
					t.Fatal(err)
				}
				record.success("inventory", "import", "work", location)
				want = "the inventory in use was imported"
			case "no inventory":
				want = "has no inventory in use"
			case "live listing off":
				record.success("storage", "edit", "work", "--no-live-listing")
				want = "is not read live"
			case "other machine":
				record.otherMachine = true
				want = "the disk is on another machine"
			case "root":
				args[1] = "work:"
				want = "below the storage root"
			case "live flag":
				args = append(args, "--live")
				want = "without --live or --max-duration"
			case "duration flag":
				args = append(args, "--max-duration", "1s")
				want = "without --live or --max-duration"
			case "read-large on disk":
				record.success("inventory", "create", "work")
				args = []string{"summary", "work:data/sub", "--refresh", "--read-large"}
				want = "error: --read-large reads the inventory of a Bucket alone"
			case "r2 prefix refresh", "r2 read-large":
				record.success("storage", "add", "s3://lake", "--slug", "lake", "--s3-region", "auto",
					"--endpoint-url", "https://fixture.r2.cloudflarestorage.com", "--live-listing")
				record.selectedBucket = true
				args[1] = "lake:data/"
				want = "cannot write a refreshed prefix"
				offer = "  to read it live: varve du --live lake:data/\n"
				if name == "r2 read-large" {
					args = []string{"summary", "lake:data/", "--refresh", "--read-large"}
					offer = "  to read it live: varve summary --live lake:data/\n"
				}
			case "selection already changed":
				record.success("inventory", "create", "work")
				record.staleStorage = record.success("storage", "show", "work", "-o", "json")
				record.success("storage", "edit", "work", "--no-inventory")
				want = "the selected inventory is no longer in use"
			case "endpoint file":
				record.success("inventory", "create", "work")
				if err := os.WriteFile(filepath.Join(record.root, "data", "sibling"), []byte("changed file"), 0o600); err != nil {
					t.Fatal(err)
				}
				args[1] = "work:data/sibling"
				want = "--refresh needs a folder"
				recovery = "  to list the parent folder live: varve ls --live work:data\n"
			case "ancestor file", "endpoint ancestor file", "endpoint redacted ancestor file", "endpoint older ancestor file":
				record.success("inventory", "create", "work")
				path := filepath.Join(record.root, "data")
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
					t.Fatal(err)
				}
				want = "--refresh needs a folder"
				recoveryTarget = "work:"
				recovery = "  to list the parent folder live: varve ls --live work:\n"
				if name == "endpoint redacted ancestor file" || name == "endpoint older ancestor file" {
					want = "--refresh could not verify a folder"
					recovery = "  to list the Filesystem root live: varve ls --live work:\n"
				}
			case "file", "symlink":
				record.success("inventory", "create", "work")
				path := filepath.Join(record.root, "data", "sub")
				if name == "symlink" {
					if err := os.RemoveAll(path); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink("sibling", path); err != nil {
						t.Fatal(err)
					}
					want = "is a symbolic link"
				} else {
					record.replaceFolderWithFile()
					want = "--refresh needs a folder"
					recovery = "  to list the parent folder live: varve ls --live work:data\n"
				}
			}

			if strings.HasPrefix(name, "endpoint ") {
				var handler http.Handler = record
				switch name {
				case "endpoint redacted ancestor file":
					t.Setenv("VARVE_TOKEN_FILE", "")
					t.Setenv("VARVE_TOKEN", "data")
				case "endpoint older ancestor file":
					handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/entries") &&
							r.URL.Query().Get("source") == "live" && r.URL.Query().Get("path") == "data/sub" {
							// The round 3 server reported apparent absence behind a file.
							w.Header().Set("Content-Type", "application/json")
							w.WriteHeader(http.StatusBadRequest)
							_, _ = io.WriteString(w, `{"error":{"code":"INVALID_PATH","message":"selected path does not exist","details":{"path":"data/sub"},"request_id":null}}`)
							return
						}
						record.ServeHTTP(w, r)
					})
				}
				server := httptest.NewServer(handler)
				t.Cleanup(server.Close)
				t.Setenv("VARVE_ENDPOINT", server.URL)
			}

			before := record.bytes()
			exit, stdout, stderr := record.run(args...)
			if record.bytes() != before {
				t.Errorf("record bytes changed after refusal")
			}
			if calls := record.refreshCalls.Load(); calls != 0 {
				t.Errorf("sent %d refreshPath calls, want zero", calls)
			}
			if exit != 1 || stdout != "" || !strings.Contains(stderr, want) {
				t.Errorf("exit %d, stdout %q, stderr %q, want refusal containing %q", exit, stdout, stderr, want)
			}
			if offer != "" && !strings.HasSuffix(stderr, offer) {
				t.Errorf("stderr %q, want the offer %q", stderr, offer)
			}
			if recovery != "" {
				if !strings.HasSuffix(stderr, recovery) {
					t.Errorf("stderr %q, want recovery %q", stderr, recovery)
				}
				record.success("ls", "--live", recoveryTarget)
			}
		})
	}
}

func TestReadRefreshEndpointAllowsVerifiedMissingFolder(t *testing.T) {
	record := newReadRefreshRecord(t)
	record.success("inventory", "create", "work")
	if err := os.RemoveAll(filepath.Join(record.root, "data", "sub")); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(record)
	t.Cleanup(server.Close)
	t.Setenv("VARVE_ENDPOINT", server.URL)

	_, _, stderr := record.run("du", "work:data/sub", "--refresh")
	if calls := record.refreshCalls.Load(); calls != 1 {
		t.Errorf("sent %d refreshPath calls, want one for a missing folder. Stderr: %s", calls, stderr)
	}
}

func TestReadRefreshReportsSavedMeasurement(t *testing.T) {
	record := newReadRefreshRecord(t)
	record.success("inventory", "create", "work")
	if err := os.WriteFile(filepath.Join(record.root, "data", "sub", "new"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}

	record.beforeRefresh = func() {
		record.success("storage", "edit", "work", "--no-inventory")
	}
	exit, stdout, stderr := record.run("du", "work:data/sub", "--refresh")

	shown := record.success("show", "work:data/sub", "-o", "json")
	var path apiv1.Path
	if err := json.Unmarshal([]byte(shown), &path); err != nil {
		t.Fatal(err)
	}
	if path.Observation == nil || path.Observation.Source != apiv1.SourceLive || path.Observation.InventoryID != nil ||
		path.Observation.Subtree == nil || path.Observation.Subtree.FileCount != 2 {
		t.Fatalf("saved observation = %+v, want the live two-file measurement alone", path.Observation)
	}

	const want = "error: the path was measured and its measurement saved, but the inventory in use was not updated\n" +
		"  to read it live: varve du --live work:data/sub\n"
	if exit != 1 || stdout != "" || stderr != want {
		t.Errorf("exit %d, stdout %q, stderr %q, want exit 1, no figures and %q", exit, stdout, stderr, want)
	}
}

func TestReadRefreshFileReceiptSuggestsParent(t *testing.T) {
	record := newReadRefreshRecord(t)
	record.success("inventory", "create", "work")
	record.beforeRefresh = func() {
		record.replaceFolderWithFile()
		record.success("storage", "edit", "work", "--no-inventory")
	}

	exit, stdout, stderr := record.run("du", "work:data/sub", "--refresh")
	const want = "error: the path was measured and its measurement saved, but the inventory in use was not updated\n" +
		"  to list the parent folder live: varve ls --live work:data\n"
	if exit != 1 || stdout != "" || stderr != want {
		t.Errorf("exit %d, stdout %q, stderr %q, want exit 1, no figures and %q", exit, stdout, stderr, want)
	}
	record.success("ls", "--live", "work:data")
}

func TestInventoryAgeKeepsNonFolderRecovery(t *testing.T) {
	record := newReadRefreshRecord(t)
	record.success("inventory", "create", "work")
	record.replaceFolderWithFile()

	exit, stdout, stderr := record.runStaleLs()
	const want = "note: the inventory is at least 7 days old\n  to take an inventory: varve inventory create work\n"
	if exit != 0 || !strings.Contains(stdout, " · 8d ago") || !strings.HasSuffix(stderr, want) {
		t.Errorf("exit %d, stdout %q, stderr %q, want an eight-day-old listing and %q", exit, stdout, stderr, want)
	}
}

func TestInventoryAgeEndpointReadsOnlyInventory(t *testing.T) {
	record := newReadRefreshRecord(t)
	record.success("inventory", "create", "work")

	var mu sync.Mutex
	var queries []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/entries") {
			mu.Lock()
			queries = append(queries, r.URL.RawQuery)
			mu.Unlock()
		}
		record.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	t.Setenv("VARVE_ENDPOINT", server.URL)

	exit, stdout, stderr := record.runStaleLs()
	if exit != 0 || !strings.Contains(stdout, " · 8d ago") ||
		!strings.Contains(stderr, "note: the inventory is at least 7 days old") {
		t.Fatalf("exit %d, stdout %q, stderr %q, want an eight-day-old listing and its note", exit, stdout, stderr)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 1 || strings.Contains(queries[0], "source=") {
		t.Errorf("GET /entries queries = %q, want exactly one without source", queries)
	}
}

func (record *readRefreshRecord) runStaleLs() (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := &app{
		read:   record.connect,
		now:    func() time.Time { return time.Now().Add(8 * 24 * time.Hour) },
		screen: screen{sameTerminal: true},
	}
	root := &cobra.Command{Use: "varve", SilenceErrors: true, SilenceUsage: true,
		PersistentPreRunE: func(command *cobra.Command, _ []string) error { return a.prepare(command) }}
	a.flags.add(root)
	root.AddCommand(a.newLs())
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	exit := Run(record.t.Context(), root, []string{"ls", "work:data/sub"})
	return exit, stdout.String(), stderr.String()
}

func (record *readRefreshRecord) replaceFolderWithFile() {
	record.t.Helper()
	path := filepath.Join(record.root, "data", "sub")
	if err := os.RemoveAll(path); err != nil {
		record.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
		record.t.Fatal(err)
	}
}

type readRefreshRecord struct {
	t              *testing.T
	root           string
	home           service.Home
	handler        http.Handler
	otherMachine   bool
	selectedBucket bool
	staleStorage   string
	refreshCalls   atomic.Int32
	beforeRefresh  func()
}

func newReadRefreshRecord(t *testing.T) *readRefreshRecord {
	t.Helper()
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("NO_COLOR", "1")

	root := t.TempDir()
	t.Cleanup(localfs.UseMountLocator(func(context.Context, string) (mounts.Location, error) {
		return mounts.Location{Point: root}, nil
	}))
	folder := filepath.Join(root, "data", "sub")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(folder, "old"), filepath.Join(root, "data", "sibling")} {
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	home := service.Home(t.TempDir())
	backend, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })

	record := &readRefreshRecord{t: t, root: root, home: home, handler: service.NewAPIHandler(backend)}
	record.success("storage", "add", root, "--slug", "work")
	record.success("register", "work:data/sub", "--no-refresh")
	record.success("register", "work:data/sibling", "--no-refresh")
	return record
}

func (record *readRefreshRecord) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/path/refresh") {
		record.refreshCalls.Add(1)
		if record.selectedBucket {
			record.t.Error("refreshPath must not contact the Bucket")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if record.beforeRefresh != nil {
			record.beforeRefresh()
		}
	}
	if record.otherMachine && r.URL.Path == "/api/v1/record" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"own_machine":null}`)
		return
	}
	if record.staleStorage != "" && r.Method == http.MethodGet && r.URL.Path == "/api/v1/storage/work" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, record.staleStorage)
		return
	}
	if record.selectedBucket && r.URL.Path == "/api/v1/storage/lake" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"bk_d6jc2s8fctc5g3p2m7g0","slug":"lake","kind":"bucket","protocol":"s3","live_listing":true,
			"inventory_id":"`+standInInventoryID+`","settings":{"bucket":"lake","region":"auto","endpoint_url":"https://fixture.r2.cloudflarestorage.com"}}`)
		return
	}

	record.handler.ServeHTTP(w, r)
}

func (record *readRefreshRecord) connect(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
	client, err := apiclient.Local(record)
	return client, func() error { return nil }, err
}

func (record *readRefreshRecord) run(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	root := New(record.connect, record.connect, &stdout, &stderr, BuildInfo{}, Runners{})
	exit := Run(record.t.Context(), root, args)
	return exit, stdout.String(), stderr.String()
}

func (record *readRefreshRecord) success(args ...string) string {
	record.t.Helper()
	exit, stdout, stderr := record.run(args...)
	if exit != 0 {
		record.t.Fatalf("%v exited %d: %s", args, exit, stderr)
	}
	return stdout
}

func (record *readRefreshRecord) bytes() [2]string {
	record.t.Helper()
	// The open record can hold committed changes in its WAL.
	path := record.home.DatabasePath()
	var contents [2]string
	for i, name := range []string{path, path + "-wal"} {
		data, err := os.ReadFile(name)
		if err != nil && (i == 0 || !os.IsNotExist(err)) {
			record.t.Fatal(err)
		}
		contents[i] = string(data)
	}
	return contents
}
