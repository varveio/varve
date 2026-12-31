// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

const (
	sandboxID      = "mch_d6jc2v8fctc5g3p2m7k0"
	sandboxMachine = `{"id":"` + sandboxID + `","slug":"sandbox"}`
	scratchID      = "fs_d6jc2t8fctc5g3p2m7h0"
)

// diskMountLocator treats each folder in disks as the top of its own mount.
func diskMountLocator(disks ...string) storage.MountLocator {
	return func(_ context.Context, directory string) (mounts.Location, error) {
		for index, disk := range disks {
			relative, err := filepath.Rel(disk, directory)
			if err != nil || strings.HasPrefix(relative, "..") {
				continue
			}
			if relative == "." {
				relative = ""
			}
			return mounts.Location{Point: disk, Path: filepath.ToSlash(relative), Mount: "disk" + string(rune('0'+index))}, nil
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}
}

// otherMachineDisks creates two temporary folders standing for disks of this
// machine.
func otherMachineDisks(t *testing.T) (disks [2]string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses POSIX mounts")
	}
	for index := range disks {
		disks[index] = testtemp.NewDisk(t).Path
	}

	return disks
}

// disksHost is thisHost with the disks of otherMachineDisks: each disk is the
// top of its own mount, and a folder outside them is on another device, as it
// is on another mount.
func disksHost(disks [2]string) host {
	h := thisHost()
	h.locateMount = diskMountLocator(disks[:]...)
	h.deviceOf = func(path string) (uint64, error) {
		device, err := localfs.DeviceOf(path)
		for _, disk := range disks {
			if relative, relErr := filepath.Rel(disk, path); relErr == nil && !strings.HasPrefix(relative, "..") {
				return device, err
			}
		}
		return device + 1, err
	}
	return h
}

// scratchOn is the stand-in's Filesystem scratch of the machine id, at path.
func scratchOn(path, id string, markerRequired bool) string {
	return `{"id":"` + scratchID + `","slug":"scratch","kind":"filesystem","live_listing":true,"inventory_retention":"two","reader":null,` +
		`"filesystem":{"path":` + strconv.Quote(path) + `,"machine_id":"` + id + `","marker_required":` + strconv.FormatBool(markerRequired) + `}}`
}

// sandboxRoutes are the answers of a server whose own machine is devbox and
// whose record has the machine sandbox, with those of more.
func sandboxRoutes(more map[string][]standInAnswer) map[string][]standInAnswer {
	routes := map[string][]standInAnswer{
		"GET /api/v1/record":           {ok(`{"own_machine":` + standInMachine + `}`)},
		"GET /api/v1/machines/devbox":  {ok(standInMachine)},
		"GET /api/v1/machines/sandbox": {ok(sandboxMachine)},
	}
	maps.Copy(routes, more)
	return routes
}

// TestStorageAddMachineWritesTheMarkerHere checks that storage add --machine
// asks the server for no marker and writes it here, with the ID the server
// answers, then has it record that the disk requires it. A later command places a path by that marker, and the same add
// again finds it in place.
func TestStorageAddMachineWritesTheMarkerHere(t *testing.T) {
	disks := otherMachineDisks(t)
	h := disksHost(disks)
	root := disks[0]
	atlas := filepath.Join(root, "atlas")
	if err := os.Mkdir(atlas, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, localfs.MarkerName)
	scratch, marked := scratchOn(root, sandboxID, false), scratchOn(root, sandboxID, true)
	const getPath = "GET /api/v1/storage/" + scratchID + "/path"
	server, stand := serveRoutes(t, sandboxRoutes(map[string][]standInAnswer{
		"GET /api/v1/record": {ok(`{"own_machine":null}`)},
		"POST /api/v1/storage": {
			{http.StatusCreated, `{"created":true,"marker":null,"registration_result":null,"storage":` + scratch + `}`},
			ok(`{"created":false,"marker":null,"registration_result":null,"storage":` + marked + `}`),
		},
		"GET /api/v1/storage/scratch":      {ok(scratch)},
		"GET /api/v1/storage/" + scratchID: {ok(scratch)},
		getPath:                            {ok(`{"storage_id":"` + scratchID + `","path":"atlas","registered_at":"2026-11-24T03:10:00.000000000Z"}`)},
	}))

	added := runAgainstOn(t, h, server, "storage", "add", root, "--machine", "sandbox", "--slug", "scratch", "--write-marker")
	if added.exit != 0 || !strings.HasPrefix(added.stdout, "Added Filesystem scratch\n") || !strings.HasSuffix(added.stdout, "Wrote marker "+marker+"\n") ||
		!strings.Contains(added.stdout, "Marker:               required\n") {
		t.Fatalf("storage add = %+v", added)
	}
	if content, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(content)) != scratchID {
		t.Fatalf("marker = %q, %v; want %s", content, err, scratchID)
	}

	t.Setenv("VARVE_PATH_MAP", "")
	shown := commandRun{stdout: "Path:           scratch:atlas\nRegistered:     2026-11-24 03:10 UTC\nPath measured:  never\n"}
	runAgainstOn(t, h, server, "show", "scratch:atlas").check(t, shown)
	runAgainstOn(t, h, server, "show", atlas).check(t, shown)
	if asked := stand.queries(getPath); len(asked) != 2 || !strings.Contains(asked[0], "path=atlas") || asked[1] != asked[0] {
		t.Errorf("show asked for %q, want atlas both times", asked)
	}

	again := runAgainstOn(t, h, server, "storage", "add", root, "--machine", "sandbox", "--write-marker")
	if again.exit != 0 || !strings.HasPrefix(again.stdout, "Filesystem scratch is already added\n") || !strings.HasSuffix(again.stdout, "Marker already at "+marker+"\n") {
		t.Errorf("storage add again = %+v", again)
	}
	result := decoded[apiv1.CreateStorageResult](t, runAgainstOn(t, h, server, "storage", "add", root, "--machine", "sandbox", "--write-marker", "-o", "json"))
	if result.Marker == nil || result.Marker.Outcome != apiv1.MarkerOutcomeOutcomePresent || result.Marker.Path != marker || result.Storage.ID != scratchID {
		t.Errorf("storage add -o json = %+v, want %s and its marker in place", result, scratchID)
	}

	found := `POST /api/v1/storage {"filesystem":{"machine_id":"` + sandboxID + `","marker_id":"` + scratchID + `","path":` + strconv.Quote(root) + `}}`
	sameWrites(t, stand,
		`POST /api/v1/storage {"filesystem":{"machine_id":"`+sandboxID+`","path":`+strconv.Quote(root)+`},"slug":"scratch"}`,
		found, found, found,
	)
}

// TestStorageAddMachineChecksTheDiskHere refuses, before any write, a PATH
// that is no folder or no mount top, and one whose marker names another
// Filesystem. A Filesystem recorded at another path gets no step that moves
// it: storage edit moves no disk of another machine.
func TestStorageAddMachineChecksTheDiskHere(t *testing.T) {
	disks := otherMachineDisks(t)
	h := disksHost(disks)
	inside, missing := filepath.Join(disks[0], "atlas"), filepath.Join(disks[0], "missing")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(disks[1], localfs.MarkerName)
	const unknown = "fs_d6jc2s8fctc5g3p2m7g0"
	server, stand := serveRoutes(t, sandboxRoutes(map[string][]standInAnswer{
		"GET /api/v1/storage/" + unknown:   {refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage":"`+unknown+`"}`)},
		"GET /api/v1/storage/" + scratchID: {ok(scratchOn(disks[0], sandboxID, false))},
	}))

	for _, test := range []struct {
		name   string
		path   string
		marker string
		stderr string
	}{
		{"below the top", inside, unknown, inside + " is not the top of a mount; its disk is mounted at " + disks[0]},
		{"no folder", missing, unknown, missing + " is not an existing folder on this machine, or is reached through a symbolic link"},
		{"no folder, and a name that may hold a credential", "KEY:SECRET@bucket", unknown, "[redacted]@bucket is not an existing folder on this machine, or is reached through a symbolic link"},
		{"a name too long to look for, that may hold a credential", "KEY:" + strings.Repeat("SECRET", 50) + "@bucket", unknown, "[redacted]@bucket could not be opened on this machine"},
		{"an unknown marker", disks[1], unknown, "the marker " + marker + " names " + unknown + ", which this record does not have; if the disk is a copy or comes from another record, remove the file by hand"},
		{"a marker of a disk recorded elsewhere", disks[1], scratchID, "the marker " + marker + " names the Filesystem scratch, which is recorded at " + disks[0]},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(marker, []byte(test.marker+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runAgainstOn(t, h, server, "storage", "add", test.path, "--machine", "sandbox", "--write-marker").check(t, commandRun{exit: 1, stderr: "error: " + test.stderr + "\n"})
			if content, err := os.ReadFile(marker); err != nil || string(content) != test.marker+"\n" {
				t.Errorf("marker = %q, %v; want it left alone", content, err)
			}
		})
	}
	sameWrites(t, stand)
	if _, err := os.Lstat(filepath.Join(disks[0], localfs.MarkerName)); !os.IsNotExist(err) {
		t.Errorf("a marker was written at %s: %v", disks[0], err)
	}
}

// TestStorageAddMachineOfTheServersOwn checks that --machine naming the
// record's own machine adds as without it. The server writes the marker, and
// the command writes none here.
func TestStorageAddMachineOfTheServersOwn(t *testing.T) {
	disks := otherMachineDisks(t)
	marker := filepath.Join(disks[0], localfs.MarkerName)
	server, stand := serveRoutes(t, sandboxRoutes(map[string][]standInAnswer{
		"POST /api/v1/storage": {{http.StatusCreated, `{"created":true,"marker":{"outcome":"written","path":` + strconv.Quote(marker) + `},"registration_result":null,` +
			`"storage":` + scratchOn(disks[0], fixtureMachineID, true) + `}`}},
	}))

	result := decoded[apiv1.CreateStorageResult](t, runAgainst(t, server, "storage", "add", disks[0], "--machine", "devbox", "--slug", "scratch", "--write-marker", "-o", "json"))
	settings := result.Storage.Filesystem
	if settings == nil || settings.MachineID != fixtureMachineID || !settings.MarkerRequired || result.Marker == nil || result.Marker.Outcome != apiv1.MarkerOutcomeOutcomeWritten {
		t.Errorf("storage add = %+v, want the server's own marker written", result)
	}
	sameWrites(t, stand, `POST /api/v1/storage {"filesystem":{"machine_id":"`+fixtureMachineID+`","path":`+strconv.Quote(disks[0])+`,"write_marker":true},"slug":"scratch"}`)
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Errorf("the command wrote a marker at %s: %v", disks[0], err)
	}
}

// TestStorageAddVarveMachine checks that VARVE_MACHINE names the machine of a
// PATH added without --machine, which wins over it. A URI ignores the
// variable, and a malformed value is a usage error before any request.
func TestStorageAddVarveMachine(t *testing.T) {
	disks := otherMachineDisks(t)
	h := disksHost(disks)
	scratch := scratchOn(disks[0], sandboxID, false)
	server, stand := serveRoutes(t, sandboxRoutes(map[string][]standInAnswer{
		"POST /api/v1/storage": {
			{http.StatusCreated, `{"created":true,"storage":` + scratch + `}`},
			ok(`{"created":false,"storage":` + scratchOn(disks[0], sandboxID, true) + `}`),
			ok(`{"created":false,"storage":` + scratchOn(disks[0], sandboxID, true) + `}`),
			{http.StatusCreated, `{"created":true,"storage":` + standInArchive + `}`},
		},
		"GET /api/v1/storage/" + scratchID: {ok(scratch)},
	}))

	t.Setenv("VARVE_MACHINE", "sandbox")
	added := decoded[apiv1.CreateStorageResult](t, runAgainstOn(t, h, server, "storage", "add", disks[0], "--slug", "scratch", "--write-marker", "-o", "json"))
	if !added.Created || !added.Storage.Filesystem.MarkerRequired {
		t.Errorf("storage add -o json = %+v, want scratch created, and its marker required once it is written", added)
	}
	if content, err := os.ReadFile(filepath.Join(disks[0], localfs.MarkerName)); err != nil || strings.TrimSpace(string(content)) != scratchID {
		t.Errorf("marker = %q, %v; want %s written here", content, err, scratchID)
	}

	// The record has no machine elsewhere: an add that asked for it fails.
	t.Setenv("VARVE_MACHINE", "elsewhere")
	decoded[apiv1.CreateStorageResult](t, runAgainstOn(t, h, server, "storage", "add", disks[0], "--machine", "sandbox", "-o", "json"))
	decoded[apiv1.CreateStorageResult](t, runAgainstOn(t, h, server, "storage", "add", "gs://example-archive", "--slug", "archive", "-o", "json"))
	found := `POST /api/v1/storage {"filesystem":{"machine_id":"` + sandboxID + `","marker_id":"` + scratchID + `","path":` + strconv.Quote(disks[0]) + `}}`
	sameWrites(t, stand,
		`POST /api/v1/storage {"filesystem":{"machine_id":"`+sandboxID+`","path":`+strconv.Quote(disks[0])+`},"slug":"scratch"}`,
		found, found,
		`POST /api/v1/storage {"slug":"archive","uri":"gs://example-archive"}`,
	)

	t.Setenv("VARVE_MACHINE", "a/b")
	server, stand = serveRoutes(t, sandboxRoutes(nil))
	refused := runAgainstOn(t, h, server, "storage", "add", disks[1])
	if refused.exit != exitUsage || !strings.Contains(refused.stderr, `VARVE_MACHINE "a/b" is not a machine's slug or ID`) {
		t.Errorf("storage add with VARVE_MACHINE=a/b = %+v, want exit 2", refused)
	}
	if len(stand.sent) != 0 {
		t.Errorf("sent %+v, want no request", stand.sent)
	}
}

// TestStorageAddMachineOfAFolderItCannotOpen adds a folder this machine has no
// permission to open. The folder is there, so the refusal is UNAVAILABLE, and
// not that of a path that names no folder.
func TestStorageAddMachineOfAFolderItCannotOpen(t *testing.T) {
	disks := otherMachineDisks(t)
	h := disksHost(disks)
	shut := filepath.Join(disks[0], "shut")
	if err := os.MkdirAll(filepath.Join(shut, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shut, 0o755) })
	if _, err := os.ReadDir(shut); err == nil {
		t.Skip("a folder without permissions can be read here")
	}
	server, stand := serveRoutes(t, sandboxRoutes(nil))

	run := runAgainstOn(t, h, server, "storage", "add", filepath.Join(shut, "in"), "--machine", "sandbox", "-o", "json")
	if run.exit != 1 || !strings.Contains(run.stderr, `"code": "UNAVAILABLE"`) {
		t.Errorf("storage add of a folder it cannot open = %+v, want UNAVAILABLE", run)
	}
	sameWrites(t, stand)
}

type sealedMacBootDisk struct {
	dataPoint string
}

func (d sealedMacBootDisk) DataVolume(context.Context) (mounts.DataVolume, error) {
	return mounts.DataVolume{Point: d.dataPoint}, nil
}

func (d sealedMacBootDisk) Firmlinks(context.Context, mounts.DataVolume) ([]mounts.Firmlink, error) {
	return nil, nil
}

// TestStorageAddMachineRefusesSealedMacOSSystemVolume refuses adding / with
// --machine on a macOS boot disk that has a Data volume, pointing to the Data
// volume without sending any write to the server.
func TestStorageAddMachineRefusesSealedMacOSSystemVolume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses POSIX root")
	}
	server, stand := serveRoutes(t, sandboxRoutes(nil))
	t.Setenv("VARVE_ENDPOINT", server.URL)

	var stdout, stderr bytes.Buffer
	h := thisHost()
	h.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
		if directory == "/" {
			return mounts.Location{Point: "/", Mount: "root"}, nil
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
	}
	h.bootDisk = sealedMacBootDisk{dataPoint: "/System/Volumes/Data"}
	root := newRoot(h, nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
	exit := Run(t.Context(), root, []string{"storage", "add", "/", "--machine", "sandbox"})
	got := commandRun{stdout: stdout.String(), stderr: stderr.String(), exit: exit}
	got.check(t, commandRun{
		exit:   1,
		stderr: "error: the sealed macOS system volume is not added; add the Data volume at /System/Volumes/Data\n",
	})
	sameWrites(t, stand)
}
