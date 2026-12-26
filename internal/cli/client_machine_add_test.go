// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/testtemp"
)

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
	h.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
		if directory == disks[0] {
			return mounts.Location{Point: disks[0], Mount: "swapped"}, nil
		}
		if relative, err := filepath.Rel(disks[0], directory); err == nil && !strings.HasPrefix(relative, "..") {
			return mounts.Location{Point: disks[0], Path: filepath.ToSlash(relative), Mount: "disk0"}, nil
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}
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
		swapped.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
			if directory == disks[0] {
				return top, nil
			}
			if relative, err := filepath.Rel(disks[0], directory); err == nil && !strings.HasPrefix(relative, "..") {
				return mounts.Location{Point: disks[0], Path: filepath.ToSlash(relative), Mount: "disk0"}, nil
			}
			return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
		}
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
	lost := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/paths") {
			forward.ServeHTTP(httptest.NewRecorder(), r)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		forward.ServeHTTP(w, r)
	}
	front, _ := proxied(t, listener, lost)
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
	var result apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(added.stdout), &result); err != nil || added.exit != 0 {
		t.Fatalf("storage add of a folder = %+v: %v", added, err)
	}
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
	lost := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/paths") {
			forward.ServeHTTP(httptest.NewRecorder(), r)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		forward.ServeHTTP(w, r)
	}
	front, _ := proxied(t, listener, lost)
	run := runAgainstOn(t, h, front, "storage", "add", filepath.Join(disks[0], "lab"), "--slug", "work")
	if run.exit != 1 || !strings.Contains(run.stderr, "work was added; whether its folder lab is registered is not known") ||
		!strings.Contains(run.stderr, "varve show work:lab") || !strings.Contains(run.stderr, "varve refresh work:lab") {
		t.Errorf("storage add whose registration was lost = %+v", run)
	}
	if measured := runAgainstOn(t, h, listener, "refresh", "work:lab"); measured.exit != 0 {
		t.Errorf("refresh work:lab, the step = %+v", measured)
	}

	refuse := func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/paths") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error": {"code": "FORBIDDEN", "message": "not allowed", "details": {}, "request_id": null}}`))
			return
		}
		forward.ServeHTTP(w, r)
	}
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
	if added.exit != 0 {
		t.Fatalf("storage add through another path = %+v", added)
	}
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
