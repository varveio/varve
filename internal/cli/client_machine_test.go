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
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// mustRunOn runs each command in commands on h against listener and fails the
// test on the first non-zero exit.
func mustRunOn(t *testing.T, h host, listener *httptest.Server, commands ...[]string) {
	t.Helper()
	for _, args := range commands {
		if run := runAgainstOn(t, h, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
}

// addFarRemote adds the machine far and its marked Filesystem remote at disk,
// and returns the marker bytes written to disk.
func addFarRemote(t *testing.T, h host, listener *httptest.Server, disk string) []byte {
	t.Helper()
	mustRunOn(t, h, listener,
		[]string{"machine", "add", "far"},
		[]string{"storage", "add", disk, "--machine", "far", "--slug", "remote", "--write-marker"},
	)
	marker, err := os.ReadFile(filepath.Join(disk, localfs.MarkerName))
	if err != nil {
		t.Fatal(err)
	}
	return marker
}

// filesystemsListed are the Filesystems storage list prints.
func filesystemsListed(t *testing.T, listener *httptest.Server) []apiv1.Storage {
	t.Helper()
	listed := runAgainst(t, listener, "storage", "list", "-o", "json")
	var all struct {
		Items []apiv1.Storage `json:"items"`
	}
	if err := json.Unmarshal([]byte(listed.stdout), &all); err != nil {
		t.Fatalf("storage list = %+v: %v", listed, err)
	}
	var filesystems []apiv1.Storage
	for _, item := range all.Items {
		if item.Filesystem != nil {
			filesystems = append(filesystems, item)
		}
	}
	return filesystems
}

// herePlaced is the storage and path a local target was placed in, as show -o
// json prints the registration.
func herePlaced(t *testing.T, run commandRun) (storageID, path string) {
	t.Helper()
	var shown struct {
		StorageID string `json:"storage_id"`
		Path      string `json:"path"`
	}
	if run.exit != 0 {
		t.Fatalf("run = %+v, want exit 0", run)
	}
	if err := json.Unmarshal([]byte(run.stdout), &shown); err != nil {
		t.Fatalf("run = %+v: %v", run, err)
	}
	return shown.StorageID, shown.Path
}

// stepAfter is the command a refusal printed after label, split into its
// words, without the program's name. It is nil when none was printed.
func stepAfter(stderr, label string) []string {
	for _, line := range strings.Split(stderr, "\n") {
		if command, ok := strings.CutPrefix(strings.TrimSpace(line), label+": "+programName+" "); ok {
			return strings.Fields(command)
		}
	}
	return nil
}

// unpluggableLocator makes removable, a folder of enclosing, the top of a
// mount of its own while plugged is true. Otherwise it is a plain folder, as
// an unplugged disk leaves behind.
func unpluggableLocator(enclosing, removable string, plugged *atomic.Bool) func(context.Context, string) (mounts.Location, error) {
	return func(_ context.Context, directory string) (mounts.Location, error) {
		if relative, err := filepath.Rel(removable, directory); plugged.Load() && err == nil && !strings.HasPrefix(relative, "..") {
			return mounts.Location{Point: removable, Path: strings.TrimPrefix(filepath.ToSlash(relative), "."), Mount: "removable"}, nil
		}
		if relative, err := filepath.Rel(enclosing, directory); err == nil && !strings.HasPrefix(relative, "..") {
			return mounts.Location{Point: enclosing, Path: strings.TrimPrefix(filepath.ToSlash(relative), "."), Mount: "enclosing"}, nil
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}
}

// nestedMountUsage marks every /usage answer as a nested mount.
func nestedMountUsage(w http.ResponseWriter, r *http.Request, forward http.Handler) {
	if !strings.HasSuffix(r.URL.Path, "/usage") {
		forward.ServeHTTP(w, r)
		return
	}
	forwardEdited(w, r, forward, func(body []byte) []byte {
		var usage map[string]any
		if err := json.Unmarshal(body, &usage); err != nil {
			return body
		}
		usage["issue"] = "nested_mount"
		edited, _ := json.Marshal(usage)
		return edited
	})
}

// losePathRegistration lets POST /paths succeed on the server and returns 502
// to the client, as a lost answer after a write does.
func losePathRegistration(w http.ResponseWriter, r *http.Request, forward http.Handler) {
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/paths") {
		forward.ServeHTTP(httptest.NewRecorder(), r)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	forward.ServeHTTP(w, r)
}

// refuseMatching answers matching requests with status and a JSON error body.
func refuseMatching(match func(*http.Request) bool, status int, body string) proxyHook {
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if match(r) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return
		}
		forward.ServeHTTP(w, r)
	}
}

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
	var table func(context.Context) ([]mounts.Entry, error)
	disks, listener := newMachineRecordWith(t, func(disks [2]string) (storage.MountLocator, func(context.Context) ([]mounts.Entry, error)) {
		entries := []mounts.Entry{
			{Mount: mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Unticked},
			{Mount: mounts.Mount{Point: "/proc", Source: "proc", Type: "proc"}, Kind: mounts.KindMemory, Suggestion: mounts.Hidden, System: true},
			{Mount: mounts.Mount{Point: "/run", Source: "tmpfs", Type: "tmpfs"}, Kind: mounts.KindMemory, Suggestion: mounts.Hidden},
			{Mount: mounts.Mount{Point: disks[0], Source: "/dev/sdb1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Ticked},
		}
		table = func(context.Context) ([]mounts.Entry, error) { return entries, nil }
		return nil, table
	})
	disk := disks[0]
	h := disksHost(disks)
	h.readMounts = table

	report := func(run commandRun) apiv1.MountReport {
		t.Helper()
		return decoded[apiv1.MountReport](t, run)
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

	work := decoded[apiv1.CreateStorageResult](t, runAgainstOn(t, h, listener, "storage", "add", "--mount-only", disk, "--slug", "work", "-o", "json"))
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

// TestVarveMachineCheckOfThisMachine checks that machine check looks here for
// the marker of each Filesystem that requires it, and says when none does. A
// machine not recorded is refused.
func TestVarveMachineCheckOfThisMachine(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv(machineVariable, "devbox")
	if absent := runAgainstOn(t, h, listener, "machine", "check"); absent.exit != 1 || !strings.Contains(absent.stderr, "not recorded yet") {
		t.Errorf("machine check before devbox is recorded = %+v", absent)
	}
	mustRunOn(t, h, listener, []string{"storage", "add", disks[0], "--slug", "work"})
	devbox := decoded[apiv1.Machine](t, runAgainstOn(t, h, listener, "machine", "show", "-o", "json"))

	checked := runAgainstOn(t, h, listener, "machine", "check")
	if checked.exit != 0 || checked.stdout != "Every Filesystem that requires its marker is in place.\n" ||
		!strings.Contains(checked.stderr, "no Filesystem of devbox requires its marker") {
		t.Errorf("machine check = %+v", checked)
	}

	mustRunOn(t, h, listener, []string{"storage", "add", disks[0], "--write-marker"})
	if checked = runAgainstOn(t, h, listener, "machine", "check"); checked.exit != 0 || checked.stdout != "Every Filesystem that requires its marker is in place.\n" || checked.stderr != "" {
		t.Errorf("machine check of a disk with its marker = %+v", checked)
	}
	if err := os.Remove(filepath.Join(disks[0], localfs.MarkerName)); err != nil {
		t.Fatal(err)
	}
	var check apiv1.FilesystemMarkerCheck
	asJSON := runAgainstOn(t, h, listener, "machine", "check", "-o", "json")
	if err := json.Unmarshal([]byte(asJSON.stdout), &check); err != nil || asJSON.exit != 1 || check.MachineID != devbox.ID || check.EligibleCount != 1 ||
		check.CheckedCount != 1 || len(check.Unreachable) != 1 || check.Unreachable[0].Reason != apiv1.UnreachableReasonMarkerMissing {
		t.Errorf("machine check -o json of a disk that lost its marker = %+v: %v", asJSON, err)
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
	// A fixed mount table, whose free space no other process changes.
	_, listener := newMachineRecordWith(t, func([2]string) (storage.MountLocator, func(context.Context) ([]mounts.Entry, error)) {
		return nil, func(context.Context) ([]mounts.Entry, error) {
			return []mounts.Entry{{Mount: mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Unticked}}, nil
		}
	})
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

// TestVarveMachineThatNamesTheServersMachine checks that machine edit without
// MACHINE renames the server's own machine, as without the variable.
func TestVarveMachineThatNamesTheServersMachine(t *testing.T) {
	_, listener := newMachineRecord(t)
	if run := runAgainst(t, listener, "machine", "edit", "--slug", "server"); run.exit != 0 {
		t.Fatalf("machine edit --slug server = %+v", run)
	}

	t.Setenv(machineVariable, "server")
	renamed := decoded[apiv1.Machine](t, runAgainst(t, listener, "machine", "edit", "--slug", "renamed", "-o", "json"))
	if renamed.Slug != "renamed" {
		t.Errorf("machine edit --slug renamed = %+v, want the server's machine renamed", renamed)
	}
}

// TestVarveMachinePlacesAPathOfThisComputer places a path without a marker on
// its disk: as typed, as a file:// URI, and in the spelling of a disk that
// ignores case. A path no Filesystem holds gets the step that adds its disk. A
// marker that names another machine's Filesystem is refused.
func TestVarveMachinePlacesAPathOfThisComputer(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("VARVE_PATH_MAP", "")
	atlas := filepath.Join(disks[0], "atlas")
	if err := os.Mkdir(atlas, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "ghost")
	if unknown := runAgainstOn(t, h, listener, "show", atlas); unknown.exit != 1 || !strings.Contains(unknown.stderr, atlas+" is not in a Filesystem of this record") {
		t.Errorf("show of a path of a machine not recorded = %+v", unknown)
	}

	t.Setenv(machineVariable, "devbox")
	mustRunOn(t, h, listener, []string{"machine", "edit", "--slug", "devbox"})
	work := decoded[apiv1.CreateStorageResult](t, runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work", "-o", "json"))
	mustRunOn(t, h, listener, []string{"register", atlas, "--no-refresh"})
	for _, typed := range []string{atlas, "file://" + filepath.ToSlash(atlas)} {
		storageID, path := herePlaced(t, runAgainstOn(t, h, listener, "show", typed, "-o", "json"))
		if storageID != string(work.Storage.ID) || path != "atlas" {
			t.Errorf("show %s placed %s:%s, want work:atlas", typed, storageID, path)
		}
	}

	t.Chdir(atlas)
	if status := runAgainstOn(t, h, listener, "status"); !strings.Contains(status.stdout, "Here:     work:atlas\n") {
		t.Errorf("status in %s = %+v, want it placed in work:atlas", atlas, status)
	}
	t.Chdir(t.TempDir())
	if status := runAgainstOn(t, h, listener, "status"); status.exit != 0 || !strings.Contains(status.stdout, "Here:     not in a recorded Filesystem\n") {
		t.Errorf("status in a folder outside devbox's disks = %+v", status)
	}

	lowercase := disksHost(disks)
	var spelledIn string
	lowercase.spellTop = func(_ context.Context, root string, _ func(storage.TopMarker) bool, path string) string {
		spelledIn = root
		return strings.ToLower(path)
	}
	if storageID, path := herePlaced(t, runAgainstOn(t, lowercase, listener, "show", filepath.Join(disks[0], "ATLAS"), "-o", "json")); storageID != string(work.Storage.ID) || path != "atlas" || spelledIn != disks[0] {
		t.Errorf("show ATLAS placed %s:%s spelled in %q, want work:atlas spelled in %s", storageID, path, spelledIn, disks[0])
	}

	outside := testtemp.ResolvedDir(t)
	notHeld := runAgainstOn(t, h, listener, "show", outside)
	if notHeld.exit != 1 || !strings.Contains(notHeld.stderr, outside+" is not in a Filesystem of this record") ||
		!strings.Contains(notHeld.stderr, "varve storage add "+outside) {
		t.Errorf("show of a path no Filesystem of devbox holds = %+v", notHeld)
	}

	addFarRemote(t, h, listener, disks[1])
	conflict := runAgainstOn(t, h, listener, "show", disks[1])
	if conflict.exit != 1 || !strings.Contains(conflict.stderr, "names the Filesystem remote of the machine far, not of this machine, devbox") {
		t.Errorf("show of a disk whose marker names another machine's Filesystem = %+v", conflict)
	}
}

// TestVarveMachineThatCannotBeReadPlacesNothing checks that a command fails
// when the machine VARVE_MACHINE names cannot be read, and sends nothing
// after. The server's machine has a Filesystem at the same path, which the
// command must not use.
func TestVarveMachineThatCannotBeReadPlacesNothing(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("VARVE_PATH_MAP", "")
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	mustRunOn(t, h, listener,
		[]string{"machine", "edit", "--slug", "server"},
		[]string{"storage", "add", disks[0], "--slug", "servers"},
	)
	t.Setenv(machineVariable, "devbox")
	mustRunOn(t, h, listener, []string{"storage", "add", disks[0], "--slug", "work"})

	// A disk that ignores case spells LAB as lab, which only a reader of
	// devbox's disk knows.
	h.spellTop = func(_ context.Context, _ string, _ func(storage.TopMarker) bool, path string) string {
		return strings.ToLower(path)
	}

	for _, args := range [][]string{
		{"register", "file://" + filepath.ToSlash(lab), "--no-refresh"},
		{"show", "file://" + filepath.ToSlash(lab)},
		{"register", "devbox:" + filepath.ToSlash(lab), "--no-refresh"},
		{"register", "work:LAB", "--no-refresh"},
		{"status"},
	} {
		front, log := proxied(t, listener, failOnce("/api/v1/machines/devbox"))
		t.Chdir(lab)
		run := runAgainstOn(t, h, front, args...)
		sent := log.take()
		lookups := 0
		for _, line := range sent {
			if line == "GET /api/v1/machines/devbox" {
				lookups++
			}
		}
		if run.exit != 1 || !strings.Contains(run.stderr, "try again") || len(sent) == 0 || sent[len(sent)-1] != "GET /api/v1/machines/devbox" || lookups != 1 {
			t.Errorf("%v while devbox cannot be read = %+v, sent %v, want the failure and nothing more sent", args, run, sent)
		}
	}
	for _, path := range []string{"servers:lab", "work:lab", "work:LAB"} {
		if shown := runAgainstOn(t, h, listener, "show", path); shown.exit != 1 {
			t.Errorf("show %s = %+v, want nothing registered", path, shown)
		}
	}
}

// TestVarveMachineMarkerConflictNamesTheFilesystem checks the details of
// MARKER_CONFLICT for a path on a disk whose marker names another machine's
// Filesystem. They are the ones addStorage gives.
func TestVarveMachineMarkerConflictNamesTheFilesystem(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	addFarRemote(t, h, listener, disks[1])
	t.Setenv(machineVariable, "devbox")
	mustRunOn(t, h, listener, []string{"machine", "edit", "--slug", "devbox"})
	conflict := runAgainstOn(t, h, listener, "show", disks[1], "-o", "json")
	var answer struct {
		Error apiv1.ErrorBody `json:"error"`
	}
	if err := json.Unmarshal([]byte(conflict.stderr), &answer); err != nil {
		t.Fatalf("show = %+v: %v", conflict, err)
	}
	details := answer.Error.Details
	if answer.Error.Code != apiv1.ErrorCodeMARKERCONFLICT || details["reason"] != "other_machine" || details["slug"] != "remote" ||
		details["found_path"] != disks[1] || details["recorded_path"] != disks[1] || details["marker_id"] == nil {
		t.Errorf("show of a disk with another machine's marker = %+v", answer.Error)
	}
}

// TestVarveMachineScopesByTheMarker checks that find, search --in and status
// --under place a path as show does. A marker that names another machine's
// Filesystem is refused. A disk mounted at another path than recorded is the
// Filesystem its marker names.
func TestVarveMachineScopesByTheMarker(t *testing.T) {
	disks, listener := newMachineRecord(t)
	moved := testtemp.ResolvedDir(t)
	h := disksHost(disks)
	h.locateMount = diskMountLocator(disks[0], disks[1], moved)
	addFarRemote(t, h, listener, disks[1])
	t.Setenv(machineVariable, "devbox")
	mustRunOn(t, h, listener,
		[]string{"storage", "add", disks[0], "--slug", "work", "--write-marker"},
		[]string{"register", "work:atlas", "--no-refresh"},
	)

	foreign := filepath.Join(disks[1], "x")
	for _, args := range [][]string{
		{"find", foreign},
		{"search", "atlas", "--in", foreign},
		{"status", "--under", foreign},
	} {
		run := runAgainstOn(t, h, listener, args...)
		if run.exit != 1 || !strings.Contains(run.stderr, "names the Filesystem remote of the machine far, not of this machine, devbox") {
			t.Errorf("%v on a disk with another machine's marker = %+v", args, run)
		}
	}

	if err := os.Rename(filepath.Join(disks[0], localfs.MarkerName), filepath.Join(moved, localfs.MarkerName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(moved, "atlas"), 0o755); err != nil {
		t.Fatal(err)
	}
	found := runAgainstOn(t, h, listener, "find", moved, "-o", "json")
	if found.exit != 0 || !strings.Contains(found.stdout, `"path": "atlas"`) {
		t.Errorf("find of the disk of work mounted at %s = %+v, want work:atlas", moved, found)
	}
}

// TestVarveMachineAmongMachinesAndMounts places a path in the deepest
// Filesystem of the machine named, never in another machine's at the same
// path. Storage add of a folder on a disk mounted inside another adds the
// inner disk. The variable may hold the machine's ID.
func TestVarveMachineAmongMachinesAndMounts(t *testing.T) {
	disks, listener := newMachineRecord(t)
	t.Setenv("VARVE_PATH_MAP", "")
	inner := filepath.Join(disks[0], "inner")
	for _, folder := range []string{filepath.Join(disks[0], "lab"), filepath.Join(inner, "deep")} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h := disksHost(disks)
	h.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
		for _, mount := range []struct{ point, id string }{{inner, "inner"}, {disks[0], "disk0"}, {disks[1], "disk1"}} {
			relative, err := filepath.Rel(mount.point, directory)
			if err != nil || strings.HasPrefix(relative, "..") {
				continue
			}
			return mounts.Location{Point: mount.point, Path: strings.Trim(filepath.ToSlash(relative), "."), Mount: mount.id}, nil
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}
	mustRunOn(t, h, listener,
		[]string{"machine", "edit", "--slug", "server"},
		[]string{"storage", "add", disks[0], "--slug", "servers"},
	)
	t.Setenv(machineVariable, "devbox")
	devbox := decoded[apiv1.Machine](t, runAgainstOn(t, h, listener, "machine", "edit", "--slug", "devbox", "-o", "json"))
	t.Setenv(machineVariable, string(devbox.ID))
	work := decoded[apiv1.CreateStorageResult](t, runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work", "-o", "json"))
	nested := decoded[apiv1.CreateStorageResult](t, runAgainstOn(t, h, listener, "storage", "add", filepath.Join(inner, "deep"), "--slug", "nested", "-o", "json"))
	settings := nested.Storage.Filesystem
	if settings == nil {
		t.Fatalf("storage add answered %+v, want a Filesystem", nested.Storage)
	}
	if settings.Path != inner || settings.MachineID != devbox.ID || nested.RegistrationResult == nil || nested.RegistrationResult.Registration.Path != "deep" {
		t.Errorf("storage add of a folder on the inner disk added %s for %s and registered %+v, want %s for devbox and deep", settings.Path, settings.MachineID, nested.RegistrationResult, inner)
	}

	mustRunOn(t, h, listener, []string{"register", filepath.Join(disks[0], "lab"), "--no-refresh"})
	for typed, want := range map[string][2]string{
		filepath.Join(disks[0], "lab"):                               {string(work.Storage.ID), "lab"},
		"file://" + filepath.ToSlash(filepath.Join(disks[0], "lab")): {string(work.Storage.ID), "lab"},
		filepath.Join(inner, "deep"):                                 {string(nested.Storage.ID), "deep"},
	} {
		storageID, path := herePlaced(t, runAgainstOn(t, h, listener, "show", typed, "-o", "json"))
		if storageID != want[0] || path != want[1] {
			t.Errorf("show %s placed %s:%s, want %s:%s", typed, storageID, path, want[0], want[1])
		}
	}
	if shown := decoded[apiv1.Machine](t, runAgainstOn(t, h, listener, "machine", "show", "-o", "json")); shown.ID != devbox.ID {
		t.Errorf("machine show with VARVE_MACHINE=%s = %+v, want devbox", devbox.ID, shown)
	}
}

// anID is a machine's, a storage's or an inventory's ID in a logged request.
var anID = regexp.MustCompile(`\b(mch|fs|inv)_[0-9a-v]{20}\b`)

// exchanged logs each request, its method, path, query unescaped and body, and
// passes it on.
type exchanged struct{ requestLog }

func (log *exchanged) hook(w http.ResponseWriter, r *http.Request, forward http.Handler) {
	line := r.Method + " " + r.URL.Path
	if query, err := url.QueryUnescape(r.URL.RawQuery); err == nil && query != "" {
		line += "?" + query
	}
	if body := requestBody(r); len(body) > 0 {
		line += " " + string(body)
	}
	log.add(line)
	forward.ServeHTTP(w, r)
}

// sentAs is what log took, one request a line joined by " | ". Each ID of a
// machine or a storage is ID(SLUG), any other ID is ID, and each path of names
// is its key.
func sentAs(t *testing.T, server *httptest.Server, lines []string, names map[string]string) string {
	t.Helper()
	sent := anID.ReplaceAllStringFunc(strings.Join(lines, " | "), func(id string) string {
		route := "/api/v1/storage/"
		if strings.HasPrefix(id, "mch_") {
			route = "/api/v1/machines/"
		} else if !strings.HasPrefix(id, "fs_") {
			return "ID"
		}
		response, err := http.Get(server.URL + route + id)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var named struct {
			Slug *string `json:"slug"`
		}
		if err := json.NewDecoder(response.Body).Decode(&named); err != nil || named.Slug == nil {
			return "ID(?)"
		}
		return "ID(" + *named.Slug + ")"
	})
	for key, path := range names {
		sent = strings.ReplaceAll(sent, path, key)
	}
	return sent
}

// TestRequestsOfTheMachineACommandRunsOn checks the requests each command
// sends through a server. VARVE_MACHINE unset adds none. Naming the server's
// own machine adds one read of the machine and one of the record. When either
// read fails, or the value is malformed, nothing more is sent. Another
// recorded machine is read once.
func TestRequestsOfTheMachineACommandRunsOn(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	exchanges := &exchanged{}
	front, _ := proxied(t, listener, exchanges.hook)
	t.Setenv("VARVE_PATH_MAP", "")
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	labURI := "file://" + filepath.ToSlash(lab)
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"DISK0": disks[0], "DISK1": disks[1], "CWD": working}
	const status = "GET /api/v1/record?view=status&location={\"unplaced\":\"outside_recorded_filesystem\"}"

	for _, step := range []struct {
		variable string
		args     []string
		exit     int
		want     string
	}{
		{"", []string{"machine", "show"}, 1, "GET /api/v1/record"},
		{"", []string{"machine", "edit", "--slug", "server"}, 0, `PATCH /api/v1/record/machine {"slug":"server"}`},
		{"", []string{"machine", "show"}, 0, "GET /api/v1/record"},
		{"", []string{"machine", "edit", "-d", "the server"}, 0, `PATCH /api/v1/record/machine {"description":"the server"}`},
		{"", []string{"status"}, 0, status},
		{"", []string{"machine", "mounts"}, 0, "GET /api/v1/machines/-/mounts"},
		{"", []string{"machine", "check"}, 0, "GET /api/v1/record | GET /api/v1/machines/ID(server)/filesystem-check"},
		{"", []string{"machine", "list"}, 0, "GET /api/v1/machines | GET /api/v1/record"},
		{"", []string{"show", lab}, 1, ""},
		{"", []string{"show", labURI}, 1, "GET /api/v1/record | GET /api/v1/storage?kind=filesystem"},
		{"", []string{"machine", "add", "far"}, 0, `POST /api/v1/machines {"slug":"far"}`},
		{"", []string{"storage", "add", disks[1], "--machine", "far", "--slug", "remote"}, 0,
			`GET /api/v1/machines/far | GET /api/v1/record | POST /api/v1/storage {"filesystem":{"machine_id":"ID(far)","path":"DISK1"},"slug":"remote"}`},
		{"", []string{"register", "remote:x", "--no-refresh"}, 0, `GET /api/v1/storage/remote | POST /api/v1/storage/ID(remote)/paths {"path":"x","refresh":false}`},
		{"", []string{"show", "remote:x"}, 0, "GET /api/v1/storage/remote | GET /api/v1/storage/ID(remote)/path?path=x"},
		{"", []string{"find", "remote:"}, 0, "GET /api/v1/storage/remote | GET /api/v1/paths?storage_ids=ID(remote)&under_path="},
		{"", []string{"status", "--under", "remote:"}, 0, "GET /api/v1/storage/remote | " + status + `&under={"path":"","storage_id":"ID(remote)"}`},
		{"", []string{"relink", "far:" + disks[1] + "/x", "far:" + disks[1] + "/y"}, 0,
			`GET /api/v1/storage/far | GET /api/v1/machines/far | GET /api/v1/record | GET /api/v1/storage?kind=filesystem | GET /api/v1/storage/far | GET /api/v1/machines/far | POST /api/v1/storage/ID(remote)/path/relink?path=x {"to_path":"y"}`},

		{"server", []string{"machine", "show"}, 0, "GET /api/v1/machines/server | GET /api/v1/record"},
		{"server", []string{"status"}, 0, "GET /api/v1/machines/server | GET /api/v1/record | " + status},
		{"server", []string{"machine", "mounts"}, 0, "GET /api/v1/machines/server | GET /api/v1/record | GET /api/v1/machines/-/mounts"},
		{"server", []string{"machine", "check"}, 0, "GET /api/v1/machines/server | GET /api/v1/record | GET /api/v1/machines/ID(server)/filesystem-check"},
		{"server", []string{"storage", "add", disks[0], "--slug", "servers"}, 0,
			`GET /api/v1/machines/server | GET /api/v1/record | POST /api/v1/storage {"filesystem":{"machine_id":"ID(server)","path":"DISK0"},"slug":"servers"}`},
		{"", []string{"inventory", "create", "servers", "--no-wait"}, 0, "GET /api/v1/storage/servers | GET /api/v1/record | POST /api/v1/storage/servers/inventories {}"},
		{"", []string{"refresh", "servers:", "--no-wait"}, 0, "GET /api/v1/storage/servers | GET /api/v1/record | POST /api/v1/storage/ID(servers)/inventories {}"},
		{"server", []string{"inventory", "create", "servers", "--no-wait"}, 0,
			"GET /api/v1/storage/servers | GET /api/v1/record | GET /api/v1/machines/server | POST /api/v1/storage/servers/inventories {}"},
		{"server", []string{"refresh", "servers:", "--no-wait"}, 0,
			"GET /api/v1/storage/servers | GET /api/v1/record | GET /api/v1/machines/server | POST /api/v1/storage/ID(servers)/inventories {}"},
		{"bad/name", []string{"inventory", "create", "servers", "--no-wait"}, 2, "GET /api/v1/storage/servers | GET /api/v1/record"},
		{"bad/name", []string{"refresh", "servers:", "--no-wait"}, 2, "GET /api/v1/storage/servers | GET /api/v1/record"},

		{"far", []string{"machine", "show"}, 0, "GET /api/v1/machines/far | GET /api/v1/record"},
		{"far", []string{"machine", "edit", "-d", "far away"}, 0, `GET /api/v1/machines/far | GET /api/v1/record | PATCH /api/v1/machines/ID(far) {"description":"far away"}`},
		{"far", []string{"status"}, 0, `GET /api/v1/machines/far | GET /api/v1/record | GET /api/v1/storage?kind=filesystem | GET /api/v1/record?view=status&location={"id":"ID(far)","path":"CWD"}`},
	} {
		t.Setenv(machineVariable, step.variable)
		run := runAgainstOn(t, h, front, step.args...)
		if got := sentAs(t, listener, exchanges.take(), names); run.exit != step.exit || got != step.want {
			t.Errorf("VARVE_MACHINE=%q %s = %+v, sent %s; want exit %d, sent %s", step.variable, strings.Join(step.args, " "), run, got, step.exit, step.want)
		}
	}

	// A path this machine cannot hold is on none of its disks, so the record is
	// not read to learn whose it is.
	windowsPath := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		forwardEdited(w, r, forward, func(body []byte) []byte {
			return bytes.ReplaceAll(body, []byte(`"`+disks[1]+`"`), []byte(`"D:\\remote"`))
		})
	}
	elsewhere, _ := proxied(t, listener, windowsPath)
	logged, _ := proxied(t, elsewhere, exchanges.hook)
	t.Setenv(machineVariable, "")
	run := runAgainstOn(t, h, logged, "inventory", "create", "remote", "--no-wait")
	if got := sentAs(t, listener, exchanges.take(), names); run.exit != 1 || got != "GET /api/v1/storage/remote | POST /api/v1/storage/remote/inventories {} | GET /api/v1/machines/ID(far)" {
		t.Errorf("inventory create of a Filesystem at a path this machine cannot hold = %+v, sent %s", run, got)
	}

	// After a failed read of the record or of the machine, the command must not
	// run on another machine.
	t.Setenv(machineVariable, "server")
	for _, failed := range []string{"/api/v1/record", "/api/v1/machines/server"} {
		for _, args := range [][]string{{"inventory", "create", "servers", "--no-wait"}, {"refresh", "servers:", "--no-wait"}} {
			failing, _ := proxied(t, listener, failOnce(failed))
			logged, _ := proxied(t, failing, exchanges.hook)
			run := runAgainstOn(t, h, logged, args...)
			got := sentAs(t, listener, exchanges.take(), names)
			if run.exit != 1 || !strings.Contains(run.stderr, "try again") || !strings.HasSuffix(got, "GET "+failed) {
				t.Errorf("VARVE_MACHINE=server %s when GET %s fails = %+v, sent %s; want it to fail with nothing sent after", strings.Join(args, " "), failed, run, got)
			}
		}
	}
}

// runLocally runs the command line on the machine h over the server's record, as
// a command without an endpoint does, and traces its requests (-v).
func runLocally(t *testing.T, h host, server *httptest.Server, args ...string) (commandRun, []string) {
	t.Helper()
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(server.Config.Handler)
		return client, func() error { return nil }, err
	}
	t.Setenv("VARVE_ENDPOINT", "")
	var stdout, stderr bytes.Buffer
	exit := Run(t.Context(), newRoot(h, connect, connect, &stdout, &stderr, BuildInfo{}, Runners{}), append([]string{"-v"}, args...))
	var sent []string
	for _, line := range strings.Split(stderr.String(), "\n") {
		if request, ok := strings.CutPrefix(line, "verbose: "); ok && strings.Contains(request, "/api/v1/") {
			request, _, _ = strings.Cut(request, "?")
			sent = append(sent, anID.ReplaceAllString(request, "ID"))
		}
	}
	return commandRun{stdout.String(), stderr.String(), exit}, sent
}

// TestVarveMachineIgnoredWithoutAnEndpoint checks that, without an endpoint,
// commands ignore VARVE_MACHINE even when its value is malformed. Only storage
// add of a PATH reads it there.
func TestVarveMachineIgnoredWithoutAnEndpoint(t *testing.T) {
	disks, listener := newMachineRecord(t)
	// The server's disk minds case, also where the temporary folder's does not,
	// as on macOS.
	h := disksHost(disks)
	h.spellPath = func(_ context.Context, _, _, path string) string { return path }
	t.Setenv("TMPDIR", t.TempDir())
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"machine", "edit", "--slug", "server"},
		{"storage", "add", disks[0], "--slug", "servers"},
		{"register", "servers:lab", "--no-refresh"},
		{"machine", "add", "far"},
		{"storage", "add", disks[1], "--machine", "far", "--slug", "remote", "--write-marker"},
	} {
		if run, _ := runLocally(t, h, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	t.Chdir(lab)
	for _, test := range []struct {
		args  []string
		exit  int
		error string
	}{
		{args: []string{"machine", "show"}},
		{args: []string{"machine", "edit", "-d", "the server"}},
		{args: []string{"machine", "edit", "--slug", "server"}},
		{args: []string{"machine", "check"}},
		{args: []string{"machine", "list"}},
		{args: []string{"status"}},
		{args: []string{"show", lab}},
		{args: []string{"show", "file://" + filepath.ToSlash(lab)}},
		// LAB is another path than lab.
		{args: []string{"show", "servers:LAB"}, exit: 1, error: "error: servers:LAB is not registered\n"},
		{args: []string{"find", "servers:"}},
		{args: []string{"ls", "servers:"}},
		{args: []string{"refresh", "servers:lab"}},
		{args: []string{"refresh", "remote:x"}, exit: 1, error: "error: remote:x is not registered\n"},
		{args: []string{"relink", "server:" + lab + "/none", "server:" + lab + "/other"}, exit: 1, error: "error: servers:lab/none is not registered\n"},
		{args: []string{"storage", "write-marker", "remote"}, exit: 1, error: "error: remote is a disk of the machine far, not of the one this record is on\n"},
	} {
		command := strings.Join(test.args, " ")
		t.Setenv(machineVariable, "")
		unset, _ := runLocally(t, h, listener, test.args...)
		t.Setenv(machineVariable, "bad/name")
		bad, _ := runLocally(t, h, listener, test.args...)
		for name, run := range map[string]commandRun{"unset": unset, "bad/name": bad} {
			if run.exit != test.exit || test.error != "" && !strings.Contains(run.stderr, test.error) || test.error == "" && strings.Contains(run.stderr, "error:") {
				t.Errorf("%s with VARVE_MACHINE %s without an endpoint = %+v, want exit %d and %q", command, name, run, test.exit, test.error)
			}
		}
		if bad != unset {
			t.Errorf("VARVE_MACHINE=bad/name %s without an endpoint = %+v; want as unset, with the same requests: %+v", command, bad, unset)
		}
	}
}

// TestVarveMachineReadAnewEachRun checks that a second run of one root reads
// VARVE_MACHINE again.
func TestVarveMachineReadAnewEachRun(t *testing.T) {
	disks, listener := newMachineRecord(t)
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(listener.Config.Handler)
		return client, func() error { return nil }, err
	}
	t.Setenv("VARVE_ENDPOINT", "")
	var stdout, stderr bytes.Buffer
	root := New(connect, connect, &stdout, &stderr, BuildInfo{}, Runners{})
	args := []string{"storage", "add", disks[0], "--slug", "servers"}
	t.Setenv(machineVariable, "bad/name")
	if exit := Run(t.Context(), root, args); exit != exitUsage {
		t.Fatalf("VARVE_MACHINE=bad/name storage add = %d %s, want the mistake", exit, stderr.String())
	}
	t.Setenv(machineVariable, "")
	stderr.Reset()
	if exit := Run(t.Context(), root, args); exit != 0 {
		t.Errorf("storage add in the same root without the variable = %d %s, want it added", exit, stderr.String())
	}
}
