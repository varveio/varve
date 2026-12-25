// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// TestUsageReadMemory measures the memory the server process takes to
// answer one read of many folders, from the request to the last byte of
// its answer: the growth of its peak resident set (VmHWM) over what it
// held before, which the Go heap, its collector's headroom and the
// encoded answer all take. It runs only where VARVE_USAGE_MEMORY says
// what to do, each step in a process of its own:
//
//	build:N/D:HOME  a record in HOME of a Bucket of N folders of one
//	                object under many/, 1,000 under counted/,
//	                registered and counted, and D under deep/ of one
//	                folder each, 2D folders two levels down
//	read:SHAPE:HOME one read of that record by a read-only server, of
//	                SHAPE: all (every child of many/, read), deep (every
//	                child of deep/, read), stored (the 256 largest of
//	                counted/), depth2 (deep/ two levels down, read) or
//	                sort (a level of many/ by size, the entries
//	                ls --sort size asks for)
//
// The usage folder limits are chosen from what it measures
// (explore.DefaultUsageFolderLimit, readOnlyUsage).
func TestUsageReadMemory(t *testing.T) {
	step, rest, _ := strings.Cut(os.Getenv("VARVE_USAGE_MEMORY"), ":")
	argument, home, _ := strings.Cut(rest, ":")
	switch step {
	case "":
		t.Skip("VARVE_USAGE_MEMORY is not set")
	case "build":
		many, deep, _ := strings.Cut(argument, "/")
		folders, err := strconv.Atoi(many)
		if err != nil {
			t.Fatal(err)
		}
		deeper, err := strconv.Atoi(deep)
		if err != nil {
			t.Fatal(err)
		}
		buildManyFolders(t, home, folders, deeper)
	case "read":
		readManyFolders(t, home, argument)
	default:
		t.Fatalf("VARVE_USAGE_MEMORY %q: want build:N:HOME or read:SHAPE:HOME", step)
	}
}

// buildManyFolders records in home the Bucket TestUsageReadMemory reads.
func buildManyFolders(t *testing.T, home string, folders, deeper int) {
	store := testobjectstore.New(t, "example-lake")
	store.SetPageSize(1000)
	size := func(folder int) int64 { return int64(1 + folder*37%1000) }
	for folder := range folders {
		store.Put(fmt.Sprintf("many/f%07d/x.dat", folder), size(folder), "STANDARD")
	}
	for folder := range 1000 {
		store.Put(fmt.Sprintf("counted/f%07d/x.dat", folder), size(folder), "STANDARD")
	}
	for folder := range deeper {
		store.Put(fmt.Sprintf("deep/f%07d/g/x.dat", folder), size(folder), "STANDARD")
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	record := bucketRecord{BucketRecord: swathtest.BucketRecord{Lister: swathtest.OpenListerRecord(t, filepath.Join(home, "home"), home, openListerBackend), Store: store}}
	body := `{"slug": "lake", "uri": "s3://example-lake", "options": {"region": "us-east-1", "endpoint_url": "` + store.URL + `", "path_style": true}, "anonymous": true, "live_listing": true}`
	if status, added := record.Lister.Serve(http.MethodPost, "/api/v1/storage", body); status != http.StatusCreated {
		t.Fatalf("add lake: %d %v", status, added)
	}
	record.Register(t, "counted/")
	status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/inventories", "{}")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	for id := swathtest.At(answer, "inventory.id").(string); ; time.Sleep(time.Second) {
		switch status := record.Lister.Inventory(t, id)["status"]; status {
		case "completed":
			record.count(t)
			return
		case "failed", "interrupted", "canceled":
			t.Fatalf("listing %s", status)
		}
	}
}

// readManyFolders answers one read of shape and logs what it took.
func readManyFolders(t *testing.T, home, shape string) {
	targets := map[string]string{
		"all":    "/api/v1/storage/lake/usage?path=many/&depth=1",
		"stored": "/api/v1/storage/lake/usage?path=counted/&depth=1",
		"depth2": "/api/v1/storage/lake/usage?path=deep/&depth=2",
		"deep":   "/api/v1/storage/lake/usage?path=deep/&depth=1",
		"sort":   "/api/v1/storage/lake/entries?path=many/&sort=size&limit=1000",
	}
	target, ok := targets[shape]
	if !ok {
		t.Fatalf("no shape %q", shape)
	}
	previous := readOnlyUsage
	readOnlyUsage = explore.UsageLimits{Rows: explore.DefaultUsageReadLimit, Folders: 10_000_000}
	t.Cleanup(func() { readOnlyUsage = previous })
	readOnly, err := OpenReadOnlyServer(t.Context(), Home(filepath.Join(home, "home")), server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })
	handler := NewAPIHandler(readOnly.backend)
	serve := func(target string) countedWriter {
		response := countedWriter{header: http.Header{}}
		handler.ServeHTTP(&response, httptest.NewRequest(http.MethodGet, target, http.NoBody))
		return response
	}

	// The first read opens the inventory, whatever it asks.
	if warm := serve("/api/v1/storage/lake/usage?path=many/f0000000/&depth=1"); warm.status != http.StatusOK {
		t.Fatalf("warm-up read = %d", warm.status)
	}
	runtime.GC()
	debug.FreeOSMemory()
	if err := os.WriteFile("/proc/self/clear_refs", []byte("5"), 0); err != nil {
		t.Skipf("the peak resident set cannot be reset: %v", err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	resident := processMemory(t, "VmRSS")
	answer := serve(target)
	peak := processMemory(t, "VmHWM")
	runtime.ReadMemStats(&after)
	if answer.status != http.StatusOK {
		t.Fatalf("%s = %d", target, answer.status)
	}
	t.Logf("%s: peak resident set %d MiB over %d MiB before; Go heap reserved %d MiB more; %d MiB allocated; answer %d bytes",
		shape, (peak-resident)>>20, resident>>20, (after.HeapSys-before.HeapSys)>>20, (after.TotalAlloc-before.TotalAlloc)>>20, answer.bytes)
}

// countedWriter is an http.ResponseWriter that keeps the status and the
// length of the body, and none of it.
type countedWriter struct {
	header http.Header
	status int
	bytes  int64
}

func (w *countedWriter) Header() http.Header { return w.header }

func (w *countedWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *countedWriter) Write(body []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	w.bytes += int64(len(body))
	return len(body), nil
}

// processMemory is the field name of /proc/self/status, in bytes.
func processMemory(t *testing.T, name string) int64 {
	t.Helper()
	status, err := os.Open("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	defer status.Close()
	lines := bufio.NewScanner(status)
	for lines.Scan() {
		if value, ok := strings.CutPrefix(lines.Text(), name+":"); ok {
			kilobytes, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(value), " kB"), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return kilobytes << 10
		}
	}
	t.Fatalf("no %s in /proc/self/status", name)
	return 0
}
