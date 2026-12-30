// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// swappedTopLocator reports folders under disk as being on disk0, while
// locating disk itself as top (as when another disk takes the mount's place
// between locating a folder and opening its mount top).
func swappedTopLocator(disk string, top mounts.Location) storage.MountLocator {
	return func(_ context.Context, directory string) (mounts.Location, error) {
		if directory == disk {
			return top, nil
		}
		if relative, err := filepath.Rel(disk, directory); err == nil && !strings.HasPrefix(relative, "..") {
			return mounts.Location{Point: disk, Path: filepath.ToSlash(relative), Mount: "disk0"}, nil
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}
}

// requireMarker passes every request on and answers each Filesystem as one
// that requires its marker.
func requireMarker(w http.ResponseWriter, r *http.Request, forward http.Handler) {
	forwardEdited(w, r, forward, func(body []byte) []byte {
		return bytes.ReplaceAll(body, []byte(`"marker_required":false`), []byte(`"marker_required":true`))
	})
}

// macBootDisk stands for a Mac's boot disk whose Data volume is mounted at
// point and shows one of its folders through firmlink.
type macBootDisk struct {
	point      string
	firmlink   mounts.Firmlink
	unreadable bool
}

func (disk macBootDisk) DataVolume(context.Context) (mounts.DataVolume, error) {
	return mounts.DataVolume{Point: disk.point, ID: "disk0"}, nil
}

func (disk macBootDisk) Firmlinks(context.Context, mounts.DataVolume) ([]mounts.Firmlink, error) {
	if disk.unreadable {
		return nil, errors.New("the firmlinks cannot be read")
	}
	return []mounts.Firmlink{disk.firmlink}, nil
}

// TestVarveMachineStorageAddChecksTheMountItFound has another disk take the
// mount's place after the folder was found on it. Nothing is added, and no
// machine is created.
func TestVarveMachineStorageAddChecksTheMountItFound(t *testing.T) {
	disks, listener := newMachineRecord(t)
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	// The folder is found on disk0; its top, opened next, is on another mount.
	h := disksHost(disks)
	h.locateMount = swappedTopLocator(disks[0], mounts.Location{Point: disks[0], Mount: "swapped"})
	t.Setenv(machineVariable, "devbox")

	run := runAgainstOn(t, h, listener, "storage", "add", lab, "--slug", "work", "--write-marker")
	if run.exit != 1 || !strings.Contains(run.stderr, "the mounts changed") {
		t.Errorf("storage add of a folder whose mount changed = %+v, want the refusal", run)
	}
	if listed := runAgainstOn(t, h, listener, "storage", "list"); strings.Contains(listed.stdout, "work") {
		t.Errorf("storage list after the refusal = %+v, want nothing added", listed)
	}
	if absent := runAgainstOn(t, h, listener, "machine", "show", "devbox"); absent.exit != 1 {
		t.Errorf("machine show devbox after the refusal = %+v, want no machine created", absent)
	}
	if _, err := os.Stat(filepath.Join(disks[0], localfs.MarkerName)); err == nil {
		t.Error("the marker was written")
	}
}

// TestVarveMachineStorageAddChecksTheMountBeforeItsMarker changes the mount
// after the folder was found on it, whatever marker is there then. The refusal
// is about the mount, not the marker. Nothing is added, and no machine is
// created.
func TestVarveMachineStorageAddChecksTheMountBeforeItsMarker(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	other := addFarRemote(t, h, listener, disks[1])
	t.Setenv(machineVariable, "devbox")

	for name, top := range map[string]mounts.Location{
		"another disk with another Filesystem's marker": {Point: disks[0], Mount: "swapped"},
		"the mount gone": {Point: "/", Path: strings.TrimPrefix(disks[0], "/"), Mount: "root"},
	} {
		marker := filepath.Join(disks[0], localfs.MarkerName)
		if err := os.WriteFile(marker, other, 0o644); err != nil {
			t.Fatal(err)
		}
		// The folder is found on disk0; its top, opened next, is not.
		swapped := h
		swapped.locateMount = swappedTopLocator(disks[0], top)
		run := runAgainstOn(t, swapped, listener, "storage", "add", lab, "--slug", "work", "-o", "json")
		if run.exit != 1 || !strings.Contains(run.stderr, `"code": "UNAVAILABLE"`) || !strings.Contains(run.stderr, "the mounts changed") {
			t.Errorf("storage add of a folder whose mount changed to %s = %+v, want the mounts changed", name, run)
		}
		if listed := runAgainstOn(t, h, listener, "storage", "list", "-o", "json"); listed.exit != 0 || strings.Contains(listed.stdout, `"work"`) {
			t.Errorf("storage list after the refusal = %+v, want it to succeed without work", listed)
		}
		if absent := runAgainstOn(t, h, listener, "machine", "show", "devbox"); absent.exit != 1 {
			t.Errorf("machine show devbox after the refusal = %+v, want no machine created", absent)
		}
		_ = os.Remove(marker)
	}
}

// TestVarveMachineStorageAddRecoversWithoutMeasuring checks the steps that
// storage add --no-refresh prints when registerPath did not answer. None
// measures anything.
func TestVarveMachineStorageAddRecoversWithoutMeasuring(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	front, _ := proxied(t, listener, losePathRegistration)
	run := runAgainstOn(t, h, front, "storage", "add", lab, "--slug", "work", "--no-refresh")
	if run.exit != 1 || !strings.Contains(run.stderr, "varve show work:lab") || strings.Contains(run.stderr, "varve refresh") ||
		!strings.Contains(run.stderr, "varve register work:lab --no-refresh") {
		t.Errorf("storage add --no-refresh whose registration was lost = %+v, want steps that measure nothing", run)
	}
}

// TestVarveMachineStorageAddOfAFolder checks that storage add of a folder adds
// the disk it is on, creates the machine first, and registers and measures the
// folder here. Another folder of the disk is registered in the same
// Filesystem. --no-refresh measures nothing, and --mount-only refuses a folder
// below the top before any write.
func TestVarveMachineStorageAddOfAFolder(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	for _, folder := range []string{"lab", "more", "quiet"} {
		if err := os.Mkdir(filepath.Join(disks[0], folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(disks[0], "lab", "a.bin"), make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(disks[1], "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")

	refused := runAgainstOn(t, h, listener, "storage", "add", filepath.Join(disks[1], "deep"), "--mount-only")
	if refused.exit != 1 || !strings.Contains(refused.stderr, "is not the top of a mount") {
		t.Errorf("storage add --mount-only of a folder below the top = %+v", refused)
	}
	if absent := runAgainstOn(t, h, listener, "machine", "show", "devbox"); absent.exit != 1 {
		t.Errorf("machine show devbox after a refused add = %+v, want no machine created", absent)
	}

	added := runAgainstOn(t, h, listener, "storage", "add", filepath.Join(disks[0], "lab"), "--slug", "work", "-o", "json")
	result := decoded[apiv1.CreateStorageResult](t, added)
	devbox := decoded[apiv1.Machine](t, runAgainstOn(t, h, listener, "machine", "show", "devbox", "-o", "json"))
	settings := result.Storage.Filesystem
	if settings == nil {
		t.Fatalf("storage add answered %+v, want a Filesystem", result.Storage)
	}
	if !result.Created || settings.MachineID != devbox.ID || settings.Path != disks[0] {
		t.Errorf("storage add of a folder added %+v at %s, want a Filesystem of devbox at %s", result.Storage, settings.Path, disks[0])
	}
	registration := result.RegistrationResult
	if registration == nil || registration.Registration == nil || registration.Registration.Path != "lab" ||
		registration.Registration.Observation == nil || !strings.Contains(added.stdout, `"file_count": 1`) {
		t.Errorf("registration_result = %+v, want lab measured here with its one file", registration)
	}

	again := runAgainstOn(t, h, listener, "storage", "add", filepath.Join(disks[0], "more"))
	if again.exit != 0 || !strings.HasPrefix(again.stdout, "Filesystem work is already added\n") || !strings.Contains(again.stdout, "work:more") {
		t.Errorf("storage add of another folder of the disk = %+v", again)
	}
	registrations := make(chan string, 1)
	capture := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/paths") {
			select {
			case registrations <- string(requestBody(r)):
			default:
			}
		}
		forward.ServeHTTP(w, r)
	}
	front, _ := proxied(t, listener, capture)
	quiet := runAgainstOn(t, h, front, "storage", "add", filepath.Join(disks[0], "quiet"), "--no-refresh", "-o", "json")
	unmeasured := decoded[apiv1.CreateStorageResult](t, quiet).RegistrationResult
	if quiet.exit != 0 || unmeasured == nil || unmeasured.Registration == nil || unmeasured.Registration.Path != "quiet" ||
		unmeasured.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || unmeasured.Registration.Observation != nil {
		t.Errorf("storage add --no-refresh = %+v, want quiet registered, its measurement skipped", quiet)
	}
	var sent apiv1.CreatePathRequest
	registered := "none"
	select {
	case registered = <-registrations:
	default:
	}
	if err := json.Unmarshal([]byte(registered), &sent); err != nil || sent.Refresh == nil || *sent.Refresh {
		t.Errorf("storage add --no-refresh sent refresh %v: %v, want false", sent.Refresh, err)
	}
	conflict := runAgainstOn(t, h, listener, "storage", "add", filepath.Join(disks[0], "lab"), "--slug", "other")
	if conflict.exit != 1 || !strings.Contains(conflict.stderr, "work") {
		t.Errorf("storage add with another slug = %+v, want the conflict", conflict)
	}
}

// TestVarveMachineStorageAddMeasuresTheDiskItChecked replaces the disk at the
// same mount after it was checked. The registration stands, unmeasured.
func TestVarveMachineStorageAddMeasuresTheDiskItChecked(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(machineVariable, "devbox")
	swap := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/paths") {
			if err := os.Rename(disks[0], disks[0]+".gone"); err != nil {
				t.Error(err)
			}
			if err := os.MkdirAll(lab, 0o755); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(filepath.Join(lab, "b.bin"), make([]byte, 100), 0o644); err != nil {
				t.Error(err)
			}
		}
		forward.ServeHTTP(w, r)
	}
	front, _ := proxied(t, listener, swap)
	added := runAgainstOn(t, h, front, "storage", "add", lab, "--slug", "work", "-o", "json")
	registration := decoded[apiv1.CreateStorageResult](t, added).RegistrationResult
	if registration == nil || registration.Registration == nil || registration.Registration.Observation != nil ||
		registration.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || registration.Refresh.Error == nil ||
		registration.Refresh.Error.Code != apiv1.ErrorCodeSTORAGEUNREACHABLE {
		t.Errorf("storage add while its disk was replaced = %+v, want lab registered and its measurement refused", added)
	}
}

// TestVarveMachineStorageAddRecoversItsRegistration checks the steps storage
// add prints when registerPath did not answer: they find out whether the
// folder is registered, and measure it. After a registration the server
// refused, the step registers the folder.
func TestVarveMachineStorageAddRecoversItsRegistration(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	for _, folder := range []string{"lab", "more"} {
		if err := os.Mkdir(filepath.Join(disks[0], folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(machineVariable, "devbox")
	front, _ := proxied(t, listener, losePathRegistration)
	run := runAgainstOn(t, h, front, "storage", "add", filepath.Join(disks[0], "lab"), "--slug", "work")
	if run.exit != 1 || !strings.Contains(run.stderr, "work was added; whether its folder lab is registered is not known") ||
		!strings.Contains(run.stderr, "varve show work:lab") || !strings.Contains(run.stderr, "varve refresh work:lab") {
		t.Errorf("storage add whose registration was lost = %+v", run)
	}
	if measured := runAgainstOn(t, h, listener, "refresh", "work:lab"); measured.exit != 0 {
		t.Errorf("refresh work:lab, the step = %+v", measured)
	}

	refuse := refuseMatching(
		func(r *http.Request) bool {
			return r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/paths")
		},
		http.StatusForbidden,
		`{"error": {"code": "FORBIDDEN", "message": "not allowed", "details": {}, "request_id": null}}`,
	)
	front, _ = proxied(t, listener, refuse)
	refused := runAgainstOn(t, h, front, "storage", "add", filepath.Join(disks[0], "more"))
	if refused.exit != 1 || !strings.Contains(refused.stderr, "work was added; its folder more is not registered") ||
		!strings.Contains(refused.stderr, "varve register work:more") {
		t.Errorf("storage add whose registration was refused = %+v", refused)
	}
}

// TestVarveMachineStorageAddByTheMountsOwnPath adds the disk of a folder found
// through a firmlink, as on a Mac's boot disk. The Filesystem is the mount's
// top with its boot volume group, and the folder is registered by its path
// within the mount. A later path through the firmlink is placed on the disk. A
// disk whose group cannot be read is not added.
func TestVarveMachineStorageAddByTheMountsOwnPath(t *testing.T) {
	disks, listener := newMachineRecord(t)
	alias := testtemp.ResolvedDir(t)
	for _, folder := range []string{filepath.Join(alias, "lab"), filepath.Join(disks[0], "Users", "lab")} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h := disksHost(disks)
	h.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
		for prefix, within := range map[string]string{disks[0]: "", alias: "Users"} {
			relative, err := filepath.Rel(prefix, directory)
			if err != nil || strings.HasPrefix(relative, "..") {
				continue
			}
			return mounts.Location{Point: disks[0], Path: strings.Trim(filepath.ToSlash(filepath.Join(within, relative)), "./"), Mount: "disk0"}, nil
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}
	t.Setenv(machineVariable, "devbox")
	h.bootDisk = macBootDisk{point: disks[0], unreadable: true}
	refused := runAgainstOn(t, h, listener, "storage", "add", filepath.Join(alias, "lab"), "-o", "json")
	if refused.exit != 1 || !strings.Contains(refused.stderr, `"code": "UNAVAILABLE"`) || len(filesystemsListed(t, listener)) != 0 {
		t.Errorf("storage add whose boot volume group cannot be read = %+v, want it refused and nothing added", refused)
	}

	h.bootDisk = macBootDisk{point: disks[0], firmlink: mounts.Firmlink{Source: alias, Target: "Users"}}
	added := runAgainstOn(t, h, listener, "storage", "add", filepath.Join(alias, "lab"), "--slug", "work", "-o", "json")
	result := decoded[apiv1.CreateStorageResult](t, added)
	settings := result.Storage.Filesystem
	if settings == nil {
		t.Fatalf("storage add answered %+v, want a Filesystem", result.Storage)
	}
	if settings.Path != disks[0] || result.RegistrationResult == nil || result.RegistrationResult.Registration.Path != "Users/lab" {
		t.Errorf("storage add through another path added %s and registered %+v, want %s and Users/lab", settings.Path, result.RegistrationResult, disks[0])
	}
	want := apiv1.BootVolumeGroup{Firmlinks: []apiv1.Firmlink{{MachinePath: alias, FilesystemPath: "Users"}}}
	if settings.BootVolumeGroup == nil || !slices.Equal(settings.BootVolumeGroup.Firmlinks, want.Firmlinks) {
		t.Errorf("storage add recorded the boot volume group %+v, want %+v", settings.BootVolumeGroup, want)
	}

	if err := os.WriteFile(filepath.Join(disks[0], "Users", "lab", "a.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if run := runAgainstOn(t, h, listener, "refresh", filepath.Join(alias, "lab")); run.exit != 0 {
		t.Errorf("refresh through the firmlink = %+v", run)
	}
	shown := runAgainstOn(t, h, listener, "show", filepath.Join(alias, "lab"), "-o", "json")
	var path apiv1.Path
	if err := json.Unmarshal([]byte(shown.stdout), &path); err != nil || path.Path != "Users/lab" || path.Observation == nil || path.Observation.Subtree == nil || path.Observation.Subtree.FileCount != 1 {
		t.Errorf("show through the firmlink = %+v, %v, want work:Users/lab with its file", shown, err)
	}
}

// TestVarveMachineStorageAddLocatesTheFolderItself removes the folder before
// it is located. The deepest folder left is on another disk, so nothing is
// added.
func TestVarveMachineStorageAddLocatesTheFolderItself(t *testing.T) {
	disks, listener := newMachineRecord(t)
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	h := disksHost(disks)
	h.locatePath = func(ctx context.Context, path string, locate localfs.OpenedLocator) (localfs.Place, error) {
		_ = os.Remove(lab)
		return localfs.LocatePath(ctx, path, locate)
	}
	t.Setenv(machineVariable, "devbox")

	run := runAgainstOn(t, h, listener, "storage", "add", lab, "--slug", "work")
	if run.exit != 1 || !strings.Contains(run.stderr, "is not an existing folder on this machine") {
		t.Errorf("storage add of a folder that went before it was located = %+v, want it refused", run)
	}
	if listed := runAgainstOn(t, h, listener, "storage", "list"); strings.Contains(listed.stdout, "work") {
		t.Errorf("storage list after the refusal = %+v, want nothing added", listed)
	}
}

// TestVarveMachineStorageAddStopsWhenTheFolderCannotBeLocated refuses a folder
// whose mount could not be verified. The folder is itself the top of a mount,
// so an add that went on without the lookup would add that mount.
func TestVarveMachineStorageAddStopsWhenTheFolderCannotBeLocated(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	h.locatePath = func(context.Context, string, localfs.OpenedLocator) (localfs.Place, error) {
		return localfs.Place{}, mounts.ErrUnverified
	}
	t.Setenv(machineVariable, "devbox")

	run := runAgainstOn(t, h, listener, "storage", "add", disks[0], "--slug", "work", "-o", "json")
	if run.exit != 1 || !strings.Contains(run.stderr, `"code": "UNAVAILABLE"`) {
		t.Errorf("storage add of a folder whose mount could not be verified = %+v, want UNAVAILABLE", run)
	}
	if listed := runAgainstOn(t, h, listener, "storage", "list", "-o", "json"); listed.exit != 0 || strings.Contains(listed.stdout, `"work"`) {
		t.Errorf("storage list after the refusal = %+v, want it to succeed without work", listed)
	}
	if machine := runAgainstOn(t, h, listener, "machine", "show", "devbox"); machine.exit == 0 {
		t.Errorf("machine show devbox after the refusal = %+v, want no machine created", machine)
	}
	if _, err := os.Lstat(filepath.Join(disks[0], localfs.MarkerName)); !os.IsNotExist(err) {
		t.Errorf("a marker is on the disk: %v", err)
	}
}

// TestVarveMachineStorageAddOfAFolderWhoseTopWent checks that a mount top that
// cannot be opened after the folder was found on it is UNAVAILABLE.
func TestVarveMachineStorageAddOfAFolderWhoseTopWent(t *testing.T) {
	disks, listener := newMachineRecord(t)
	lab := filepath.Join(disks[0], "lab")
	if err := os.Mkdir(lab, 0o755); err != nil {
		t.Fatal(err)
	}
	h := disksHost(disks)
	h.locatePath = func(ctx context.Context, path string, locate localfs.OpenedLocator) (localfs.Place, error) {
		place, err := localfs.LocatePath(ctx, path, locate)
		if err := os.Rename(disks[0], disks[0]+".gone"); err != nil {
			t.Error(err)
		}
		return place, err
	}
	t.Setenv(machineVariable, "devbox")

	run := runAgainstOn(t, h, listener, "storage", "add", lab, "--slug", "work", "-o", "json")
	if run.exit != 1 || !strings.Contains(run.stderr, `"code": "UNAVAILABLE"`) {
		t.Errorf("storage add of a folder whose mount top went = %+v, want UNAVAILABLE", run)
	}
	if listed := runAgainstOn(t, h, listener, "storage", "list", "-o", "json"); listed.exit != 0 || strings.Contains(listed.stdout, `"work"`) {
		t.Errorf("storage list after the refusal = %+v, want it to succeed without work", listed)
	}
}

// TestStorageAddMachineRefusesNoRefresh checks that --no-refresh beside
// --machine is a usage error before any request. Such an add registers
// nothing, so it has no first reading to leave out.
func TestStorageAddMachineRefusesNoRefresh(t *testing.T) {
	server, stand := serveRoutes(t, nil)
	args := []string{"storage", "add", "/mnt/work", "--machine", "devbox", "--no-refresh"}
	refused := runAgainstOn(t, posixHost(), server, args...)
	if refused.exit != 2 || refused.stdout != "" || !strings.HasPrefix(refused.stderr, "error: --machine and --no-refresh cannot be used together\n") {
		t.Errorf("%v = %+v, want exit 2 and the two flags refused together", args, refused)
	}
	asJSON := runAgainstOn(t, posixHost(), server, append(args, "-o", "json")...)
	if asJSON.exit != 2 || !strings.Contains(asJSON.stderr, `"code": "INVALID_REQUEST"`) {
		t.Errorf("%v -o json = %+v, want exit 2 and INVALID_REQUEST", args, asJSON)
	}
	if len(stand.sent) != 0 {
		t.Errorf("sent %+v, want nothing", stand.sent)
	}
}

// TestVarveMachineStorageAddRefusesAnUnmarkedDisk checks that storage add
// registers nothing on a disk without the marker that addStorage's answer
// requires, and does not mark it.
func TestVarveMachineStorageAddRefusesAnUnmarkedDisk(t *testing.T) {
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
	mustRunOn(t, h, listener, []string{"storage", "add", disks[0], "--slug", "work"})

	front, _ := proxied(t, listener, requireMarker)
	added := runAgainstOn(t, h, front, "storage", "add", lab, "--write-marker")
	if added.exit != 1 || !strings.Contains(added.stderr, "cannot be reached: it requires its marker, and "+disks[0]+" on this machine holds none\n") ||
		!strings.Contains(added.stderr, "to use it: mount the disk that holds its marker at "+disks[0]) {
		t.Errorf("storage add of a folder of a disk that requires its marker and holds none = %+v, want it refused", added)
	}
	if _, err := os.Lstat(filepath.Join(disks[0], localfs.MarkerName)); !os.IsNotExist(err) {
		t.Errorf("the disk was marked: %v", err)
	}
	if shown := runAgainstOn(t, h, listener, "show", "work:lab"); !strings.Contains(shown.stderr, "work:lab is not registered") {
		t.Errorf("show work:lab = %+v, want it not registered", shown)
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
	other := addFarRemote(t, h, listener, disks[1])
	t.Setenv(machineVariable, "devbox")
	mustRunOn(t, h, listener,
		[]string{"storage", "add", disks[0], "--slug", "work"},
		[]string{"register", "work:atlas", "--no-refresh"},
	)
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
	refuse := refuseMatching(
		func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/path/refresh/begin") },
		http.StatusConflict,
		`{"error": {"code": "PATH_REFRESH_CONFLICT", "message": "a refresh is running", "details": {}, "request_id": "req-7"}}`,
	)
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
	mustRunOn(t, h, listener,
		[]string{"storage", "add", disks[0], "--slug", "work"},
		[]string{"inventory", "create", "work"},
	)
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
	mustRunOn(t, h, listener,
		[]string{"machine", "edit", "--slug", "devbox"},
		[]string{"storage", "add", disks[0], "--slug", "work"},
	)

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
	mustRunOn(t, h, listener,
		[]string{"machine", "edit", "--slug", "elsewhere"},
		[]string{"storage", "add", disks[1], "--slug", "gone"},
	)
	t.Setenv(machineVariable, "devbox")
	mustRunOn(t, h, listener, []string{"register", "gone:x", "--no-refresh"})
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
	mustRunOn(t, h, listener,
		[]string{"storage", "add", disks[0], "--slug", "zeta"},
		[]string{"storage", "add", disks[1], "--slug", "alpha"},
	)

	refused := runAgainstOn(t, h, listener, "machine", "refresh", "--no-wait")
	if refused.exit != 1 || !strings.Contains(refused.stderr, "--no-wait cannot leave the listings to the server") {
		t.Errorf("machine refresh --no-wait = %+v", refused)
	}

	run := runAgainstOn(t, h, listener, "machine", "refresh", "-o", "json")
	refreshed := decoded[apiv1.MachineRefresh](t, run)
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
	mustRunOn(t, h, listener, []string{"storage", "add", disks[0], "--slug", "work"})

	required := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/storage") {
			requireMarker(w, r, forward)
			return
		}
		forward.ServeHTTP(w, r)
	}
	front, _ := proxied(t, listener, required)
	missing := runAgainstOn(t, h, front, "inventory", "create", "work", "-o", "json")
	if missing.exit != 1 || !strings.Contains(missing.stderr, `"reason": "marker_missing"`) {
		t.Errorf("inventory create of a disk that requires its marker and holds none = %+v", missing)
	}

	other := addFarRemote(t, h, listener, disks[1])
	marker := filepath.Join(disks[0], localfs.MarkerName)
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

	refuse := refuseMatching(
		func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/inventories/commit") },
		http.StatusConflict,
		`{"error": {"code": "INVENTORY_ACTIVE", "message": "a listing is running", "details": {"storage_id": "x"}, "request_id": "req-1"}}`,
	)
	front, _ = proxied(t, listener, refuse)
	sent := runAgainstOn(t, h, front, "machine", "refresh", "-o", "json")
	var items apiv1.MachineRefresh
	if err := json.Unmarshal([]byte(sent.stdout), &items); err != nil || len(items.Items) != 1 || items.Items[0].Error == nil ||
		items.Items[0].Error.RequestID == nil || *items.Items[0].Error.RequestID != "req-1" {
		t.Errorf("machine refresh whose listing was refused = %+v: %v", sent, err)
	}
}

// TestVarveMachineReadsAMarkedDiskOnlyByItsMarker takes away the files and the
// marker of a disk added with --write-marker, as when the disk is not mounted.
// Every command that lists or refreshes it is refused, and the good listing
// stays in use.
func TestVarveMachineReadsAMarkedDiskOnlyByItsMarker(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv(machineVariable, "devbox")
	file := filepath.Join(disks[0], "atlas", "a.bin")
	if err := os.Mkdir(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRunOn(t, h, listener,
		[]string{"storage", "add", disks[0], "--slug", "work", "--write-marker"},
		[]string{"register", "work:atlas"},
		[]string{"inventory", "create", "work"},
		[]string{"machine", "check"},
	)
	before := runAgainstOn(t, h, listener, "storage", "show", "work").stdout
	if !strings.Contains(before, "Marker:               required\n") {
		t.Errorf("storage show work = %s, want its marker required", before)
	}
	listed := runAgainstOn(t, h, listener, "inventory", "list", "work").stdout

	if err := os.RemoveAll(filepath.Dir(file)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(disks[0], localfs.MarkerName)); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"inventory", "create", "work"},
		{"refresh", "work:"},
		{"refresh", "work:atlas"},
		{"du", "--refresh", "work:atlas"},
	} {
		refused := runAgainstOn(t, h, listener, args...)
		if refused.exit != 1 || !strings.Contains(refused.stderr, "work cannot be reached: it requires its marker, and "+disks[0]+" on this machine holds none\n") {
			t.Errorf("%q = %+v, want it refused for the marker", args, refused)
		}
	}
	for action, want := range map[string]string{
		"refresh": "work: error: work cannot be reached: it requires its marker",
		"check":   "its disk has no marker",
	} {
		if refused := runAgainstOn(t, h, listener, "machine", action); refused.exit != 1 || !strings.Contains(refused.stdout, want) {
			t.Errorf("machine %s = %+v, want it to report the marker", action, refused)
		}
	}
	if after := runAgainstOn(t, h, listener, "storage", "show", "work").stdout; after != before {
		t.Errorf("storage show work = %s, want what it was: %s", after, before)
	}
	if after := runAgainstOn(t, h, listener, "inventory", "list", "work").stdout; after != listed {
		t.Errorf("inventory list work = %s, want the good listing alone, in use: %s", after, listed)
	}

	// Another disk takes its place for good, as the refusal says to do it.
	id := workID(t, h, listener)
	marker := filepath.Join(disks[0], localfs.MarkerName)
	refused := runAgainstOn(t, h, listener, "refresh", "work:")
	if want := "\n  to use another disk in its place: write the line " + id + " alone into the file .varveio-fs at its top, then run varve storage add " + disks[0] + "\n"; !strings.Contains(refused.stderr, want) {
		t.Errorf("refresh work: = %+v, want %q", refused, want)
	}
	for _, unreadable := range []string{"", "not an ID\n"} {
		if err := os.WriteFile(marker, []byte(unreadable), 0o644); err != nil {
			t.Fatal(err)
		}
		refused := runAgainstOn(t, h, listener, "refresh", "work:")
		if want := "\n  if it is its disk: make .varveio-fs at the top of " + disks[0] + " a plain file that holds the line " + id + " alone, then run the command again\n"; refused.exit != 1 || !strings.Contains(refused.stderr, want) {
			t.Errorf("refresh work: with the marker %q = %+v, want exit 1 and %q", unreadable, refused, want)
		}
	}
	if err := os.WriteFile(marker, []byte(id+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disks[0], "new.bin"), make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRunOn(t, h, listener, []string{"storage", "add", disks[0]}, []string{"inventory", "create", "work"})
}

// workID is the ID of the storage work.
func workID(t *testing.T, h host, listener *httptest.Server) string {
	t.Helper()
	var shown apiv1.Storage
	if err := json.Unmarshal([]byte(runAgainstOn(t, h, listener, "storage", "show", "work", "-o", "json").stdout), &shown); err != nil {
		t.Fatal(err)
	}
	return string(shown.ID)
}

// TestVarveMachineKeepsAListingWithFiles lists a disk that never had a marker
// once it is empty. The listing is kept and not put in use, and inventory use
// puts it in use.
func TestVarveMachineKeepsAListingWithFiles(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv(machineVariable, "devbox")
	file := filepath.Join(disks[0], "a.bin")
	if err := os.WriteFile(file, make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRunOn(t, h, listener,
		[]string{"storage", "add", disks[0], "--slug", "work"},
		[]string{"inventory", "create", "work"},
	)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}

	listed := runAgainstOn(t, h, listener, "inventory", "create", "work")
	id, _, _ := strings.Cut(listed.stdout, " ")
	if want := "error: " + id + " was not put in use: it lists no files, and the inventory in use has some\n  if its disk is not mounted at " + disks[0] + ": mount it, then run the command again\n  if its files are gone: varve inventory use " + id; listed.exit != 1 || !strings.Contains(listed.stderr, want) {
		t.Errorf("inventory create of the empty disk = %+v, want exit 1 and %q", listed, want)
	}
	if usage := runAgainstOn(t, h, listener, "du", "work:"); !strings.Contains(usage.stdout, "work:      1  ") {
		t.Errorf("du work: = %+v, want the listing with a file", usage)
	}
	mustRunOn(t, h, listener, []string{"inventory", "use", id})
}

// TestAListingOfSystemFilesAloneKeepsTheFilesInUse lists a new disk in the place
// of one with files, which holds only what a system puts at the top of a disk by
// itself, by the server and on this machine for it. The listing records those
// files, and is not put in use. One file of the user's puts it in use, and
// system files alone take the place of system files alone.
func TestAListingOfSystemFilesAloneKeepsTheFilesInUse(t *testing.T) {
	for _, mode := range []struct{ name, machine string }{{"server", ""}, {"client", "devbox"}} {
		for _, system := range []string{"System Volume Information/IndexerVolumeGuid", "$RECYCLE.BIN/S-1-5-18/desktop.ini"} {
			t.Run(mode.name+" "+strings.Split(system, "/")[0], func(t *testing.T) {
				disks, listener := newMachineRecord(t)
				h := disksHost(disks)
				t.Setenv("TMPDIR", t.TempDir())
				t.Setenv(machineVariable, mode.machine)
				plant := func(name string) {
					t.Helper()
					file := filepath.Join(disks[0], filepath.FromSlash(name))
					if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(file, make([]byte, 5000), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				plant(system)
				created := []string{"inventory", "create", "work"}
				mustRunOn(t, h, listener, []string{"storage", "add", disks[0], "--slug", "work"}, created, created)

				plant("lab/a.bin")
				mustRunOn(t, h, listener, created)
				inUse := func() string {
					var shown apiv1.Storage
					if err := json.Unmarshal([]byte(runAgainstOn(t, h, listener, "storage", "show", "work", "-o", "json").stdout), &shown); err != nil || shown.InventoryID == nil {
						t.Fatalf("storage show work = %+v, %v, want an inventory in use", shown, err)
					}
					return string(*shown.InventoryID)
				}
				good := inUse()

				if err := os.RemoveAll(filepath.Join(disks[0], "lab")); err != nil {
					t.Fatal(err)
				}
				for _, args := range [][]string{created, {"refresh", "work:"}} {
					listed := runAgainstOn(t, h, listener, args...)
					if want := " was not put in use: it lists no files of your own, and the inventory in use has some\n  if its disk is not mounted at " + disks[0] + ": mount it, then run the command again\n  if its files are gone: varve inventory use inv_"; listed.exit != 1 || !strings.Contains(listed.stderr, want) {
						t.Errorf("%q = %+v, want exit 1 and %q", args, listed, want)
					}
					if args[0] == "inventory" && !strings.Contains(listed.stdout, "completed (1 file, ") {
						t.Errorf("%q = %+v, want the system's file listed", args, listed)
					}
				}
				if got := inUse(); got != good {
					t.Errorf("in use = %s, want %s", got, good)
				}

				plant("mine.bin")
				mustRunOn(t, h, listener, created)
				if got := inUse(); got == good {
					t.Errorf("in use = %s, want the listing with a file of the user's", got)
				}
			})
		}
	}
}

// TestAListingOfSystemFilesAloneKeepsAnUnreadableOne puts no listing of system
// files alone in the place of one that cannot be read, which may list others.
func TestAListingOfSystemFilesAloneKeepsAnUnreadableOne(t *testing.T) {
	home := t.TempDir()
	disks, listener := otherMachineRecord(t, service.Home(home))
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	system := filepath.Join(disks[0], "System Volume Information")
	if err := os.Mkdir(system, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(system, "IndexerVolumeGuid"), make([]byte, 76), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRunOn(t, h, listener,
		[]string{"storage", "add", disks[0], "--slug", "work"},
		[]string{"inventory", "create", "work"},
	)
	manifests, err := filepath.Glob(filepath.Join(home, "inventories", "*", "*", "manifest.json"))
	if err != nil || len(manifests) != 1 {
		t.Fatalf("manifests = %q, %v, want one", manifests, err)
	}
	if err := os.Remove(manifests[0]); err != nil {
		t.Fatal(err)
	}

	listed := runAgainstOn(t, h, listener, "inventory", "create", "work")
	if want := " was not put in use: it lists no files of your own, and the inventory in use has some\n"; listed.exit != 1 || !strings.Contains(listed.stderr, want) {
		t.Errorf("inventory create work = %+v, want exit 1 and %q", listed, want)
	}
}

// TestVarveMachineKeepsTheFilesOfAnEmptiedDisk refreshes one folder of a disk
// that never had a marker once the disk is empty, as when it is not mounted.
// Every such refresh is refused and
// takes no file out of the listing in use, nor does a listing then replace it.
func TestVarveMachineKeepsTheFilesOfAnEmptiedDisk(t *testing.T) {
	for _, test := range []struct {
		name   string
		files  []string
		inUse  string
		remain bool
		// locked is a folder left that Varve may not read, and unread what the
		// refusal says of it.
		locked, unread string
	}{
		{name: "all in the folder", files: []string{"lab/a.bin", "lab/sub/b.bin"}, inUse: "Files:        2\n"},
		{name: "some elsewhere", files: []string{"lab/a.bin", "lab/sub/b.bin", "c.bin"}, inUse: "Files:        3\n"},
		{name: "folders left", files: []string{"lab/a.bin", "lab/sub/b.bin", "c.bin"}, inUse: "Files:        3\n", remain: true},
		{name: "a new disk's own folder left", files: []string{"lab/a.bin", "lab/sub/b.bin", "c.bin"}, inUse: "Files:        3\n", locked: "lost+found"},
		{name: "a folder left that cannot be read", files: []string{"lab/a.bin", "lab/sub/b.bin", "c.bin"}, inUse: "Files:        3\n", locked: "private", unread: "work:private"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.locked != "" && os.Geteuid() == 0 {
				t.Skip("root reads any folder")
			}
			disks, listener := newMachineRecord(t)
			h := disksHost(disks)
			t.Setenv("TMPDIR", t.TempDir())
			t.Setenv(machineVariable, "devbox")
			for _, name := range test.files {
				file := filepath.Join(disks[0], filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, make([]byte, 5000), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			mustRunOn(t, h, listener,
				[]string{"storage", "add", disks[0], "--slug", "work"},
				[]string{"register", "work:lab"},
				[]string{"inventory", "create", "work"},
			)
			measured := runAgainstOn(t, h, listener, "show", "work:lab", "-o", "json").stdout
			id, _, _ := strings.Cut(runAgainstOn(t, h, listener, "inventory", "list", "work", "--no-header", "-o", "tsv").stdout, "\t")

			entries, err := os.ReadDir(disks[0])
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if err := os.RemoveAll(filepath.Join(disks[0], entry.Name())); err != nil {
					t.Fatal(err)
				}
			}
			if test.remain {
				if err := os.MkdirAll(filepath.Join(disks[0], "lab", "sub"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			found, readable := "no files were found", ""
			if test.locked != "" {
				locked := filepath.Join(disks[0], test.locked)
				if err := os.Mkdir(locked, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
			}
			if test.unread != "" {
				found += " (" + test.unread + " could not be read)"
				readable = "  if " + test.unread + " holds files: run Varve as a user that can read it\n"
			}

			refreshes := [][]string{
				{"refresh", "work:lab"},
				{"ls", "work:lab", "--refresh"},
				{"du", "work:lab", "--refresh"},
				{"patterns", "work:lab", "--refresh"},
			}
			if test.remain {
				// It is not registered.
				refreshes = append(refreshes, []string{"refresh", "work:lab/sub"})
			}
			for _, args := range refreshes {
				refused := runAgainstOn(t, h, listener, args...)
				if want := " was not refreshed: " + found + ", and the inventory in use for work has some\n  if its disk is not mounted at " + disks[0] + ": mount it, then run the command again\n" + readable + "  if its files are gone: varve inventory create work\n"; refused.exit != 1 || !strings.Contains(refused.stderr, want) {
					t.Errorf("%q = %+v, want exit 1 and %q", args, refused, want)
				}
			}
			if shown := runAgainstOn(t, h, listener, "inventory", "create", "work"); shown.exit != 1 {
				t.Errorf("inventory create work = %+v, want it not in use", shown)
			}
			if shown := runAgainstOn(t, h, listener, "storage", "show", "work"); !strings.Contains(shown.stdout, id) {
				t.Errorf("storage show work = %+v, want %s in use", shown, id)
			}
			if shown := runAgainstOn(t, h, listener, "inventory", "show", id); !strings.Contains(shown.stdout, test.inUse) {
				t.Errorf("inventory show %s = %+v, want %s", id, shown, test.inUse)
			}
			if after := runAgainstOn(t, h, listener, "show", "work:lab", "-o", "json").stdout; after != measured {
				t.Errorf("show work:lab = %s, want what it was: %s", after, measured)
			}
		})
	}
}

// TestVarveMachineListsNothingForAReadOnlyServer checks that machine refresh
// through a read-only server is refused before anything is listed.
func TestVarveMachineListsNothingForAReadOnlyServer(t *testing.T) {
	disks, listener := newMachineRecord(t)
	setupHost := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv(machineVariable, "devbox")
	mustRunOn(t, setupHost, listener, []string{"storage", "add", disks[0], "--slug", "work"})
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
	mustRunOn(t, h, listener, []string{"storage", "add", disks[0], "--slug", "work"})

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
	mustRunOn(t, h, listener, []string{"storage", "add", disks[0], "--slug", "work"})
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
	mustRunOn(t, h, listener,
		[]string{"storage", "add", disks[0], "--slug", "work", "--write-marker"},
		[]string{"register", "work:atlas", "--no-refresh"},
	)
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

// TestVarveMachineGivesNoStepForAThirdMachinesDisk checks refusals about a
// Filesystem of far, a third machine, on devbox. Storage add run here would
// act on devbox's disk, so no refusal prints it, and each says the step is
// far's. Nothing is written on devbox's disk.
func TestVarveMachineGivesNoStepForAThirdMachinesDisk(t *testing.T) {
	disks, listener := newMachineRecord(t)
	h := disksHost(disks)
	t.Setenv("TMPDIR", t.TempDir())
	if err := os.Mkdir(filepath.Join(disks[1], "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustRunOn(t, h, listener,
		[]string{"machine", "edit", "--slug", "server"},
		[]string{"machine", "add", "far"},
		[]string{"storage", "add", disks[1], "--machine", "far", "--slug", "archive", "--write-marker"},
		[]string{"inventory", "create", "archive"},
	)
	// What is at far's path on devbox is another disk, with no marker.
	marker := filepath.Join(disks[1], localfs.MarkerName)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	front, _ := proxied(t, listener, nestedMountUsage)

	t.Setenv(machineVariable, "devbox")
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"inventory", "create", "archive"}, "  only far, the machine that has it, can write its marker\n  to run it on far: varve inventory create archive\n"},
		{[]string{"refresh", "archive:"}, "  only far, the machine that has it, can write its marker\n  to run it on far: varve refresh archive:\n"},
		{[]string{"du", "archive:data"}, "  to add that disk: only far, the machine that has it, can add it\n"},
	} {
		run := runAgainstOn(t, h, front, test.args...)
		if run.exit != 1 || strings.Contains(run.stderr, "storage add") || !strings.HasSuffix(run.stderr, test.want) {
			t.Errorf("%s with VARVE_MACHINE=devbox = %+v, want no command that adds far's disk, and %q", strings.Join(test.args, " "), run, test.want)
		}
	}
	// Nothing says which machine this is, so no step is about the marker.
	for _, named := range []string{"", "server"} {
		t.Setenv(machineVariable, named)
		for args, want := range map[string]string{
			"inventory create archive": "not of the one this record is on\n  to run it on far: varve inventory create archive\n",
			"refresh archive:":         "not of the one this record is on\n  to run it on far: varve refresh archive:\n",
			"refresh archive:data":     "\n  to run it on far: varve refresh archive:data\n",
			"du archive:data":          "\n  to add that disk: only far, the machine that has it, can add it\n",
		} {
			run := runAgainstOn(t, h, front, strings.Fields(args)...)
			if run.exit != 1 || strings.Contains(run.stderr, "marker") || strings.Contains(run.stderr, "storage add") || !strings.HasSuffix(run.stderr, want) {
				t.Errorf("%s with VARVE_MACHINE=%q = %+v, want no step that adds or marks a disk here, and %q", args, named, run, want)
			}
		}
	}
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Errorf("a marker is at %s on devbox's disk: %v", marker, err)
	}
	if filesystems := filesystemsListed(t, listener); len(filesystems) != 1 {
		t.Errorf("the record holds %d Filesystems, want archive alone", len(filesystems))
	}
}

// TestNestedMountStepOnlyForAPathThisMachineReads checks that du prints no
// storage add of a path this machine's grammar does not read as absolute. On
// Windows storage add would read a POSIX path as another.
func TestNestedMountStepOnlyForAPathThisMachineReads(t *testing.T) {
	disks, listener := newMachineRecord(t)
	t.Setenv("TMPDIR", t.TempDir())
	if err := os.Mkdir(filepath.Join(disks[1], "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"storage", "add", disks[1], "--mount-only", "--slug", "servers"},
		{"inventory", "create", "servers"},
	} {
		if run := runAgainst(t, listener, args...); run.exit != 0 {
			t.Fatalf("%v = %+v", args, run)
		}
	}
	front, _ := proxied(t, listener, nestedMountUsage)
	windows := disksHost(disks)
	windows.windows = true
	if run := runAgainstOn(t, windows, front, "du", "servers:data"); run.exit != 1 || strings.Contains(run.stderr, "storage add") {
		t.Errorf("du servers:data on another disk, on Windows = %+v, want no storage add of a POSIX path", run)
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
	mustRunOn(t, h, listener, []string{"storage", "add", removable, "--slug", "work"})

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
	var plugged atomic.Bool
	plugged.Store(true)
	var removable string
	var locate storage.MountLocator
	_, listener := newMachineRecordWith(t, func(disks [2]string) (storage.MountLocator, func(context.Context) ([]mounts.Entry, error)) {
		enclosing := disks[1]
		removable = filepath.Join(enclosing, "removable")
		if err := os.Mkdir(removable, 0o755); err != nil {
			t.Fatal(err)
		}
		locate = unpluggableLocator(enclosing, removable, &plugged)
		table := func(context.Context) ([]mounts.Entry, error) {
			return []mounts.Entry{{Mount: mounts.Mount{Point: removable, Source: "/dev/sdb1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Ticked}}, nil
		}
		return locate, table
	})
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
	table := func(disk string) func(context.Context) ([]mounts.Entry, error) {
		return func(context.Context) ([]mounts.Entry, error) {
			return []mounts.Entry{
				{Mount: mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Unticked},
				{Mount: mounts.Mount{Point: disk, Source: "/dev/sdb1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Ticked},
			}, nil
		}
	}
	disks, listener := newMachineRecordWith(t, func(disks [2]string) (storage.MountLocator, func(context.Context) ([]mounts.Entry, error)) {
		return nil, table(disks[1])
	})
	h := disksHost(disks)
	h.readMounts = table(disks[0])
	mustRunOn(t, h, listener, []string{"machine", "edit", "--slug", "server"})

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
	mustRunOn(t, h, listener,
		[]string{"machine", "edit", "--slug", "server"},
		[]string{"storage", "add", disks[1], "--mount-only", "--slug", "servers"},
		[]string{"inventory", "create", "servers"},
	)
	t.Setenv(machineVariable, "devbox")
	mustRunOn(t, h, listener,
		[]string{"storage", "add", disks[0], "--slug", "work"},
		[]string{"inventory", "create", "work"},
	)
	front, _ := proxied(t, listener, nestedMountUsage)
	for target, want := range map[string]string{
		"work:atlas":   "varve storage add " + filepath.Join(disks[0], "atlas") + " --mount-only\n",
		"servers:data": "varve storage add " + filepath.Join(disks[1], "data") + " --machine server --mount-only\n",
	} {
		if run := runAgainstOn(t, h, front, "du", target); run.exit != 1 || !strings.Contains(run.stderr, want) {
			t.Errorf("du %s on another disk = %+v, want %s", target, run, want)
		}
	}
}
