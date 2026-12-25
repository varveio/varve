// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
)

// TestAddDiskStepUntypable checks that a folder on a mount that gives no
// slug, whose name cannot be typed, has the untypable step alone, with no
// --slug SLUG after it. Only on Windows can a folder's name hold such a
// character: elsewhere it is NUL alone.
func TestAddDiskStepUntypable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("no folder's name here holds a character that cannot be typed")
	}
	folder := filepath.Join(t.TempDir(), "a$b")
	point := filepath.VolumeName(folder) + string(filepath.Separator)
	t.Cleanup(localfs.UseMountLocator(func(context.Context, string) (mounts.Location, error) {
		return mounts.Location{Point: point}, nil
	}))
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}

	if got, want := addDiskStep(t.Context(), thisHost(), folder), (step{"to add its disk", untypable}); got != want {
		t.Errorf("step = %+v, want %+v", got, want)
	}
}

// TestPathLinesShowEdgeSpaces checks that storage show's Path and machine
// mounts' PATH print a space at the end of a component as \u{20}.
func TestPathLinesShowEdgeSpaces(t *testing.T) {
	const machine = "mch_d6jc2rofctc5g3p2m7f0"
	s := &session{app: &app{host: thisHost()}, machines: map[string]apiv1.Machine{machine: {Slug: "devbox"}}}
	disk := apiv1.Storage{Kind: apiv1.StorageKindFilesystem, Settings: filesystemSettingsFixture(apiv1.FilesystemSettings{MachineID: machine, Path: "/mnt/disk "})}
	if got := storageDetails(t.Context(), s, disk, machineMarks{}, false); !slices.Contains(got, field{"Path", `/mnt/disk\u{20}`}) {
		t.Errorf("storage show lines = %v, want Path /mnt/disk\\u{20}", got)
	}

	if got := mountColumns(t.Context(), s)[0].text(apiv1.Mount{Path: "/mnt/disk "}); got != `/mnt/disk\u{20}` {
		t.Errorf("PATH = %q, want /mnt/disk\\u{20}", got)
	}

	const storedPath = "/mnt/signed?sig=DEMO_TOKEN "
	disk.Settings = filesystemSettingsFixture(apiv1.FilesystemSettings{MachineID: machine, Path: storedPath})
	const shown = `/mnt/signed?sig=DEMO_TOKEN\u{20}`
	if got := storageDetails(t.Context(), s, disk, machineMarks{}, false); !slices.Contains(got, field{"Path", shown}) {
		t.Errorf("storage show lines = %v, want Path %s", got, shown)
	}
}
