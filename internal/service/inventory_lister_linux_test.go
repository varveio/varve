// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/swathlist"
)

// TestKilledListingProcessSettlesInterruptedOnTheNextOpen kills, with
// SIGKILL, the process that carries a listing once the lister it started
// runs. The lister, asked to stop when that process dies, holds on until
// it is told to exit: until then the owner lock it inherited is held, and
// a record opened reads the listing running and does not settle it. Once
// the lister has exited, the next record opened reads the inventory
// interrupted.
func TestKilledListingProcessSettlesInterruptedOnTheNextOpen(t *testing.T) {
	home, work := closedListerRecord(t)

	signals := t.TempDir()
	ready := filepath.Join(signals, "ready")
	release := filepath.Join(signals, "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })

	helper, output := startListingHelper(t, home,
		hangingListerVariable+"=1",
		readyFileVariable+"="+ready,
		releaseFileVariable+"="+release,
	)

	line, err := bufio.NewReader(output).ReadString('\n')
	id := strings.TrimSpace(line)
	if err != nil || !strings.HasPrefix(id, "inv_") {
		t.Fatalf("the helper wrote %q: %v", line, err)
	}
	waitForFile(t, ready)

	if err := helper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = helper.Wait()

	alive := openListerRecord(t, home, work)
	inventory := alive.inventory(t, id)
	owner := filepath.Join(home.InventoriesDirectory(), inventory["storage_id"].(string), id+".owner")
	if held, err := swathlist.ProbeLock(owner); err != nil || !held {
		t.Fatalf("with its supervisor killed, the lister does not hold the lock: %t, %v", held, err)
	}
	if inventory["status"] != "running" {
		t.Fatalf("while its lister lives, the listing reads %v", inventory)
	}
	if err := alive.closeRecord(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitUnheld(t, owner)

	next := openListerRecord(t, home, work)
	settled := next.inventory(t, id)
	if settled["status"] != "interrupted" || settled["finished_at"] == nil || settled["result"] != nil {
		t.Fatalf("after its process was killed, the listing reads %v", settled)
	}
}

// waitUnheld waits until no process holds the lock at path: the killed
// process's lister has exited.
func waitUnheld(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		held, err := swathlist.ProbeLock(path)
		if err != nil {
			t.Fatal(err)
		}
		if !held {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the killed process's lister still holds the inventory's lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
