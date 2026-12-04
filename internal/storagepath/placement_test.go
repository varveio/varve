// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"
)

// placementVectors are the cases of testdata/placement-vectors.json, which
// the browser's placement test (ui/src/storage/placement.test.ts) runs too,
// so both resolve and print a machine's addresses alike.
type placementVectors struct {
	Cases []struct {
		Name        string
		Filesystems []vectorFilesystem
		Resolve     []struct {
			Path string
			Row  *vectorRow
		}
		Print []struct {
			Row       vectorRow
			Spellings *[]string
			Printed   *string
		}
		Scopes []struct {
			Path string
			Rows map[string][]Subtree
		}
	}
}

// vectorFilesystem is a Filesystem of a vector as the API sends it.
type vectorFilesystem struct {
	ID              string
	Locator         string
	BootVolumeGroup *struct {
		Firmlinks []struct {
			MachinePath    string `json:"machine_path"`
			FilesystemPath string `json:"filesystem_path"`
		}
	} `json:"boot_volume_group"`
}

// vectorRow is a row of a vector: its Filesystem's ID and its path.
type vectorRow struct {
	Filesystem string
	Path       string
}

func TestPlacementVectors(t *testing.T) {
	content, err := os.ReadFile("testdata/placement-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors placementVectors
	if err := json.Unmarshal(content, &vectors); err != nil {
		t.Fatal(err)
	}

	for _, vector := range vectors.Cases {
		t.Run(vector.Name, func(t *testing.T) {
			machine, ids := vectorMachine(vector.Filesystems)
			resolve := func(path string) *vectorRow {
				index, relative, ok := machine.Resolve(path)
				if !ok {
					return nil
				}
				return &vectorRow{Filesystem: ids[index], Path: relative}
			}

			for _, entry := range vector.Resolve {
				if got := resolve(entry.Path); !reflect.DeepEqual(got, entry.Row) {
					t.Errorf("Resolve(%q) = %+v, want %+v", entry.Path, got, entry.Row)
				}
			}

			for _, entry := range vector.Print {
				spellings := machine.Spellings(slices.Index(ids, entry.Row.Filesystem), entry.Row.Path)
				if entry.Spellings != nil && !slices.Equal(spellings, *entry.Spellings) {
					t.Errorf("Spellings(%+v) = %q, want %q", entry.Row, spellings, *entry.Spellings)
				}
				// A printer prints the first spelling that leads back to the
				// row, "" for none.
				printed, want := "", ""
				for _, spelling := range spellings {
					if ValidMachinePath(spelling) && reflect.DeepEqual(resolve(spelling), &entry.Row) {
						printed = spelling
						break
					}
				}
				if entry.Printed != nil {
					want = *entry.Printed
				}
				if printed != want {
					t.Errorf("printed %+v = %q, want %q", entry.Row, printed, want)
				}
			}

			for _, entry := range vector.Scopes {
				got := map[string][]Subtree{}
				for index, subtrees := range machine.Scope(entry.Path) {
					got[ids[index]] = subtrees
				}
				if !reflect.DeepEqual(got, entry.Rows) {
					t.Errorf("Scope(%q) = %+v, want %+v", entry.Path, got, entry.Rows)
				}
			}
		})
	}
}

// vectorMachine prepares a vector's Filesystems as the CLI prepares a
// Filesystem list, with their IDs in the same order.
func vectorMachine(vectors []vectorFilesystem) (Machine, []string) {
	ids := make([]string, len(vectors))
	filesystems := make([]MachineFilesystem, len(vectors))
	for index, filesystem := range vectors {
		ids[index] = filesystem.ID
		group := filesystem.BootVolumeGroup
		var firmlinks []Firmlink
		if group != nil {
			for _, firmlink := range group.Firmlinks {
				firmlinks = append(firmlinks, Firmlink{MachinePath: firmlink.MachinePath, FilesystemPath: firmlink.FilesystemPath})
			}
		}
		filesystems[index] = MachineFilesystemFromLocator(filesystem.Locator, false, group != nil, firmlinks)
	}

	return NewMachine(filesystems), ids
}

func TestHasBootVolumeGroup(t *testing.T) {
	if NewMachine([]MachineFilesystem{{Root: "/"}, {Root: "/a/b"}}).HasBootVolumeGroup() {
		t.Error("a machine without a boot Filesystem has a group")
	}
	if !NewMachine([]MachineFilesystem{{Root: "/System/Volumes/Data", Boot: true}}).HasBootVolumeGroup() {
		t.Error("a machine with a boot Filesystem has no group")
	}
}
