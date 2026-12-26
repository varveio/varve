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
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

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
	for _, storage := range all.Items {
		if storage.Filesystem != nil {
			filesystems = append(filesystems, storage)
		}
	}
	return filesystems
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

// TestVarveMachineMarkerStepAddsOnlyTheDisk follows the step of storage
// write-marker while the disk is unplugged. It adds no disk and writes no
// marker, and its refusal says the disk is not mounted rather than to leave
// out --mount-only.
func TestVarveMachineMarkerStepAddsOnlyTheDisk(t *testing.T) {
	disks, listener := newMachineRecord(t)
	enclosing := disks[1]
	removable := filepath.Join(enclosing, "removable")
	if err := os.Mkdir(removable, 0o755); err != nil {
		t.Fatal(err)
	}
	var plugged atomic.Bool
	plugged.Store(true)
	h := disksHost(disks)
	h.locateMount = unpluggableLocator(enclosing, removable, &plugged)
	t.Setenv(machineVariable, "devbox")
	if run := runAgainstOn(t, h, listener, "storage", "add", removable, "--slug", "work"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}

	plugged.Store(false)
	refused := runAgainstOn(t, h, listener, "storage", "write-marker", "work")
	step := stepAfter(refused.stderr, "to write it on this machine")
	if refused.exit != 1 || len(step) == 0 {
		t.Fatalf("storage write-marker work = %+v, want a step", refused)
	}
	followed := runAgainstOn(t, h, listener, step...)
	for _, filesystem := range filesystemsListed(t, listener) {
		if settings := filesystem.Filesystem; settings.Path != removable {
			t.Errorf("%v while the disk is unplugged = %+v, added %s", step, followed, settings.Path)
		}
	}
	for _, folder := range []string{enclosing, removable} {
		if _, err := os.Lstat(filepath.Join(folder, localfs.MarkerName)); !os.IsNotExist(err) {
			t.Errorf("%v while the disk is unplugged = %+v, wrote a marker in %s", step, followed, folder)
		}
	}
	if followed.exit != 1 || !strings.HasSuffix(followed.stderr, "\n  no disk is mounted at "+removable+"\n") {
		t.Errorf("%v while the disk is unplugged = %+v, want it refused: no disk is mounted there", step, followed)
	}
}

// TestStepAfterTheServersMountsAddsOnlyThatDisk follows the step of machine
// mounts for a disk of the server unplugged since. Neither the step nor its
// refusal's advice adds the disk that holds the folder left.
func TestStepAfterTheServersMountsAddsOnlyThatDisk(t *testing.T) {
	enclosing := otherMachineDisks(t)[1]
	removable := filepath.Join(enclosing, "removable")
	if err := os.Mkdir(removable, 0o755); err != nil {
		t.Fatal(err)
	}
	var plugged atomic.Bool
	plugged.Store(true)
	locate := unpluggableLocator(enclosing, removable, &plugged)
	backend, closeRecord, err := service.OpenBackendWith(t.Context(), service.Home(t.TempDir()), "test", service.Options{
		MountLocator: locate,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		return []mounts.Entry{{Mount: mounts.Mount{Point: removable, Source: "/dev/sdb1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Ticked}}, nil
	}
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	h := thisHost()
	h.locateMount = locate

	listed := runAgainstOn(t, h, listener, "machine", "mounts")
	step := stepAfter(listed.stderr, "to add a disk")
	if listed.exit != 0 || len(step) == 0 {
		t.Fatalf("machine mounts = %+v, want a step", listed)
	}

	plugged.Store(false)
	followed := runAgainstOn(t, h, listener, step...)
	if followed.exit != 1 || !strings.HasSuffix(followed.stderr, "\n  no disk is mounted at "+removable+"\n") {
		t.Errorf("%v while the disk is unplugged = %+v, want it refused: no disk is mounted there", step, followed)
	}
	if filesystems := filesystemsListed(t, listener); len(filesystems) != 0 {
		t.Errorf("%v while the disk is unplugged added %+v", step, filesystems)
	}

	plugged.Store(true)
	if again := runAgainstOn(t, h, listener, step...); again.exit != 0 {
		t.Errorf("%v with the disk plugged in = %+v, want it added", step, again)
	}
}

// TestVarveMachineMountsAddOnlyWhatStorageAddCan follows each step machine
// mounts prints: it adds that disk to that machine. No step is printed for a
// machine no command creates, or for a path this machine's grammar does not
// read.
func TestVarveMachineMountsAddOnlyWhatStorageAddCan(t *testing.T) {
	disks := otherMachineDisks(t)
	table := func(disk string) func(context.Context) ([]mounts.Entry, error) {
		return func(context.Context) ([]mounts.Entry, error) {
			return []mounts.Entry{
				{Mount: mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Unticked},
				{Mount: mounts.Mount{Point: disk, Source: "/dev/sdb1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Ticked},
			}, nil
		}
	}
	backend, closeRecord, err := service.OpenBackendWith(t.Context(), service.Home(t.TempDir()), "test", service.Options{
		MountLocator: diskMountLocator(disks[:]...),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	backend.Mounts = table(disks[1])
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	h := disksHost(disks)
	h.readMounts = table(disks[0])
	if run := runAgainstOn(t, h, listener, "machine", "edit", "--slug", "server"); run.exit != 0 {
		t.Fatalf("machine edit --slug server = %+v", run)
	}

	// followed runs the step machine mounts printed, and gives the machine of
	// the Filesystem it added at disk.
	followed := func(listed commandRun, disk string) string {
		t.Helper()
		step := stepAfter(listed.stderr, "to add a disk")
		if listed.exit != 0 || len(step) == 0 {
			t.Fatalf("machine mounts = %+v, want a step", listed)
		}
		if run := runAgainstOn(t, h, listener, append(step, "-o", "json")...); run.exit != 0 {
			t.Fatalf("%v = %+v", step, run)
		}
		for _, filesystem := range filesystemsListed(t, listener) {
			if settings := filesystem.Filesystem; settings.Path == disk {
				return runAgainstOn(t, h, listener, "machine", "show", string(settings.MachineID), "-o", "json").stdout
			}
		}
		return "none"
	}

	t.Setenv(machineVariable, "mch_d6jc2rofctc5g3p2m7f0")
	if byID := runAgainstOn(t, h, listener, "machine", "mounts"); byID.exit != 0 || strings.Contains(byID.stderr, "storage add") {
		t.Errorf("machine mounts of a machine ID not recorded = %+v, want no step that adds a disk", byID)
	}

	t.Setenv(machineVariable, "devbox")
	here := runAgainstOn(t, h, listener, "machine", "mounts")
	if !strings.Contains(here.stderr, "varve storage add "+disks[0]+" --mount-only\n") {
		t.Errorf("machine mounts of devbox = %+v, want the add of the top of the mount", here)
	}
	if machine := followed(here, disks[0]); !strings.Contains(machine, `"slug": "devbox"`) {
		t.Errorf("the step machine mounts printed added %s to %s, want devbox", disks[0], machine)
	}

	windows := h
	windows.windows = true
	if posix := runAgainstOn(t, windows, listener, "machine", "mounts", "server"); posix.exit != 0 || strings.Contains(posix.stderr, "storage add") {
		t.Errorf("machine mounts server on Windows = %+v, want no step for a POSIX path", posix)
	}

	servers := runAgainstOn(t, h, listener, "machine", "mounts", "server")
	if !strings.Contains(servers.stderr, "varve storage add "+disks[1]+" --machine server --mount-only\n") {
		t.Errorf("machine mounts server with VARVE_MACHINE=devbox = %+v, want the add of the server's disk", servers)
	}
	if machine := followed(servers, disks[1]); !strings.Contains(machine, `"slug": "server"`) {
		t.Errorf("the step machine mounts server printed added %s to %s, want the server's machine", disks[1], machine)
	}
}

// TestVarveMachineNestedMountStepNamesItsMachine checks the step du gives for
// a folder on another disk. It adds that disk to its Filesystem's machine,
// never this machine's disk that holds the folder.
func TestVarveMachineNestedMountStepNamesItsMachine(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	for _, folder := range []string{filepath.Join(disks[0], "atlas"), filepath.Join(disks[1], "data")} {
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"machine", "edit", "--slug", "server"},
		{"storage", "add", disks[1], "--mount-only", "--slug", "servers"},
		{"inventory", "create", "servers"},
	} {
		if run := runAgainstOn(t, h, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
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
	nested := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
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
	front, _ := proxied(t, listener, nested)
	for target, want := range map[string]string{
		"work:atlas":   "varve storage add " + filepath.Join(disks[0], "atlas") + " --mount-only\n",
		"servers:data": "varve storage add " + filepath.Join(disks[1], "data") + " --machine server --mount-only\n",
	} {
		if run := runAgainstOn(t, h, front, "du", target); run.exit != 1 || !strings.Contains(run.stderr, want) {
			t.Errorf("du %s on another disk = %+v, want %s", target, run, want)
		}
	}
}
