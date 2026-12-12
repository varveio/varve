// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package cli

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
)

func TestLiveDuProgressOnTerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "sample"), []byte("sample"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, _ string) (mounts.Location, error) {
		return mounts.Location{Point: work}, nil
	}))

	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(t.TempDir()), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer closeRecord()

	handler := service.NewAPIHandler(backend)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	held := make(chan struct{})
	var first sync.Once
	local := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		original := r.Context()
		ctx := storage.WithLiveProgress(original, func(update storage.LiveProgress) {
			storage.ReportLiveProgress(original, update)
			if update.Entries > 0 {
				first.Do(func() {
					close(held)
					time.Sleep(2 * time.Second) // Advance the listing clock before releasing the walk.
				})
				<-release
			}
		})
		handler.ServeHTTP(w, r.WithContext(ctx))
	})
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(local)
		return client, func() error { return nil }, err
	}

	root := New(connect, connect, &bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}, Runners{})
	if exit := Run(t.Context(), root, []string{"storage", "add", work, "--slug", "work", "--no-refresh"}); exit != 0 {
		t.Fatalf("storage add exited %d", exit)
	}

	terminal := openTerminal(t)
	root = New(connect, connect, terminal.tty, terminal.tty, BuildInfo{}, Runners{})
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
