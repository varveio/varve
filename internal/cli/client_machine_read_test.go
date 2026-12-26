// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
)

// requireMarker passes every request on and answers each Filesystem as one
// that requires its marker.
func requireMarker(w http.ResponseWriter, r *http.Request, forward http.Handler) {
	forwardEdited(w, r, forward, func(body []byte) []byte {
		return bytes.ReplaceAll(body, []byte(`"marker_required":false`), []byte(`"marker_required":true`))
	})
}

// TestVarveMachineStorageAddMeasuresOnlyAsRecorded checks that storage add
// takes no first measurement on a disk without the marker that addStorage's
// answer requires.
func TestVarveMachineStorageAddMeasuresOnlyAsRecorded(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lab, "a.bin"), make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}

	front, _ := proxied(t, listener, requireMarker)
	added := runAgainstOn(t, h, front, "storage", "add", lab, "-o", "json")
	registration := decoded[apiv1.CreateStorageResult](t, added).RegistrationResult
	if added.exit != 0 || registration == nil || registration.Registration == nil || registration.Registration.Observation != nil ||
		registration.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped {
		t.Errorf("storage add of a folder of a disk that requires its marker = %+v, want lab registered unmeasured", added)
	}
}

// TestVarveMachineRefusesByWhatItFound checks that a refusal gives what the
// one look at the disk's top found, whatever happens to the marker after. A
// read during which the top changed is refused by what it changed to.
func TestVarveMachineRefusesByWhatItFound(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	if err := os.Mkdir(filepath.Join(disks[0], "atlas"), 0o755); err != nil {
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
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}
	if run := runAgainstOn(t, h, listener, "register", "work:atlas", "--no-refresh"); run.exit != 0 {
		t.Fatalf("register = %+v", run)
	}
	other, err := os.ReadFile(filepath.Join(disks[1], localfs.MarkerName))
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(disks[0], localfs.MarkerName)

	// After the first look at work's top, its marker goes, or appears.
	var looks atomic.Int32
	change := func() {}
	h.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
		for index, disk := range disks {
			if relative, err := filepath.Rel(disk, directory); err == nil && !strings.HasPrefix(relative, "..") {
				if index == 0 && relative == "." && looks.Add(1) == 2 {
					change()
				}
				return mounts.Location{Point: disk, Path: strings.TrimPrefix(filepath.ToSlash(relative), "."), Mount: "disk" + string(rune('0'+index))}, nil
			}
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}

	if err := os.WriteFile(marker, other, 0o644); err != nil {
		t.Fatal(err)
	}
	looks.Store(0)
	change = func() { _ = os.Remove(marker) }
	refreshed := runAgainstOn(t, h, listener, "machine", "refresh", "-o", "json")
	var items apiv1.MachineRefresh
	if err := json.Unmarshal([]byte(refreshed.stdout), &items); err != nil || len(items.Items) != 1 || items.Items[0].Error == nil ||
		items.Items[0].Error.Details["reason"] != "marker_mismatch" {
		t.Errorf("machine refresh of a disk with another Filesystem's marker, removed after the look = %+v: %v", refreshed, err)
	}

	_ = os.Remove(marker)
	looks.Store(0)
	change = func() { _ = os.WriteFile(marker, other, 0o644) }
	appeared := runAgainstOn(t, h, listener, "machine", "refresh")
	if appeared.exit != 1 || !strings.Contains(appeared.stdout, "work: error: work cannot be reached: its disk at "+disks[0]+" changed while it was read") {
		t.Errorf("machine refresh while another Filesystem's marker appeared = %+v", appeared)
	}
	// Another Filesystem's marker appears once the read of work:atlas is
	// planned: the read is not published.
	_ = os.Remove(marker)
	change = func() {}
	appear, began := afterBegin(func() {
		if err := os.WriteFile(marker, other, 0o644); err != nil {
			t.Error(err)
		}
	})
	front, log := proxied(t, listener, appear)
	read := runAgainstOn(t, h, front, "refresh", "work:atlas", "-o", "json")
	if read.exit != 1 || !strings.Contains(read.stderr, `"reason": "marker_mismatch"`) || !began.Load() || completed(log.take()) {
		t.Errorf("refresh while another Filesystem's marker appeared after its plan = %+v, planned %v, want marker_mismatch and no completion", read, began.Load())
	}
}

// TestVarveMachineFirstMeasurementKeepsItsRequestID keeps the request ID of a
// refusal of the first measurement that storage add takes.
func TestVarveMachineFirstMeasurementKeepsItsRequestID(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	refuse := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/path/refresh/begin") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error": {"code": "PATH_REFRESH_CONFLICT", "message": "a refresh is running", "details": {}, "request_id": "req-7"}}`))
			return
		}
		forward.ServeHTTP(w, r)
	}
	front, _ := proxied(t, listener, refuse)
	added := runAgainstOn(t, h, front, "storage", "add", lab, "--slug", "work", "-o", "json")
	registration := decoded[apiv1.CreateStorageResult](t, added).RegistrationResult
	if registration == nil || registration.Refresh.Error == nil || registration.Refresh.Error.RequestID == nil || *registration.Refresh.Error.RequestID != "req-7" {
		t.Errorf("storage add whose first measurement was refused = %+v, want its request ID", added)
	}
}

// TestVarveMachineRecoveryStepsThatWork checks that a file of the named
// machine's disk gets no step that lists it live. A path on a machine named by
// an ID that is not recorded gets no step that adds its disk.
func TestVarveMachineRecoveryStepsThatWork(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("TMPDIR", t.TempDir())
	if err := os.WriteFile(filepath.Join(disks[0], "file.bin"), make([]byte, 10), 0o644); err != nil {
		t.Fatal(err)
	}
	lab := filepath.Join(disks[1], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	for _, args := range [][]string{
		{"storage", "add", disks[0], "--slug", "work"},
		{"inventory", "create", "work"},
	} {
		if run := runAgainstOn(t, h, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	file := runAgainstOn(t, h, listener, "du", "work:file.bin", "--refresh")
	if file.exit != 1 || strings.Contains(file.stderr, "--live") || !strings.Contains(file.stderr, "varve inventory create work") {
		t.Errorf("du --refresh of a file of a disk of this machine = %+v, want no live read", file)
	}

	t.Chdir(disks[1])
	t.Setenv(machineVariable, "mch_d6jc2rofctc5g3p2m7f0")
	byID := runAgainstOn(t, h, listener, "show", "./lab")
	if byID.exit != 1 || strings.Contains(byID.stderr, "storage add") || !strings.Contains(byID.stderr, "varve machine list") {
		t.Errorf("show ./lab on a machine ID not recorded = %+v, want no step that adds its disk", byID)
	}
}

// TestVarveMachineReadsItsDisksHere reads a disk without a marker here: a
// first measurement, a refresh and an inventory. A live read, and a marker
// written by the server, are refused in words that say it is not done yet.
func TestVarveMachineReadsItsDisksHere(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("VARVE_PATH_MAP", "")
	atlas := filepath.Join(disks[0], "atlas")
	if err := os.Mkdir(atlas, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(atlas, "a.bin"), make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "machine", "edit", "--slug", "devbox"); run.exit != 0 {
		t.Fatalf("machine edit = %+v", run)
	}
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}

	registered := runAgainstOn(t, h, listener, "register", atlas, "-o", "json")
	if registered.exit != 0 || !strings.Contains(registered.stdout, `"file_count": 1`) {
		t.Errorf("register %s = %+v, want its first measurement of one file", atlas, registered)
	}
	if refreshed := runAgainstOn(t, h, listener, "refresh", atlas); refreshed.exit != 0 {
		t.Errorf("refresh %s = %+v", atlas, refreshed)
	}
	if listed := runAgainstOn(t, h, listener, "inventory", "create", "work"); listed.exit != 0 {
		t.Errorf("inventory create work = %+v", listed)
	}

	live := runAgainstOn(t, h, listener, "ls", "--live", "work:")
	if live.exit != 1 || !strings.Contains(live.stderr, "work is a disk of this machine, which varve does not read live through a server yet") {
		t.Errorf("ls --live work: = %+v", live)
	}
	marker := runAgainstOn(t, h, listener, "storage", "write-marker", "work")
	if marker.exit != 1 || !strings.Contains(marker.stderr, "the server does not write the marker of work, a disk of this machine") ||
		!strings.Contains(marker.stderr, "varve storage add "+disks[0]+" --mount-only --write-marker") {
		t.Errorf("storage write-marker work = %+v", marker)
	}

	t.Setenv(machineVariable, "elsewhere")
	if run := runAgainstOn(t, h, listener, "machine", "edit", "--slug", "elsewhere"); run.exit != 0 {
		t.Fatalf("machine edit = %+v", run)
	}
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[1], "--slug", "gone"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "register", "gone:x", "--no-refresh"); run.exit != 0 {
		t.Fatalf("register gone:x = %+v", run)
	}
	t.Setenv(machineVariable, "elsewhere")
	if err := os.Remove(disks[1]); err != nil {
		t.Fatal(err)
	}
	missing := runAgainstOn(t, h, listener, "refresh", "gone:x")
	if missing.exit != 1 || !strings.Contains(missing.stderr, "is not the top of a mount") {
		t.Errorf("refresh of a disk not here = %+v", missing)
	}
}

// TestVarveMachineRefreshListsItsDisksHere checks that machine refresh lists
// each disk here and sends the listings, one item each in slug order. A disk
// not found is an item with its error, and the command exits 1. --no-wait is
// refused.
func TestVarveMachineRefreshListsItsDisksHere(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	if err := os.WriteFile(filepath.Join(disks[0], "a.bin"), make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	for index, slug := range []string{"zeta", "alpha"} {
		if run := runAgainstOn(t, h, listener, "storage", "add", disks[index], "--slug", slug); run.exit != 0 {
			t.Fatalf("storage add %s = %+v", slug, run)
		}
	}

	refused := runAgainstOn(t, h, listener, "machine", "refresh", "--no-wait")
	if refused.exit != 1 || !strings.Contains(refused.stderr, "--no-wait cannot leave the listings to the server") {
		t.Errorf("machine refresh --no-wait = %+v", refused)
	}

	run := runAgainstOn(t, h, listener, "machine", "refresh", "-o", "json")
	var refreshed apiv1.MachineRefresh
	if err := json.Unmarshal([]byte(run.stdout), &refreshed); err != nil || run.exit != 0 {
		t.Fatalf("machine refresh = %+v: %v", run, err)
	}
	if len(refreshed.Items) != 2 || *refreshed.Items[0].Slug != "alpha" || *refreshed.Items[1].Slug != "zeta" ||
		refreshed.Items[0].Inventory == nil || refreshed.Items[1].Inventory == nil || !putInUse(*refreshed.Items[1].Inventory) {
		t.Errorf("machine refresh = %s, want alpha and zeta listed and put in use", run.stdout)
	}

	if err := os.Remove(disks[1]); err != nil {
		t.Fatal(err)
	}
	failed := runAgainstOn(t, h, listener, "machine", "refresh")
	if failed.exit != 1 || !strings.Contains(failed.stdout, "alpha: error: alpha cannot be reached") || !strings.Contains(failed.stdout, "zeta: ") {
		t.Errorf("machine refresh with alpha's disk gone = %+v", failed)
	}
}

// TestVarveMachineReadsADiskOnlyAsItIsRecorded refuses a disk whose top lacks
// the marker required, holds another Filesystem's, or holds one that cannot be
// read. A refusal keeps its request ID in the item of machine refresh.
func TestVarveMachineReadsADiskOnlyAsItIsRecorded(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}

	required := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/storage") {
			forwardEdited(w, r, forward, func(body []byte) []byte {
				return bytes.ReplaceAll(body, []byte(`"marker_required":false`), []byte(`"marker_required":true`))
			})
			return
		}
		forward.ServeHTTP(w, r)
	}
	front, _ := proxied(t, listener, required)
	missing := runAgainstOn(t, h, front, "inventory", "create", "work", "-o", "json")
	if missing.exit != 1 || !strings.Contains(missing.stderr, `"reason": "marker_missing"`) {
		t.Errorf("inventory create of a disk that requires its marker and holds none = %+v", missing)
	}

	if run := runAgainstOn(t, h, listener, "machine", "add", "far"); run.exit != 0 {
		t.Fatalf("machine add far = %+v", run)
	}
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[1], "--machine", "far", "--slug", "remote", "--write-marker"); run.exit != 0 {
		t.Fatalf("storage add --machine far = %+v", run)
	}
	marker := filepath.Join(disks[0], localfs.MarkerName)
	other, err := os.ReadFile(filepath.Join(disks[1], localfs.MarkerName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, other, 0o644); err != nil {
		t.Fatal(err)
	}
	refreshed := runAgainstOn(t, h, listener, "machine", "refresh")
	if refreshed.exit != 1 || !strings.Contains(refreshed.stdout, "work cannot be reached: its disk has another Filesystem's marker") {
		t.Errorf("machine refresh of a disk with another Filesystem's marker = %+v", refreshed)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0o755); err != nil {
		t.Fatal(err)
	}
	unreadable := runAgainstOn(t, h, listener, "inventory", "create", "work")
	if unreadable.exit != 1 || !strings.Contains(unreadable.stderr, "work cannot be reached: its marker cannot be read") {
		t.Errorf("inventory create of a disk whose marker cannot be read = %+v", unreadable)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	refuse := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if strings.HasSuffix(r.URL.Path, "/inventories/commit") {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error": {"code": "INVENTORY_ACTIVE", "message": "a listing is running", "details": {"storage_id": "x"}, "request_id": "req-1"}}`))
			return
		}
		forward.ServeHTTP(w, r)
	}
	front, _ = proxied(t, listener, refuse)
	sent := runAgainstOn(t, h, front, "machine", "refresh", "-o", "json")
	var items apiv1.MachineRefresh
	if err := json.Unmarshal([]byte(sent.stdout), &items); err != nil || len(items.Items) != 1 || items.Items[0].Error == nil ||
		items.Items[0].Error.RequestID == nil || *items.Items[0].Error.RequestID != "req-1" {
		t.Errorf("machine refresh whose listing was refused = %+v: %v", sent, err)
	}
}

// TestVarveMachineListsNothingForAReadOnlyServer checks that machine refresh
// through a read-only server is refused before anything is listed.
func TestVarveMachineListsNothingForAReadOnlyServer(t *testing.T) {
	disks, listener := newMachineRecord(t)
	setupHost := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, setupHost, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}
	readOnly := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/record" {
			forwardEdited(w, r, forward, func(body []byte) []byte {
				return bytes.Replace(body, []byte(`"read_only":false`), []byte(`"read_only":true`), 1)
			})
			return
		}
		forward.ServeHTTP(w, r)
	}
	// A listing looks first for the device of its temporary folder.
	var listed atomic.Int32
	h := disksHost(disks)
	h.deviceOf = func(string) (uint64, error) {
		listed.Add(1)
		return 0, errors.New("listed")
	}
	for _, args := range [][]string{{"machine", "refresh"}, {"inventory", "create", "work"}, {"refresh", "work:"}} {
		listed.Store(0)
		front, log := proxied(t, listener, readOnly)
		run := runAgainstOn(t, h, front, args...)
		if run.exit != 1 || !strings.Contains(run.stderr, "the server is read-only") || log.count("POST") > 0 || listed.Load() != 0 {
			t.Errorf("%v through a read-only server = %+v, listed %d times, want it refused before anything is listed", args, run, listed.Load())
		}
	}
}

// TestVarveMachineStepsThatWork checks that a disk of the machine named gets a
// step that lists it here, never one that reads it live. A machine named by an
// ID gets no storage add that would create it.
func TestVarveMachineStepsThatWork(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("VARVE_PATH_MAP", "")
	lab := filepath.Join(disks[1], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}

	notAdded := runAgainstOn(t, h, listener, "ls", lab)
	if notAdded.exit != 1 || !strings.Contains(notAdded.stderr, "varve storage add "+lab) ||
		!strings.Contains(notAdded.stderr, "varve inventory create SLUG") || strings.Contains(notAdded.stderr, "to read it live") {
		t.Errorf("ls of a folder whose disk is not added = %+v", notAdded)
	}
	if err := os.Mkdir(filepath.Join(disks[0], "atlas"), 0o755); err != nil {
		t.Fatal(err)
	}
	noInventory := runAgainstOn(t, h, listener, "du", "work:atlas", "--refresh")
	if noInventory.exit != 1 || !strings.Contains(noInventory.stderr, "varve inventory create work") || strings.Contains(noInventory.stderr, "--live") {
		t.Errorf("du --refresh of a disk with no inventory = %+v", noInventory)
	}

	t.Setenv(machineVariable, "mch_d6jc2rofctc5g3p2m7f0")
	byID := runAgainstOn(t, h, listener, "machine", "show")
	if byID.exit != 1 || strings.Contains(byID.stderr, "storage add") || !strings.Contains(byID.stderr, "varve machine list") {
		t.Errorf("machine show of a machine ID not recorded = %+v", byID)
	}
}

// TestVarveMachineRefreshSaysWhatItCouldNotDecode answers a listing with
// another type than the operation's. The item's error is in JSON's terms, with
// no name of the client's own types.
func TestVarveMachineRefreshSaysWhatItCouldNotDecode(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}
	front, _ := proxied(t, listener, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/drop-offs") {
			forward.ServeHTTP(w, r)
			return
		}
		forwardEdited(w, r, forward, func([]byte) []byte { return []byte(`{"kind": 3}`) })
	})

	const sentence = "the server's answer has a JSON number at kind, which is not what the operation answers there"
	runAgainstOn(t, h, front, "machine", "refresh").check(t, commandRun{stdout: "work: error: " + sentence + "\n", exit: 1})

	asJSON := runAgainstOn(t, h, front, "machine", "refresh", "-o", "json")
	var refreshed apiv1.MachineRefresh
	if err := json.Unmarshal([]byte(asJSON.stdout), &refreshed); err != nil || len(refreshed.Items) != 1 || refreshed.Items[0].Error == nil {
		t.Fatalf("machine refresh -o json = %+v, want the item's error: %v", asJSON, err)
	}
	if failed := refreshed.Items[0].Error; failed.Code != apiv1.ErrorCodeINTERNAL || failed.Message != sentence {
		t.Errorf("the item's error = %s %q, want INTERNAL %q", failed.Code, failed.Message, sentence)
	}
}

// TestVarveMachineMarkerLostDuringARead checks that a marker lost during a
// read refuses it as marker_missing, though the Filesystem requires none. The
// folder is still the top of its mount.
func TestVarveMachineMarkerLostDuringARead(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	if err := os.Mkdir(filepath.Join(disks[0], "atlas"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	for _, args := range [][]string{
		{"storage", "add", disks[0], "--slug", "work", "--write-marker"},
		{"register", "work:atlas", "--no-refresh"},
	} {
		if run := runAgainstOn(t, h, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	marker := filepath.Join(disks[0], localfs.MarkerName)
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}

	// The marker goes once the read is planned, after the look at work's top:
	// the read is not published.
	gone, began := afterBegin(func() {
		if err := os.Remove(marker); err != nil {
			t.Error(err)
		}
	})
	front, log := proxied(t, listener, gone)
	read := runAgainstOn(t, h, front, "refresh", "work:atlas", "-o", "json")
	if read.exit != 1 || !strings.Contains(read.stderr, `"reason": "marker_missing"`) || !began.Load() || completed(log.take()) {
		t.Errorf("refresh while work's own marker went after its plan = %+v, planned %v, want marker_missing and no completion", read, began.Load())
	}
}
