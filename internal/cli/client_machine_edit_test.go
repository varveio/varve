// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

// TestVarveMachineLeavesAMachineNamedAlone checks that machine check and
// machine refresh of a MACHINE do not read VARVE_MACHINE. Neither a malformed
// value nor a machine that cannot be read fails them.
func TestVarveMachineLeavesAMachineNamedAlone(t *testing.T) {
	_, listener := newMachineRecord(t)
	if run := runAgainst(t, listener, "machine", "edit", "--slug", "server"); run.exit != 0 {
		t.Fatalf("machine edit --slug server = %+v", run)
	}
	front, log := proxied(t, listener, failOnce("/api/v1/machines/devbox"))
	for _, variable := range []string{"bad/name", "devbox"} {
		t.Setenv(machineVariable, variable)
		for _, args := range [][]string{{"machine", "check", "server"}, {"machine", "refresh", "server"}} {
			run := runAgainst(t, front, args...)
			sent := log.take()
			if run.exit != 0 || strings.Contains(strings.Join(sent, ", "), "/machines/devbox") {
				t.Errorf("VARVE_MACHINE=%s %s = %+v, sent %v; want it done without the variable", variable, strings.Join(args, " "), run, sent)
			}
		}
	}
}

// TestVarveMachineSlugRefusedBeforeAnyRequest checks that machine edit refuses
// a malformed --slug before any request. A VARVE_MACHINE that no machine can
// take as its slug gets no step that would create it.
func TestVarveMachineSlugRefusedBeforeAnyRequest(t *testing.T) {
	_, listener := newMachineRecord(t)
	front, log := proxied(t, listener, nil)

	t.Setenv(machineVariable, "devbox")
	run := runAgainst(t, front, "machine", "edit", "--slug", "bad name")
	if sent := log.take(); run.exit != 1 || len(sent) != 0 {
		t.Errorf("machine edit --slug 'bad name' = %+v, sent %v; want it refused before any request", run, sent)
	}

	for _, slug := range []string{"file", strings.Repeat("a", 300)} {
		t.Setenv(machineVariable, slug)
		shown := runAgainst(t, front, "machine", "show")
		if shown.exit != 1 || strings.Contains(shown.stderr, "machine edit --slug") || strings.Contains(shown.stderr, "storage add") ||
			!strings.Contains(shown.stderr, "varve machine list") {
			t.Errorf("VARVE_MACHINE=%.10s… machine show = %+v, want no step that creates it", slug, shown)
		}
	}
}

// TestVarveMachineStandsForTheMachineLeftOut checks machine show and machine
// edit without MACHINE. Only machine edit creates the machine. A --slug that
// names another machine is refused.
func TestVarveMachineStandsForTheMachineLeftOut(t *testing.T) {
	_, listener := newMachineRecord(t)
	none := runAgainst(t, listener, "machine", "show")
	if none.exit != 1 || !strings.Contains(none.stderr, "error: this record has no machine yet\n") ||
		!strings.Contains(none.stderr, "  to name the machine this command runs on: VARVE_MACHINE=SLUG\n") {
		t.Errorf("machine show through a server without VARVE_MACHINE = %+v", none)
	}
	t.Setenv(machineVariable, "devbox")

	if status := runAgainst(t, listener, "status"); !strings.Contains(status.stdout, "Machine:  devbox (this machine, not recorded yet)\n") {
		t.Errorf("status before devbox is recorded = %+v", status)
	}
	absent := runAgainst(t, listener, "machine", "show")
	if absent.exit != 1 || !strings.Contains(absent.stderr, "the machine devbox that VARVE_MACHINE names is not recorded yet") ||
		!strings.Contains(absent.stderr, "varve machine edit --slug devbox") {
		t.Errorf("machine show before devbox is recorded = %+v", absent)
	}
	if listed := runAgainst(t, listener, "machine", "list", "-o", "json"); !strings.Contains(listed.stdout, `"items": []`) {
		t.Errorf("machine list after a read = %+v, want no machine created", listed)
	}

	created := decoded[apiv1.Machine](t, runAgainst(t, listener, "machine", "edit", "--slug", "devbox", "-d", "the lab box", "-t", "room=lab", "-o", "json"))
	if created.Slug != "devbox" || created.Description == nil || *created.Description != "the lab box" || created.Tags["room"] != "lab" {
		t.Errorf("machine edit --slug devbox created %+v", created)
	}
	shown := runAgainst(t, listener, "machine", "show", "-o", "json")
	byName := runAgainst(t, listener, "machine", "show", "devbox", "-o", "json")
	if shown.exit != 0 || shown.stdout != byName.stdout {
		t.Errorf("machine show = %+v, want what machine show devbox prints, %q", shown, byName.stdout)
	}
	if own := runAgainst(t, listener, "status", "-o", "json"); strings.Contains(own.stdout, `"own_machine": {`) {
		t.Errorf("status = %s, want the record to have no own machine", own.stdout)
	}
	if status := runAgainst(t, listener, "status"); !strings.Contains(status.stdout, "Machine:  devbox (this machine)\n") {
		t.Errorf("status = %+v, want devbox marked as this machine", status)
	}

	edited := decoded[apiv1.Machine](t, runAgainst(t, listener, "machine", "edit", "-t", "room=attic", "-o", "json"))
	if edited.ID != created.ID || edited.Tags["room"] != "attic" {
		t.Errorf("machine edit -t room=attic = %+v, want devbox edited", edited)
	}
	if again := decoded[apiv1.Machine](t, runAgainst(t, listener, "machine", "edit", "--slug", "devbox", "-o", "json")); again.ID != created.ID {
		t.Errorf("machine edit --slug devbox again = %+v, want devbox", again)
	}

	renamed := runAgainst(t, listener, "machine", "edit", "--slug", "box")
	if renamed.exit != 1 || !strings.Contains(renamed.stderr, "VARVE_MACHINE names the machine devbox, and --slug box names another") ||
		!strings.Contains(renamed.stderr, "VARVE_MACHINE=box") || !strings.Contains(renamed.stderr, "varve machine edit devbox --slug box") {
		t.Errorf("machine edit --slug box = %+v, want it refused", renamed)
	}
	if still := runAgainst(t, listener, "machine", "show", "devbox"); still.exit != 0 {
		t.Errorf("machine show devbox after the refusal = %+v", still)
	}

	t.Setenv(machineVariable, "lab")
	refused := runAgainst(t, listener, "machine", "edit", "--slug", "other")
	if refused.exit != 1 || !strings.Contains(refused.stderr, "VARVE_MACHINE names the machine lab, and --slug other names another") ||
		strings.Contains(refused.stderr, "to rename") {
		t.Errorf("machine edit --slug other with lab not recorded = %+v", refused)
	}
	if lab := runAgainst(t, listener, "machine", "show", "lab"); lab.exit != 1 {
		t.Errorf("machine show lab = %+v, want no machine lab created", lab)
	}
}

// TestVarveMachineMountsAreThisMachines checks that machine mounts reports
// this machine's mount table as the server reports its own, with the named
// machine's Filesystems. A machine not recorded has a null machine_id and is
// not created.
func TestVarveMachineMountsAreThisMachines(t *testing.T) {
	disks := otherMachineDisks(t)
	disk := disks[0]
	backend, closeRecord, err := service.OpenBackendWith(t.Context(), service.Home(t.TempDir()), "test", service.Options{
		MountLocator: diskMountLocator(disks[:]...),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	entries := []mounts.Entry{
		{Mount: mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Unticked},
		{Mount: mounts.Mount{Point: "/proc", Source: "proc", Type: "proc"}, Kind: mounts.KindMemory, Suggestion: mounts.Hidden, System: true},
		{Mount: mounts.Mount{Point: "/run", Source: "tmpfs", Type: "tmpfs"}, Kind: mounts.KindMemory, Suggestion: mounts.Hidden},
		{Mount: mounts.Mount{Point: disk, Source: "/dev/sdb1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Ticked},
	}
	table := func(context.Context) ([]mounts.Entry, error) { return entries, nil }
	backend.Mounts = table
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	h := disksHost(disks)
	h.readMounts = table

	report := func(run commandRun) apiv1.MountReport {
		t.Helper()
		var report apiv1.MountReport
		if err := json.Unmarshal([]byte(run.stdout), &report); err != nil || run.exit != 0 {
			t.Fatalf("machine mounts = %+v: %v", run, err)
		}
		return report
	}
	servers := report(runAgainstOn(t, h, listener, "machine", "mounts", "--all", "-o", "json"))

	t.Setenv(machineVariable, "devbox")
	absent := report(runAgainstOn(t, h, listener, "machine", "mounts", "--all", "-o", "json"))
	if absent.MachineID != nil || !reflect.DeepEqual(absent.Mounts, servers.Mounts) {
		t.Errorf("machine mounts of devbox not recorded = %+v, want the server's report %+v", absent, servers)
	}
	if shown := runAgainstOn(t, h, listener, "machine", "show", "devbox"); shown.exit != 1 {
		t.Errorf("machine show devbox after machine mounts = %+v, want no machine created", shown)
	}

	added := runAgainstOn(t, h, listener, "storage", "add", "--mount-only", disk, "--slug", "work", "-o", "json")
	var work apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(added.stdout), &work); err != nil {
		t.Fatalf("storage add = %+v: %v", added, err)
	}
	recorded := report(runAgainstOn(t, h, listener, "machine", "mounts", "-o", "json"))
	devbox := decoded[apiv1.Machine](t, runAgainstOn(t, h, listener, "machine", "show", "-o", "json"))
	var found *apiv1.Mount
	for i := range recorded.Mounts {
		if recorded.Mounts[i].Path == disk {
			found = &recorded.Mounts[i]
		}
	}
	if recorded.MachineID == nil || *recorded.MachineID != devbox.ID || found == nil || found.StorageID == nil || *found.StorageID != work.Storage.ID || len(recorded.Mounts) != 2 {
		t.Errorf("machine mounts of devbox = %+v, want work at %s", recorded, disk)
	}
}

// TestVarveMachineCheckOfThisMachine checks that machine check finds no
// Filesystem that requires its marker, and says so. A machine not recorded is
// refused.
func TestVarveMachineCheckOfThisMachine(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv(machineVariable, "devbox")
	if absent := runAgainstOn(t, h, listener, "machine", "check"); absent.exit != 1 || !strings.Contains(absent.stderr, "not recorded yet") {
		t.Errorf("machine check before devbox is recorded = %+v", absent)
	}
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work", "--write-marker"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}
	devbox := decoded[apiv1.Machine](t, runAgainstOn(t, h, listener, "machine", "show", "-o", "json"))

	checked := runAgainstOn(t, h, listener, "machine", "check")
	if checked.exit != 0 || checked.stdout != "Every Filesystem that requires its marker is in place.\n" ||
		!strings.Contains(checked.stderr, "no Filesystem of devbox requires its marker") {
		t.Errorf("machine check = %+v", checked)
	}
	var check apiv1.FilesystemMarkerCheck
	asJSON := runAgainstOn(t, h, listener, "machine", "check", "-o", "json")
	if err := json.Unmarshal([]byte(asJSON.stdout), &check); err != nil || check.MachineID != devbox.ID || check.EligibleCount != 0 {
		t.Errorf("machine check -o json = %+v: %v", asJSON, err)
	}
}

// TestVarveMachineCreatedMeanwhile has another client create the machine
// first. When it is the server's own, storage add adds nothing, and machine
// edit edits it as the server's. Otherwise machine edit applies the whole edit
// to it, a tag removal included.
func TestVarveMachineCreatedMeanwhile(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")

	own := beforeFirst(http.MethodPost, "/api/v1/machines", func() {
		if err := sendJSON(listener, http.MethodPatch, "/api/v1/record/machine", `{"slug": "devbox"}`); err != nil {
			t.Error(err)
		}
	})
	front, _ := proxied(t, listener, own)
	added := runAgainstOn(t, h, front, "storage", "add", lab, "--slug", "work")
	if added.exit != 1 || !strings.Contains(added.stderr, "devbox became the server's own machine while this command ran") {
		t.Errorf("storage add while devbox became the server's machine = %+v", added)
	}
	if listed := runAgainst(t, listener, "storage", "list", "-o", "json"); strings.Contains(listed.stdout, `"slug": "work"`) {
		t.Errorf("storage list = %s, want no Filesystem added", listed.stdout)
	}

	t.Setenv(machineVariable, "lab")
	created := beforeFirst(http.MethodPost, "/api/v1/machines", func() {
		if err := sendJSON(listener, http.MethodPost, "/api/v1/machines", `{"slug": "lab", "tags": {"room": "attic"}}`); err != nil {
			t.Error(err)
		}
	})
	front, _ = proxied(t, listener, created)
	edited := decoded[apiv1.Machine](t, runAgainst(t, front, "machine", "edit", "--slug", "lab", "--remove-tag", "room", "-d", "the lab", "-o", "json"))
	if _, kept := edited.Tags["room"]; kept || edited.Description == nil || *edited.Description != "the lab" {
		t.Errorf("machine edit of lab created meanwhile = %+v, want room removed and the description set", edited)
	}
}

// TestVarveMachineEditSendsNoSlug checks that machine edit never sends the
// slug, so it cannot undo another client's rename. A tag removal the server
// would refuse is refused before the machine is created.
func TestVarveMachineEditSendsNoSlug(t *testing.T) {
	_, listener := newMachineRecord(t)
	t.Setenv(machineVariable, "devbox")

	reserved := runAgainst(t, listener, "machine", "edit", "--slug", "devbox", "--remove-tag", "varve.owner")
	if reserved.exit != 1 || !strings.Contains(reserved.stderr, "varve.owner") {
		t.Errorf("machine edit --remove-tag varve.owner = %+v, want it refused", reserved)
	}
	if shown := runAgainst(t, listener, "machine", "show", "devbox"); shown.exit != 1 {
		t.Errorf("machine show devbox = %+v, want no machine created", shown)
	}
	badSlug := runAgainst(t, listener, "machine", "edit", "--slug", "bad name")
	if badSlug.exit != 1 || strings.Contains(badSlug.stderr, "VARVE_MACHINE=bad name") || strings.Contains(badSlug.stderr, "--slug 'bad name'") {
		t.Errorf("machine edit --slug 'bad name' = %+v, want it refused as no slug, with no step that uses it", badSlug)
	}

	devbox := decoded[apiv1.Machine](t, runAgainst(t, listener, "machine", "edit", "--slug", "devbox", "-o", "json"))
	// The first patch is passed on after another client renames the machine;
	// what it sent comes back to the test by the channel.
	patched := make(chan string, 1)
	var renamed atomic.Bool
	rename := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodPatch && r.URL.Path == "/api/v1/machines/"+string(devbox.ID) && renamed.CompareAndSwap(false, true) {
			patched <- string(requestBody(r))
			if err := sendJSON(listener, http.MethodPatch, "/api/v1/machines/"+string(devbox.ID), `{"slug": "attic"}`); err != nil {
				t.Error(err)
			}
		}
		forward.ServeHTTP(w, r)
	}
	front, _ := proxied(t, listener, rename)
	if run := runAgainst(t, front, "machine", "edit", "--slug", "devbox", "-d", "the lab"); run.exit != 0 {
		t.Fatalf("machine edit --slug devbox -d 'the lab' = %+v", run)
	}
	after := decoded[apiv1.Machine](t, runAgainst(t, listener, "machine", "show", string(devbox.ID), "-o", "json"))
	sent := ""
	select {
	case sent = <-patched:
	default:
	}
	if sent == "" || strings.Contains(sent, "slug") || after.Slug != "attic" || after.Description == nil || *after.Description != "the lab" {
		t.Errorf("sent %q, then the machine is %+v, want no slug sent and attic kept", sent, after)
	}
}

// TestVarveMachineThatIsTheServersShowsWhatItShowsWithout checks that each
// command prints the same with VARVE_MACHINE naming the server's own machine
// as without it.
func TestVarveMachineThatIsTheServersShowsWhatItShowsWithout(t *testing.T) {
	otherMachineDisks(t)
	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(t.TempDir()), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	// A fixed mount table, whose free space no other process changes.
	backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		return []mounts.Entry{{Mount: mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Unticked}}, nil
	}
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	if run := runAgainst(t, listener, "machine", "edit", "--slug", "server"); run.exit != 0 {
		t.Fatalf("machine edit = %+v", run)
	}
	for _, args := range [][]string{{"machine", "show"}, {"machine", "show", "-o", "json"}, {"status"}, {"machine", "mounts", "-o", "json"}, {"machine", "list"}} {
		t.Setenv(machineVariable, "")
		without := runAgainst(t, listener, args...)
		t.Setenv(machineVariable, "server")
		with := runAgainst(t, listener, args...)
		if without.exit != 0 || with != without {
			t.Errorf("%v with VARVE_MACHINE=server = %+v, want %+v, done", args, with, without)
		}
	}
}
