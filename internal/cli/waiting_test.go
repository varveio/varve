// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

// standInListing is the listing of standInPending on its way, as
// getInventory answers it while heldServer holds it.
const standInListing = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "running", "in_use": false, "attempt_started_at": "2026-11-20T10:00:00.000000000Z", "progress": {"entry_count": 31200, "size_bytes": 844102266880, "allocated_bytes": null, "updated_at": "2026-11-20T10:00:10.000000000Z"}}`

// heldServer is standInServer for a refresh of work: whose getInventory
// answers the listing running until release is closed, and completed
// after.
func heldServer(t *testing.T, release <-chan struct{}) *httptest.Server {
	t.Helper()
	inner := standInServer(t, refreshAnswer{202, standInPending}, standInCompleted, new(standInLog))
	address, err := url.Parse(inner.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(address)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		default:
			if r.URL.Path == "/api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, standInListing)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	return server
}

// firstWrite is a standard error that closes written at its first write,
// and keeps when that was.
type firstWrite struct {
	written chan struct{}
	at      time.Time
	text    bytes.Buffer
}

func (w *firstWrite) Write(p []byte) (int, error) {
	if w.at.IsZero() {
		w.at = time.Now()
		close(w.written)
	}

	return w.text.Write(p)
}

// TestWaitingLineFirstFrame checks that a wait shows nothing for a second,
// as swath list, then a frame of the listing's last answer, erased when
// the wait ends; and that -o json shows none.
func TestWaitingLineFirstFrame(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	stderr := &firstWrite{written: make(chan struct{})}
	server := heldServer(t, stderr.written)
	client, err := apiv1.NewClientWithResponses(server.URL + "/api/v1")
	if err != nil {
		t.Fatal(err)
	}
	pending := apiv1.Inventory{ID: "inv_d6jf8q0fctc5g3p2m7k0", Status: apiv1.InventoryStatusPending}

	s := &session{client: client, app: &app{format: formatTable, screen: screen{progress: stderr}}}
	ctx, cancel := context.WithTimeout(t.Context(), streamDeadline)
	defer cancel()
	began := time.Now()
	if _, err := s.waitInventory(ctx, pending, "work"); err != nil {
		t.Fatal(err)
	}
	if shown := stderr.at.Sub(began); shown < time.Second {
		t.Errorf("the first frame was shown after %s, want a second or more", shown)
	}
	frame := regexp.MustCompile(`^\r\x1b\[2K  listing work · 31,200 entries · 786 GiB · \d+\.\ds elapsed · 3,120 entries/s \(avg 3,120\)\r\x1b\[2K$`)
	if !frame.MatchString(stderr.text.String()) {
		t.Errorf("standard error got %q, want one frame of the running listing", stderr.text.String())
	}

	s.app.format = formatJSON
	if progress := s.listingProgress("work", began); progress.writer != nil {
		t.Errorf("-o json: the waiting line writes on %v, want nothing", progress.writer)
	}
}

// frameWrites is a standard error that keeps each write and tells wrote
// of it.
type frameWrites struct {
	mu     sync.Mutex
	writes []string
	wrote  chan struct{}
}

func (w *frameWrites) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writes = append(w.writes, string(p))
	w.mu.Unlock()
	select {
	case w.wrote <- struct{}{}:
	default:
	}

	return len(p), nil
}

// elapsedShown is the time each frame written so far shows waited.
func (w *frameWrites) elapsedShown(t *testing.T) []time.Duration {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	elapsed := regexp.MustCompile(`· (\d+\.\d)s elapsed ·`)
	var shown []time.Duration
	for _, write := range w.writes {
		match := elapsed.FindStringSubmatch(write)
		if match == nil {
			continue
		}
		d, err := time.ParseDuration(match[1] + "s")
		if err != nil {
			t.Fatal(err)
		}
		shown = append(shown, d)
	}

	return shown
}

// TestWaitingLineWhileAsking checks that the waiting line keeps its pace
// while a getInventory request is on its way: with the first request held
// unanswered, a frame is drawn, then another whose time waited is later.
func TestWaitingLineWhileAsking(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	inner := standInServer(t, refreshAnswer{202, standInPending}, standInCompleted, new(standInLog))
	address, err := url.Parse(inner.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(address)
	held := make(chan struct{})
	release := make(chan struct{})
	var holding sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		holding.Do(func() {
			close(held)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		})
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client, err := apiv1.NewClientWithResponses(server.URL + "/api/v1")
	if err != nil {
		t.Fatal(err)
	}

	stderr := &frameWrites{wrote: make(chan struct{}, 1)}
	s := &session{client: client, app: &app{format: formatTable, screen: screen{progress: stderr}}}
	ctx, cancel := context.WithTimeout(t.Context(), streamDeadline)
	defer cancel()
	pending := apiv1.Inventory{ID: "inv_d6jf8q0fctc5g3p2m7k0", Status: apiv1.InventoryStatusPending}
	ended := make(chan error, 1)
	go func() {
		_, err := s.waitInventory(ctx, pending, "work")
		ended <- err
	}()

	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal("getInventory was never asked")
	}
	for len(stderr.elapsedShown(t)) < 2 {
		select {
		case <-stderr.wrote:
		case <-ctx.Done():
			close(release)
			t.Fatalf("with getInventory held, the frames showed %v waited, want two frames", stderr.elapsedShown(t))
		}
	}
	close(release)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}

	shown := stderr.elapsedShown(t)
	if shown[0] < time.Second || shown[1] <= shown[0] {
		t.Errorf("with getInventory held, the frames showed %v waited, want a second or more, then later", shown)
	}
}

// TestWaitingLineAfterVerbose checks that with --verbose a frame due
// while the line of a request is being written follows that line, whole,
// and shows the time it is drawn, not the time it was due: the request
// is held before its line for half a second past the first frame.
func TestWaitingLineAfterVerbose(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	server := standInServer(t, refreshAnswer{202, standInPending}, standInCompleted, new(standInLog))
	client, err := apiv1.NewClientWithResponses(server.URL+"/api/v1", apiv1.WithRequestEditorFn(func(context.Context, *http.Request) error {
		<-time.After(firstFrame + 500*time.Millisecond)
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	stderr := &frameWrites{wrote: make(chan struct{}, 1)}
	(&app{}).traceRequests(client, stderr)

	s := &session{client: client, app: &app{format: formatTable, flags: globals{verbose: true}, screen: screen{progress: stderr}}}
	ctx, cancel := context.WithTimeout(t.Context(), streamDeadline)
	defer cancel()
	pending := apiv1.Inventory{ID: "inv_d6jf8q0fctc5g3p2m7k0", Status: apiv1.InventoryStatusPending}
	if _, err := s.waitInventory(ctx, pending, "work"); err != nil {
		t.Fatal(err)
	}

	got := strings.Join(stderr.writes, "")
	if !strings.HasPrefix(got, "verbose: GET /api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0\n\r\x1b[2K  starting work") {
		t.Errorf("standard error got %q, want the line of the request, then a frame", got)
	}
	// A slow answer may let a later frame be drawn too; only the first is
	// the one that was due while the line was being written.
	if shown := stderr.elapsedShown(t); len(shown) == 0 || shown[0] < firstFrame+500*time.Millisecond {
		t.Errorf("the frames showed %v waited, want the first of 1.5s or more", shown)
	}
}

// TestInventoryLineNullSize checks that the line of a completed inventory
// whose size is null prints "—" for it, with no "at least" before it.
func TestInventoryLineNullSize(t *testing.T) {
	inventory := apiv1.Inventory{
		ID:     "inv_d6jf8q0fctc5g3p2m7k0",
		Status: apiv1.InventoryStatusCompleted,
		Result: &apiv1.InventoryResult{Coverage: apiv1.CoverageTruncated, FileCount: 86},
	}

	const want = "inv_d6jf8q0fctc5g3p2m7k0 completed (at least 86 files, —)"
	if got := inventoryLine(inventory); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestInventoryLineUnreadEntriesOnly(t *testing.T) {
	unread := int64(3)
	inventory := apiv1.Inventory{
		ID:     "inv_d6jf8q0fctc5g3p2m7k0",
		Status: apiv1.InventoryStatusCompleted,
		Result: &apiv1.InventoryResult{
			Coverage:          apiv1.CoverageTruncated,
			FileCount:         86,
			UnreadEntriesOnly: &unread,
		},
	}

	const want = "inv_d6jf8q0fctc5g3p2m7k0 completed (86 files, —)"
	if got := inventoryLine(inventory); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
