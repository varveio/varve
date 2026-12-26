// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// ignoringCaseSpellTop behaves like localfs.SpellTop on a case-insensitive
// disk, opening root before checking its mount and marker so any swap at root
// during the check leaves the walk on the accepted directory.
func ignoringCaseSpellTop(disk localfs.MarkerDisk) func(ctx context.Context, root string, accept func(storage.TopMarker) bool, path string) string {
	return func(ctx context.Context, root string, accept func(storage.TopMarker) bool, path string) string {
		dir, err := os.Open(root)
		if err != nil {
			return path
		}
		defer dir.Close()

		top, err := disk.ReadTop(ctx, root)
		if err != nil || !accept(top) {
			return path
		}
		entries, err := dir.ReadDir(-1)
		if err != nil {
			return path
		}
		parts := strings.Split(path, "/")
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), parts[0]) {
				parts[0] = entry.Name()
				break
			}
		}
		return strings.Join(parts, "/")
	}
}

// TestVarveMachineSpellsFromTheDiskItChecked puts another disk at the
// Filesystem's path while the first is looked at: it gives no spelling. A disk
// that does not answer within two seconds leaves the path as typed, and the
// command goes on.
func TestVarveMachineSpellsFromTheDiskItChecked(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	if err := os.Mkdir(filepath.Join(disks[0], "lAb"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"machine", "add", "far"},
		{"storage", "add", disks[1], "--machine", "far", "--slug", "remote", "--write-marker"},
	} {
		if run := runAgainstOn(t, h, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	other, err := os.ReadFile(filepath.Join(disks[1], localfs.MarkerName))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}

	// While work's top is looked at, another disk takes its place: its own
	// folder Lab, and another Filesystem's marker.
	var swap, stall atomic.Bool
	h.locateMount = func(ctx context.Context, directory string) (mounts.Location, error) {
		if directory == disks[0] && swap.CompareAndSwap(true, false) {
			if err := os.Rename(disks[0], disks[0]+".old"); err == nil {
				_ = os.MkdirAll(filepath.Join(disks[0], "Lab"), 0o755)
				_ = os.WriteFile(filepath.Join(disks[0], localfs.MarkerName), other, 0o644)
			}
		}
		if directory == disks[0] && stall.Load() {
			select {
			case <-ctx.Done():
			case <-time.After(4 * time.Second):
			}
		}
		for index, disk := range disks {
			if relative, err := filepath.Rel(disk, directory); err == nil && !strings.HasPrefix(relative, "..") {
				return mounts.Location{Point: disk, Path: strings.TrimPrefix(filepath.ToSlash(relative), "."), Mount: "disk" + string(rune('0'+index))}, nil
			}
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}

	swapHost := h
	swapHost.spellTop = ignoringCaseSpellTop(swapHost.markerDisk())
	swap.Store(true)
	if run := runAgainstOn(t, swapHost, listener, "register", "work:LAB", "--no-refresh"); run.exit != 0 || !strings.Contains(run.stdout, "work:lAb") {
		t.Errorf("register work:LAB while another disk took work's place = %+v, want work:lAb, as the disk checked spells it", run)
	}

	if err := os.RemoveAll(disks[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(disks[0]+".old", disks[0]); err != nil {
		t.Fatal(err)
	}
	stall.Store(true)
	start := time.Now()
	run := runAgainstOn(t, h, listener, "register", "work:LAB/Deep", "--no-refresh")
	if elapsed := time.Since(start); run.exit != 0 || !strings.Contains(run.stdout, "work:LAB/Deep") || elapsed > 3500*time.Millisecond {
		t.Errorf("register work:LAB/Deep while work's disk does not answer = %+v after %s, want it as typed within the spelling's two seconds", run, elapsed)
	}
}

// TestVarveMachineSpellsOnlyByItsDisk checks that a disk put in place of the
// Filesystem's, with another Filesystem's marker, leaves the path as typed.
func TestVarveMachineSpellsOnlyByItsDisk(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	for _, folder := range []string{"atlas", "lab"} {
		if err := os.Mkdir(filepath.Join(disks[0], folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"machine", "add", "far"},
		{"storage", "add", disks[1], "--machine", "far", "--slug", "remote", "--write-marker"},
	} {
		if run := runAgainstOn(t, h, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}

	h.spellTop = ignoringCaseSpellTop(h.markerDisk())
	if run := runAgainstOn(t, h, listener, "register", "work:ATLAS", "--no-refresh"); run.exit != 0 || !strings.Contains(run.stdout, "work:atlas") {
		t.Errorf("register work:ATLAS on work's disk = %+v, want work:atlas", run)
	}
	other, err := os.ReadFile(filepath.Join(disks[1], localfs.MarkerName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disks[0], localfs.MarkerName), other, 0o644); err != nil {
		t.Fatal(err)
	}
	if run := runAgainstOn(t, h, listener, "register", "work:LAB", "--no-refresh"); run.exit != 0 || !strings.Contains(run.stdout, "work:LAB") {
		t.Errorf("register work:LAB on a disk with another Filesystem's marker = %+v, want work:LAB as typed", run)
	}
}
