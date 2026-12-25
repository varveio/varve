// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package cli

import (
	"bytes"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// TestLiveDuProgressOnTerminal runs du of a Filesystem with no inventory
// through the local client, on a terminal: while the live read is held,
// the terminal shows the entries and the size the read reported in
// process, at a rate; once it answers, the line is erased before the
// answer, and one note offers an inventory. The command runs in a synctest
// bubble: the stand-in's sleep moves the bubble's clock two seconds, which
// draws a frame with a rate and makes the read slow enough for the note,
// and takes no time.
func TestLiveDuProgressOnTerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	const work = `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem", "live_listing": true, "inventory_id": null, "filesystem": {"path": "/mnt/work", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	const usage = "GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/usage"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":       {ok(`{"own_machine": ` + standInMachine + `, "server": {"read_only": false, "features": []}}`)},
		"GET /api/v1/storage/work": {ok(work)},
		usage: {ok(`{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "", "kind": "directory", "coverage": "full", "inventory_id": null, "observed_at": "2000-01-01T00:00:02.000000000Z", ` +
			`"subtree": {"allocated_bytes": 8192, "file_count": 1, "size_bytes": 6, "unmeasured_entries": 0, "unsized_files": 0}, "direct": {"allocated_bytes": 4096, "file_count": 1, "size_bytes": 6, "unmeasured_entries": 0, "unsized_files": 0}, "children": [], "classes": [], "registered": []}`)},
	})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	held := make(chan struct{})
	connect := connectHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path == usage {
			storage.ReportLiveProgress(r.Context(), storage.LiveProgress{Phase: "listing", Entries: 1, Bytes: 6})
			close(held)
			time.Sleep(2 * time.Second) // the bubble's clock
			<-release
		}
		server.Config.Handler.ServeHTTP(w, r)
	}))

	terminal := openTerminal(t)
	root := New(connect, connect, terminal.tty, terminal.tty, BuildInfo{}, Runners{})
	ended := make(chan int, 1)
	go func() {
		var exit int
		synctest.Test(t, func(t *testing.T) { exit = Run(t.Context(), root, []string{"du", "work:", "-d", "0"}) })
		ended <- exit
	}()

	select {
	case <-held:
	case exit := <-ended:
		t.Fatalf("du exited %d before the walk hold", exit)
	case <-time.After(streamDeadline):
		t.Fatal("walk never reached the hold")
	}

	if err := terminal.master.SetReadDeadline(time.Now().Add(streamDeadline)); err != nil {
		t.Fatal(err)
	}
	var shown []byte
	buffer := make([]byte, 4096)
	const frame = "listing · 1 entry · 6 B · "
	for !bytes.Contains(shown, []byte("entries/s")) {
		n, err := terminal.master.Read(buffer)
		shown = append(shown, buffer[:n]...)
		if err != nil {
			t.Fatalf("terminal output %q before progress: %v", shown, err)
		}
	}
	if !bytes.Contains(shown, []byte(frame)) || bytes.Contains(shown, []byte("Listed live")) {
		t.Errorf("terminal while walk was held = %q, want entry and size progress before the answer", shown)
	}
	t.Logf("mid-walk terminal: %q", shown)
	unblock()
	select {
	case exit := <-ended:
		if exit != 0 {
			t.Errorf("du exited %d", exit)
		}
	case <-time.After(streamDeadline):
		t.Fatal("du did not finish after releasing the walk")
	}

	final := terminal.written(t)
	if !strings.Contains(final, eraseLine+"Listed live") || strings.Count(final, "an inventory makes exploring work faster") != 1 {
		t.Errorf("terminal after release = %q, want progress erased before answer and one reminder", final)
	}
}
