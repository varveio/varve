// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

// otherMachineRecord serves the record at home, new and empty, for the disks
// of otherMachineDisks. Its server reads none of them.
func otherMachineRecord(t *testing.T, home service.Home) (disks [2]string, listener *httptest.Server) {
	t.Helper()
	disks = otherMachineDisks(t)
	backend, closeRecord, err := service.OpenBackendWith(t.Context(), home, "test", service.Options{
		MountLocator: diskMountLocator(disks[:]...),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	listener = httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)

	return disks, listener
}

// newMachineRecord is otherMachineRecord in a new temporary home.
func newMachineRecord(t *testing.T) (disks [2]string, listener *httptest.Server) {
	t.Helper()
	return otherMachineRecord(t, service.Home(t.TempDir()))
}

// diskHereRecord adds Filesystems of the machine sandbox, none read by the
// server. scratch is on the first disk, with its marker and the files a/one
// and b. unmarked is on the second, with no marker. The disk of elsewhere is
// not on this machine.
func diskHereRecord(t *testing.T, home service.Home) (disks [2]string, listener *httptest.Server) {
	t.Helper()
	disks, listener = otherMachineRecord(t, home)
	h := disksHost(disks)
	for _, name := range []string{"a/one", "b"} {
		path := filepath.Join(disks[0], filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if run := runAgainstOn(t, h, listener, "machine", "add", "sandbox"); run.exit != 0 {
		t.Fatalf("machine add = %+v", run)
	}
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--machine", "sandbox", "--slug", "scratch", "--write-marker"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}
	if run := runAgainstOn(t, h, listener, "storage", "add", disks[1], "--machine", "sandbox", "--slug", "unmarked"); run.exit != 0 {
		t.Fatalf("storage add = %+v", run)
	}
	var sandbox apiv1.Machine
	if err := json.Unmarshal([]byte(runAgainstOn(t, h, listener, "machine", "show", "sandbox", "-o", "json").stdout), &sandbox); err != nil {
		t.Fatal(err)
	}
	post(t, listener, "/storage", `{"slug": "elsewhere", "filesystem": {"path": "/varve-test-not-on-this-machine", "machine_id": "`+sandbox.ID+`"}}`)
	return disks, listener
}

// post sends body to route of the server at listener, which must take it.
func post(t *testing.T, listener *httptest.Server, route, body string) {
	t.Helper()
	response, err := http.Post(listener.URL+"/api/v1"+route, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		answer, _ := io.ReadAll(response.Body)
		t.Fatalf("POST %s = %d %s", route, response.StatusCode, answer)
	}
}

// errorCode is the code and details of the JSON error a run printed with -o
// json.
func errorCode(t *testing.T, run commandRun) (string, map[string]any) {
	t.Helper()
	var printed struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(run.stderr), &printed); err != nil {
		t.Fatalf("run = %+v, want a JSON error: %v", run, err)
	}
	return printed.Error.Code, printed.Error.Details
}

// TestReadOnClientRefreshesAndRegisters checks that register, refresh, edit
// and tag measure a path of another machine's disk here, never on the server.
// --no-refresh measures nothing.
func TestReadOnClientRefreshesAndRegisters(t *testing.T) {
	disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
	h := disksHost(disks)
	served, seen := proxied(t, listener, nil)

	registered := runAgainstOn(t, h, served, "register", "scratch:a")
	if registered.exit != 0 || !strings.HasPrefix(registered.stdout, "Registered scratch:a (1 file, ") {
		t.Fatalf("register scratch:a = %+v, want its first measurement of 1 file", registered)
	}
	if seen.asked("POST /api/v1/storage/"+storageID(t, served, "scratch")+"/path/refresh/complete") != 1 {
		t.Errorf("register published %d reads, want 1", seen.asked("POST /api/v1/storage/"+storageID(t, served, "scratch")+"/path/refresh/complete"))
	}

	if err := os.WriteFile(filepath.Join(disks[0], "a", "two"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	refreshed := runAgainstOn(t, h, served, "refresh", "scratch:a", "-o", "json")
	var result apiv1.RefreshResult
	if err := json.Unmarshal([]byte(refreshed.stdout), &result); err != nil || refreshed.exit != 0 {
		t.Fatalf("refresh scratch:a = %+v: %v", refreshed, err)
	}
	if result.Source != apiv1.SourceLive || result.Registration == nil || result.Registration.Observation == nil ||
		result.Registration.Observation.Subtree.FileCount != 2 || result.Registration.Observation.Source != apiv1.SourceLive {
		t.Errorf("refresh scratch:a = %s, want 2 files read live", refreshed.stdout)
	}
	if text := runAgainstOn(t, h, served, "refresh", "scratch:a"); text.exit != 0 || !strings.HasPrefix(text.stdout, "Refreshed scratch:a (2 files, ") {
		t.Errorf("refresh scratch:a = %+v, want its receipt", text)
	}

	asJSON := runAgainstOn(t, h, served, "register", "scratch:b", "-o", "json")
	var written apiv1.PathWriteResult
	if err := json.Unmarshal([]byte(asJSON.stdout), &written); err != nil || asJSON.exit != 0 {
		t.Fatalf("register scratch:b -o json = %+v: %v", asJSON, err)
	}
	if written.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || written.Refresh.Source == nil || *written.Refresh.Source != apiv1.SourceLive ||
		written.Registration.Observation == nil || written.Registration.Observation.Kind != apiv1.ObservedKindFile {
		t.Errorf("register scratch:b -o json = %s, want its first measurement, a file read live", asJSON.stdout)
	}

	missing := runAgainstOn(t, h, served, "register", "scratch:missing", "-o", "json")
	if err := json.Unmarshal([]byte(missing.stdout), &written); err != nil || written.Registration.Observation == nil || written.Registration.Observation.Kind != apiv1.ObservedKindAbsent {
		t.Errorf("register scratch:missing = %+v, want it absent", missing)
	}

	for _, args := range [][]string{{"edit", "scratch:a/one", "-d", "first"}, {"tag", "scratch:a/two", "team=ci"}} {
		run := runAgainstOn(t, h, served, args...)
		if run.exit != 0 || !strings.HasPrefix(run.stdout, "Registered "+args[1]+" (") {
			t.Errorf("%s = %+v, want it registered with its first measurement", strings.Join(args, " "), run)
		}
	}

	plain := runAgainstOn(t, h, served, "register", "scratch:c", "--no-refresh", "-o", "json")
	if err := json.Unmarshal([]byte(plain.stdout), &written); err != nil || written.Registration.Observation != nil || written.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped {
		t.Errorf("register --no-refresh = %+v, want no measurement", plain)
	}
}

// storageID is the ID of the storage slug.
func storageID(t *testing.T, listener *httptest.Server, slug string) string {
	t.Helper()
	var named apiv1.Storage
	if err := json.Unmarshal([]byte(runAgainst(t, listener, "storage", "show", slug, "-o", "json").stdout), &named); err != nil {
		t.Fatal(err)
	}
	return named.ID
}

// TestReadOnClientReadsAgainAfterARegistration registers a path under the one
// refreshed before each publication. The server refuses the first two
// (PATH_REFRESH_CONFLICT). The third is published with
// allow_new_registrations, and the path registered last keeps what it had.
func TestReadOnClientReadsAgainAfterARegistration(t *testing.T) {
	disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
	h := disksHost(disks)
	if run := runAgainstOn(t, h, listener, "register", "scratch:a", "--no-refresh"); run.exit != 0 {
		t.Fatalf("register = %+v", run)
	}
	id := storageID(t, listener, "scratch")
	publish := "/api/v1/storage/" + id + "/path/refresh/complete"

	var (
		mu        sync.Mutex
		published int
		keeps     []bool
	)
	served, seen := proxied(t, listener, before(func(r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != publish {
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		var sent apiv1.CompletePathRefreshRequest
		if err := json.Unmarshal(body, &sent); err != nil {
			t.Error(err)
		}

		mu.Lock()
		published++
		keeps = append(keeps, sent.AllowNewRegistrations != nil && *sent.AllowNewRegistrations)
		path := "a/registered-" + string(rune('0'+published))
		mu.Unlock()
		// The registration ends before the server reads the publication: it was
		// registered while the read was made.
		post(t, listener, "/storage/"+id+"/paths", `{"path": "`+path+`", "refresh": false}`)
	}))

	run := runAgainstOn(t, h, served, "refresh", "scratch:a", "-o", "json")
	var result apiv1.RefreshResult
	if err := json.Unmarshal([]byte(run.stdout), &result); err != nil || run.exit != 0 {
		t.Fatalf("refresh = %+v: %v", run, err)
	}
	if plans := seen.asked("POST /api/v1/storage/" + id + "/path/refresh/begin"); plans != 3 || len(keeps) != 3 || keeps[0] || keeps[1] || !keeps[2] {
		t.Errorf("refresh made %d plans and completions keeping new paths %v, want 3, the last alone keeping them", plans, keeps)
	}
	if result.UpdatedCount != 3 || result.UnchangedCount != 1 || result.Unchanged[0].Path != "a/registered-3" || result.Unchanged[0].Reason != apiv1.UnchangedReasonNotReached {
		t.Errorf("refresh = %s, want a and the two paths registered before the last plan updated, a/registered-3 kept", run.stdout)
	}
}

// TestReadOnClientListsTheDisk checks that inventory create and refresh of the
// root list the disk here and send the listing. The server puts it in use, and
// the temporary folder is removed.
func TestReadOnClientListsTheDisk(t *testing.T) {
	disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
	h := disksHost(disks)
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)

	sent := decoded[apiv1.CreateInventoryResult](t, runAgainstOn(t, h, listener, "inventory", "create", "scratch", "-o", "json"))
	inventory := sent.Inventory
	if !sent.Created || inventory.Origin != apiv1.InventoryOriginClient || inventory.FilesKept != apiv1.InventoryFilesKeptInRecord || !inventory.InUse || inventory.Result == nil ||
		inventory.Result.Coverage != apiv1.CoverageFull || inventory.Result.FileCount != 3 {
		t.Fatalf("inventory create = %+v, result %+v, want 3 files, the marker one of them, sent in full and in use", sent, inventory.Result)
	}
	if entries, err := os.ReadDir(temporary); err != nil || len(entries) != 0 {
		t.Errorf("TMPDIR holds %d entries after the listing: %v", len(entries), err)
	}
	listed := runAgainstOn(t, h, listener, "ls", "scratch:")
	if listed.exit != 0 || !strings.Contains(listed.stdout, "\na            directory      1") || !strings.Contains(listed.stdout, "\nb            file") {
		t.Errorf("ls scratch: = %+v, want a and b", listed)
	}

	text := runAgainstOn(t, h, listener, "refresh", "scratch:")
	if text.exit != 0 || !strings.HasPrefix(text.stdout, "inv_") || !strings.Contains(text.stdout, " completed (3 files") || !strings.HasSuffix(text.stdout, ", in use\n") || strings.Count(text.stdout, "\n") != 1 {
		t.Errorf("refresh scratch: = %+v, want the inventory line alone", text)
	}
}

// TestReadOnClientRefusesBeforeListing refuses a read-only server, --no-wait
// a temporary folder on the disk, and a refresh of the root with a flag that a
// listing does not take, before anything is listed.
func TestReadOnClientRefusesBeforeListing(t *testing.T) {
	home := service.Home(t.TempDir())
	disks, listener := diskHereRecord(t, home)
	h := disksHost(disks)

	noWait := runAgainstOn(t, h, listener, "inventory", "create", "scratch", "--no-wait", "-o", "json")
	if code, _ := errorCode(t, noWait); noWait.exit != 1 || code != "INVALID_REQUEST" {
		t.Errorf("inventory create --no-wait = %+v, want exit 1 and INVALID_REQUEST", noWait)
	}

	for _, flag := range [][]string{{"--inventory", standInInventoryID}, {"--max-entries", "5"}, {"--max-duration", "1s"}, {"--require-full"}} {
		runAgainstOn(t, h, listener, append([]string{"refresh", "scratch:"}, flag...)...).check(t, commandRun{stderr: "error: " + flag[0] + " applies only to paths below the storage root\n  see: varve refresh --help\n", exit: 2})
	}

	onDisk := filepath.Join(disks[0], "tmp")
	if err := os.Mkdir(onDisk, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", onDisk)
	inside := runAgainstOn(t, h, listener, "refresh", "scratch:")
	if inside.exit != 1 || !strings.Contains(inside.stderr, "the temporary folder "+onDisk+" is on the disk being listed") || !strings.Contains(inside.stderr, "set TMPDIR to a folder on another disk") {
		t.Errorf("refresh scratch: with TMPDIR on the disk = %+v", inside)
	}
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)

	selected, err := service.OpenReadOnlyServer(t.Context(), home, server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selected.Close() })
	readOnly, seen := proxied(t, httptest.NewServer(selected.Handler()), nil)
	for _, args := range [][]string{{"inventory", "create", "scratch"}, {"refresh", "scratch:"}} {
		run := runAgainstOn(t, h, readOnly, append(args, "-o", "json")...)
		if code, _ := errorCode(t, run); run.exit != 1 || code != "READ_ONLY" {
			t.Errorf("%s through a read-only server = %+v, want READ_ONLY", strings.Join(args, " "), run)
		}
	}
	if reserved := seen.asked("POST /api/v1/storage/" + storageID(t, listener, "scratch") + "/drop-offs"); reserved != 0 {
		t.Errorf("%d drop-offs were asked of a read-only server", reserved)
	}
	if entries, err := os.ReadDir(temporary); err != nil || len(entries) != 0 {
		t.Errorf("TMPDIR holds %d entries: a listing was made for a read-only server: %v", len(entries), err)
	}

	listed := runAgainstOn(t, h, listener, "inventory", "list", "-o", "json")
	if !strings.Contains(listed.stdout, `"total": 0`) {
		t.Errorf("inventory list = %+v, want none recorded", listed)
	}
}

// TestReadOnClientRefusesATemporaryFolderOnTheDisksDevice refuses a temporary
// folder on another mount of the disk's device, such as a bind mount. The
// listing would list its own files.
func TestReadOnClientRefusesATemporaryFolderOnTheDisksDevice(t *testing.T) {
	home := service.Home(t.TempDir())
	disks, listener := diskHereRecord(t, home)
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	// The temporary folder is on the disk's device, on another mount.
	h := thisHost()
	h.locateMount = diskMountLocator(disks[:]...)
	run := runAgainstOn(t, h, listener, "refresh", "scratch:")
	if run.exit != 1 || !strings.Contains(run.stderr, "is on the disk being listed") {
		t.Errorf("refresh scratch: with TMPDIR on the disk's device = %+v", run)
	}
	if entries, err := os.ReadDir(temporary); err != nil || len(entries) != 0 {
		t.Errorf("TMPDIR holds %d entries: the disk was listed: %v", len(entries), err)
	}
}

// TestReadOnClientElsewhere runs commands on a disk of another machine that is
// not here, or has no marker. Each step names the disk's machine. ls, du and
// summary never ask the server to read the disk live. A disk that requires its
// marker is known to be elsewhere when its path cannot be on this machine, and
// without an endpoint, where the command runs on the record's own machine.
func TestReadOnClientElsewhere(t *testing.T) {
	home := service.Home(t.TempDir())
	disks, listener := diskHereRecord(t, home)
	h := disksHost(disks)
	mustRunOn(t, h, listener, []string{"machine", "add", "pc"})
	pc := decoded[apiv1.Machine](t, runAgainstOn(t, h, listener, "machine", "show", "pc", "-o", "json"))
	drive := `{"slug": "drive", "filesystem": {"path": "D:\\", "machine_id": "` + pc.ID + `"`
	post(t, listener, "/storage", drive+`}}`)
	post(t, listener, "/storage", drive+`, "marker_id": "`+storageID(t, listener, "drive")+`"}}`)
	served, seen := proxied(t, listener, nil)

	for _, test := range []struct {
		args []string
		step string
	}{
		{[]string{"inventory", "create", "drive"}, "  to run it on pc: varve inventory create drive\n"},
		{[]string{"refresh", "elsewhere:"}, "  to run it on sandbox: varve refresh elsewhere:\n"},
		{[]string{"inventory", "create", "unmarked"}, "not of the one this record is on\n  to run it on sandbox: varve inventory create unmarked\n"},
		{[]string{"du", "elsewhere:"}, "  to list it on sandbox: varve inventory create elsewhere\n"},
		{[]string{"ls", "elsewhere:"}, "  to list it on sandbox: varve inventory create elsewhere\n"},
		{[]string{"patterns", "unmarked:"}, "  to list it on sandbox: varve inventory create unmarked\n"},
		{[]string{"ls", "elsewhere:", "--live"}, "  to list it on sandbox: varve inventory create elsewhere\n"},
	} {
		run := runAgainstOn(t, h, served, test.args...)
		if run.exit != 1 || !strings.HasSuffix(run.stderr, test.step) {
			t.Errorf("%s = %+v, want exit 1 and the step %q", strings.Join(test.args, " "), run, test.step)
		}
	}
	live := 0
	for _, query := range seen.queries {
		if strings.Contains(query, "source=live") {
			live++
		}
	}
	if live != 1 {
		t.Errorf("%d reads asked the server for a live read, want 1, that of ls --live: %v", live, seen.queries)
	}

	unmounted := thisHost()
	unmounted.locateMount = diskMountLocator(disks[1])
	// The second value is no machine's slug: without an endpoint it is not read.
	for _, named := range []string{"", "a/b"} {
		t.Setenv(machineVariable, named)
		runLocal(t, unmounted, listener, "inventory", "create", "scratch").check(t, commandRun{exit: 1,
			stderr: "error: scratch is a disk of the machine sandbox, not of the one this record is on\n  to run it on sandbox: varve inventory create scratch\n"})
	}
	t.Setenv(machineVariable, "")

	// Its steps are never those of the machine VARVE_MACHINE names, which write a
	// marker.
	runAgainstOn(t, unmounted, listener, "du", "scratch:a", "--refresh").check(t, commandRun{exit: 1,
		stderr: "error: the disk is on another machine\n  to list it on sandbox: varve inventory create scratch\n"})

	if run := runAgainstOn(t, h, served, "register", "elsewhere:a", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"outcome": "skipped"`) {
		t.Errorf("register elsewhere:a = %+v, want no first measurement", run)
	}
	noInventory := runAgainstOn(t, h, served, "refresh", "elsewhere:a")
	if want := "error: elsewhere has no inventory in use\n  to run it on sandbox: varve refresh elsewhere:a\n"; noInventory.exit != 1 || noInventory.stderr != want {
		t.Errorf("refresh elsewhere:a = %+v, want exit 1 and %q", noInventory, want)
	}

	t.Setenv("TMPDIR", t.TempDir())
	sent := decoded[apiv1.CreateInventoryResult](t, runAgainstOn(t, h, served, "inventory", "create", "scratch", "-o", "json"))
	folder := filepath.Join(string(home), "inventories", string(sent.Inventory.StorageID), sent.Inventory.ID)
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	gone := runAgainstOn(t, h, served, "du", "scratch:")
	if anew := "  to list it anew on sandbox: varve inventory create scratch\n"; gone.exit != 1 || !strings.Contains(gone.stderr, anew) {
		t.Errorf("du of a listing gone = %+v, want exit 1 and the step %q", gone, anew)
	}
}

// TestReadOnClientDoesNotFindTheMarkedDisk refreshes and lists scratch with
// VARVE_MACHINE unset, while its marker is not at its place. Every command is
// refused for what it found there, and the listing in use and the measurement
// stay. No step writes a marker, since this can be another machine and its disk.
func TestReadOnClientDoesNotFindTheMarkedDisk(t *testing.T) {
	disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
	t.Setenv("TMPDIR", t.TempDir())
	unmounted := thisHost()
	unmounted.locateMount = diskMountLocator(disks[1])

	steps := "  only sandbox, the machine that has it, can read it\n" +
		"  to use it: mount the disk that holds its marker at " + disks[0] + ", then run the command again\n"
	nameIt := steps + "  to name the machine this command runs on: VARVE_MACHINE=SLUG\n"
	notAMount := "error: scratch cannot be reached: " + disks[0] + " on this machine is not the top of a mount\n"

	mustRunOn(t, disksHost(disks), listener, []string{"register", "scratch:a"})
	runAgainstOn(t, unmounted, listener, "refresh", "scratch:a").check(t, commandRun{stderr: notAMount + nameIt, exit: 1})
	sent := decoded[apiv1.CreateInventoryResult](t, runAgainstOn(t, disksHost(disks), listener, "inventory", "create", "scratch", "-o", "json"))
	fromInventory := steps + "  to read it from its inventory, if this is another machine: add --inventory " + sent.Inventory.ID + ", or set VARVE_MACHINE to this machine's slug\n"
	record := func() string {
		return runAgainst(t, listener, "inventory", "list", "scratch", "-o", "json").stdout + runAgainst(t, listener, "show", "scratch:a", "-o", "json").stdout
	}
	before := record()

	marker := filepath.Join(disks[0], localfs.MarkerName)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		h      host
		marker string
		reason string
		error  string
	}{
		{"unmounted", unmounted, "", "not_a_mount", notAMount},
		{"no marker", disksHost(disks), "", "marker_missing",
			"error: scratch cannot be reached: it requires its marker, and " + disks[0] + " on this machine holds none\n"},
		{"another Filesystem's marker", disksHost(disks), "fs_d6jc2s8fctc5g3p2m7g0\n", "marker_mismatch",
			"error: scratch cannot be reached: the disk at " + disks[0] + " on this machine has another Filesystem's marker\n"},
		{"unreadable marker", disksHost(disks), "none\n", "marker_unreadable",
			"error: scratch cannot be reached: its marker cannot be read: " + marker + "\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.marker != "" {
				if err := os.WriteFile(marker, []byte(test.marker), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, command := range []struct{ args, steps string }{
				{"inventory create scratch", nameIt},
				{"refresh scratch:", nameIt},
				{"refresh scratch:a", fromInventory},
				// The inventory answers neither a folder that is not registered
				// nor a limit.
				{"refresh scratch:a/none", nameIt},
				{"refresh scratch:a --max-entries 5", nameIt},
				{"refresh scratch:a --max-duration 5s", nameIt},
			} {
				runAgainstOn(t, test.h, listener, strings.Fields(command.args)...).check(t, commandRun{stderr: test.error + command.steps, exit: 1})
				if after := record(); after != before {
					t.Errorf("the record after %s = %s, want what it was: %s", command.args, after, before)
				}
			}
			run := runAgainstOn(t, test.h, listener, "refresh", "scratch:a", "-o", "json")
			if code, details := errorCode(t, run); run.exit != 1 || code != "STORAGE_UNREACHABLE" || details["reason"] != test.reason {
				t.Errorf("refresh scratch:a -o json = %+v, want STORAGE_UNREACHABLE for %s", run, test.reason)
			}
		})
	}
}

// TestReadOnClientFirstMeasurementIsOfThePathAlone registers a folder above a
// registered path under which a file was added. The first measurement is
// published for the folder alone, and the path under it keeps what it had.
func TestReadOnClientFirstMeasurementIsOfThePathAlone(t *testing.T) {
	disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
	h := disksHost(disks)
	write := func(name string) {
		path := filepath.Join(disks[0], filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := func(path string) int64 {
		var shown apiv1.Path
		if err := json.Unmarshal([]byte(runAgainstOn(t, h, listener, "show", "scratch:"+path, "-o", "json").stdout), &shown); err != nil || shown.Observation == nil || shown.Observation.Subtree == nil {
			t.Fatalf("show scratch:%s = %+v: %v", path, shown, err)
		}
		return shown.Observation.Subtree.FileCount
	}
	write("p/a/x")
	if registered := runAgainstOn(t, h, listener, "register", "scratch:p/a"); registered.exit != 0 {
		t.Fatalf("register scratch:p/a = %+v", registered)
	}
	write("p/a/y")

	if registered := runAgainstOn(t, h, listener, "register", "scratch:p"); registered.exit != 0 {
		t.Fatalf("register scratch:p = %+v", registered)
	}
	if got := files("p"); got != 2 {
		t.Errorf("p holds %d files after its first measurement, want 2", got)
	}
	if got := files("p/a"); got != 1 {
		t.Errorf("p/a holds %d files after the first measurement of p, want the 1 it had", got)
	}
}
