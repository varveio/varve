// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bufio"
	"context"
	"database/sql"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/swathtest"
)

// TestAListingWhoseProcessWasKilledWhileTheProviderHangsIsNotActive kills,
// with SIGKILL, the process that carries a Bucket's listing while the
// provider holds the lister's first request. The lister is asked to stop
// when that process dies, and exits. Another record then reads the
// inventory interrupted, lists the Bucket anew instead of joining a dead
// listing, and is refused the storage's removal for the inventories it has,
// not for a listing on its way: none of them meets it as active.
func TestAListingWhoseProcessWasKilledWhileTheProviderHangsIsNotActive(t *testing.T) {
	provider := newHeldS3(t)
	record := newListerRecord(t)
	record.addHeldBucket(t, provider)
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}

	helper, output := startListingHelper(t, record.home, listingHelperBucketVariable+"=slow")

	id := helperInventory(t, output)
	waitClosed(t, provider.asked)
	if err := helper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = helper.Wait()

	other := openListerRecord(t, record.home, record.work)
	storageID := other.Inventory(t, id)["storage_id"].(string)
	waitUnheld(t, filepath.Join(record.home.InventoriesDirectory(), storageID, id+".owner"))

	status, page := other.serve(http.MethodGet, "/api/v1/inventories?storage=slow", "")
	items, _ := page["items"].([]any)
	if status != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["status"] != "interrupted" {
		t.Fatalf("listInventories after the kill = %d %v", status, page)
	}
	status, answer := other.serve(http.MethodPost, "/api/v1/storage/slow/inventories", `{"anonymous": true}`)
	if status != http.StatusCreated || answer["inventory"].(map[string]any)["id"] == id {
		t.Fatalf("createInventory after the kill = %d %v", status, answer)
	}
	newer := answer["inventory"].(map[string]any)["id"].(string)
	if status, canceling := other.attempt(t, newer, "cancel"); status != http.StatusOK {
		t.Fatalf("cancelInventory of the new listing = %d %v", status, canceling)
	}
	other.WaitFor(t, newer, "canceled")
	status, refused := other.serve(http.MethodDelete, "/api/v1/storage/slow", "")
	swathtest.WantError(t, "deleteStorage after the kill", status, refused, http.StatusConflict, "STORAGE_NOT_EMPTY", map[string]any{"inventory_count": 2.0})
}

// TestClosingIsBoundedWhenASettlementHangs closes, through the function
// OpenBackend returns, a record whose stopped listing cannot be settled:
// writing its outcome waits on another connection that holds the record's
// write lock. The
// close returns within its bound and names the listing, which nothing has
// published: another record reads it running while this process still
// holds it, and interrupted once it has let go.
func TestClosingIsBoundedWhenASettlementHangs(t *testing.T) {
	stop, settle := listingStopAllowance, listingSettleAllowance
	listingStopAllowance, listingSettleAllowance = 200*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { listingStopAllowance, listingSettleAllowance = stop, settle })
	t.Setenv(hangingListerVariable, "1")
	record := newListerRecord(t)
	id := record.startListing(t)
	storageID := record.Inventory(t, id)["storage_id"].(string)
	release := holdRecordWrites(t, record.home)

	closed := make(chan error, 1)
	go func() { closed <- record.closeRecord() }()
	var err error
	select {
	case err = <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("closing the record did not return within 5s of a 500ms bound")
	}
	if err == nil || !strings.Contains(err.Error(), id) {
		t.Fatalf("closing the record = %v, want an error naming %s", err, id)
	}

	other := openListerRecord(t, record.home, record.work)
	if held := other.Inventory(t, id); held["status"] != "running" {
		t.Fatalf("while this process holds it, the listing reads %v", held)
	}
	release()
	waitUnheld(t, filepath.Join(record.home.InventoriesDirectory(), storageID, id+".owner"))
	if settled := other.Inventory(t, id); settled["status"] != "interrupted" {
		t.Fatalf("once this process has let go, the listing reads %v", settled)
	}
}

// holdRecordWrites takes the write lock of the record in home on a
// connection of its own, so that every write waits on it, up to the
// record's busy timeout. release gives it back; it is also given back when
// the test ends.
func holdRecordWrites(t *testing.T, home Home) (release func()) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+home.DatabasePath()+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
			_ = conn.Close()
			_ = db.Close()
		})
	}
	t.Cleanup(release)
	return release
}

// TestAListerWhoseCarrierWasKilledExitsWithinTheAllowance kills, with
// SIGKILL, the process that carries a listing whose lister ignores
// SIGTERM. The lister holds the owner lock while it lives, and exits once
// the stop allowance has passed after its carrier ended. A cancel asked
// for through another record meanwhile, which no process is left to read,
// is then settled: the inventory ends canceled.
func TestAListerWhoseCarrierWasKilledExitsWithinTheAllowance(t *testing.T) {
	home, work := closedListerRecord(t)

	ready := filepath.Join(t.TempDir(), "ready")
	helper, output := startListingHelper(t, home,
		deafListerVariable+"=1",
		readyFileVariable+"="+ready,
		stopAllowanceVariable+"=500ms",
	)

	id := helperInventory(t, output)
	waitForFile(t, ready)
	if err := helper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = helper.Wait()

	other := openListerRecord(t, home, work)
	status, answer := other.attempt(t, id, "cancel")
	canceling := inventoryFromChange(t, status, answer, true)
	if canceling["status"] != "canceling" {
		t.Fatalf("cancelInventory with the carrier dead and its lister alive = %d %v", status, canceling)
	}
	storageID := other.Inventory(t, id)["storage_id"].(string)
	waitUnheld(t, filepath.Join(home.InventoriesDirectory(), storageID, id+".owner"))
	if ended := other.Inventory(t, id); ended["status"] != "canceled" {
		t.Fatalf("once the lister has exited, the listing reads %v", ended)
	}
}

// helperInventory is the inventory ID the listing helper writes on its
// first line of output, within 15s.
func helperInventory(t *testing.T, output io.Reader) string {
	t.Helper()
	type read struct {
		line string
		err  error
	}
	lines := make(chan read, 1)
	go func() {
		line, err := bufio.NewReader(output).ReadString('\n')
		lines <- read{line, err}
	}()

	select {
	case got := <-lines:
		id := strings.TrimSpace(got.line)
		if got.err != nil || !strings.HasPrefix(id, "inv_") {
			t.Fatalf("the helper wrote %q: %v", got.line, got.err)
		}
		return id
	case <-time.After(15 * time.Second):
		t.Fatal("the helper wrote no inventory within 15s")
		return ""
	}
}

func closedListerRecord(t *testing.T) (Home, string) {
	t.Helper()
	work := t.TempDir()
	home := Home(filepath.Join(t.TempDir(), "home"))
	first := openListerRecord(t, home, work)
	if err := first.closeRecord(); err != nil {
		t.Fatal(err)
	}
	return home, work
}

func startListingHelper(t *testing.T, home Home, env ...string) (*exec.Cmd, io.ReadCloser) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := exec.Command(executable, "-test.run=^$")
	helper.Env = append(os.Environ(), listingHelperVariable+"="+string(home))
	helper.Env = append(helper.Env, env...)
	output, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = helper.Process.Kill(); _ = helper.Wait() })
	return helper, output
}
