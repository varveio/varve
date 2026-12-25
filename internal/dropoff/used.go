// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

import (
	"encoding/json"
	"errors"
	"io/fs"

	"github.com/varveio/varve/internal/localfs"
)

// used records the file count and byte total of an Upload drop-off.
type used struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// readUsed returns the usage of place. If used is missing, it recounts files
// and caches the result while place still holds files or remains open so
// subsequent scans do not repeat directory walks.
func readUsed(place *localfs.Folder) (used, error) {
	content, err := read(place, usedName)
	var has used
	if err == nil && json.Unmarshal(content, &has) == nil {
		return has, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return used{}, err
	}
	has, err = count(place)
	if err != nil {
		return used{}, err
	}
	_, open, err := readState(place, stateName)
	if err != nil {
		return has, err
	}
	if !open {
		// Cache non-empty ended drop-offs too; empty ones are already being
		// deleted or have no files directory to walk.
		if has.Files == 0 {
			return has, nil
		}
		_, ended, err := readState(place, endedName)
		if err != nil || !ended {
			return has, err
		}
	}
	if err := writeUsed(place, has); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return has, err
	}
	return has, nil
}

// writeUsed persists has in place's used file. On failure it removes any partial
// file so the next caller recounts.
func writeUsed(place *localfs.Folder, has used) error {
	content, err := json.Marshal(has)
	if err != nil {
		return err
	}
	if err := removeIfThere(place, usedName); err != nil {
		return err
	}
	if err := create(place, usedName, content); err != nil {
		return notStored(errors.Join(err, removeIfThere(place, usedName)))
	}
	return nil
}

// count counts all files under place/files, ignoring entries removed
// concurrently. A symlink counts as one file of its own size without following
// it.
func count(place *localfs.Folder) (used, error) {
	files, err := place.Folder(filesName)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, localfs.ErrNotFolder) {
		return used{}, nil
	}
	if err != nil {
		return used{}, err
	}
	defer files.Close()
	return countFolder(files)
}

func countFolder(folder *localfs.Folder) (used, error) {
	entries, err := folder.Entries()
	if errors.Is(err, fs.ErrNotExist) {
		return used{}, nil
	}
	if err != nil {
		return used{}, err
	}
	var has used
	for _, entry := range entries {
		if entry.IsDir() {
			sub, err := folder.Folder(entry.Name())
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return used{}, err
			}
			subUsed, err := countFolder(sub)
			err = errors.Join(err, sub.Close())
			if err != nil {
				return used{}, err
			}
			has.Files += subUsed.Files
			has.Bytes += subUsed.Bytes
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return used{}, err
		}
		has.Files++
		has.Bytes += info.Size()
	}
	return has, nil
}

// held returns total bytes stored across all Upload drop-offs, open or ended,
// until their files are removed. ServerFolder drop-offs are excluded.
func held(top *localfs.Folder) (int64, error) {
	var total int64
	err := eachPlace(top, func(_ string, place *localfs.Folder) error {
		state, there, err := readState(place, stateName)
		if err == nil && !there {
			state, there, err = readState(place, endedName)
		}
		if err != nil || there && state.Kind != Upload {
			return err
		}
		has, err := readUsed(place)
		total += has.Bytes
		return err
	})
	return total, err
}
