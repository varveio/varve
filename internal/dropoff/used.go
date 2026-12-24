// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

import (
	"encoding/json"
	"errors"
	"io/fs"

	"github.com/varveio/varve/internal/localfs"
)

// used is how many files an Upload drop-off has, and their bytes. It is
// kept in a file, so that no request counts the files again.
type used struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// readUsed is what place has. When no file says so, the files are counted,
// and the count is kept while place is open. It is called under the
// folder's lock.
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
	if _, open, err := readState(place, stateName); err != nil || !open {
		return has, err
	}
	return has, writeUsed(place, has)
}

// writeUsed keeps has as what place has. A failure keeps nothing, and the
// files are then counted.
func writeUsed(place *localfs.Folder, has used) error {
	content, err := json.Marshal(has)
	if err != nil {
		return err
	}
	if err := removeIfThere(place, usedName); err != nil {
		return err
	}
	if err := errors.Join(create(place, usedName, content), place.Sync()); err != nil {
		return notStored(errors.Join(err, removeIfThere(place, usedName)))
	}
	return nil
}

// count counts the files of place. A file removed meanwhile is not counted. No
// link is followed (localfs.Folder.FS): one counts as a file of its own size.
func count(place *localfs.Folder) (used, error) {
	files, err := place.Folder(filesName)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, localfs.ErrNotFolder) {
		return used{}, nil
	}
	if err != nil {
		return used{}, err
	}
	defer files.Close()

	var has used
	err = fs.WalkDir(files.FS(), ".", func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			var info fs.FileInfo
			if info, err = entry.Info(); err == nil {
				has.Files, has.Bytes = has.Files+1, has.Bytes+info.Size()
			}
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
	return has, err
}

// held is how many bytes the folder holds of files received and kept: those
// of its Upload drop-offs until they are removed, over or not. What a client
// wrote into a folder itself does not count. It is called under the folder's
// lock.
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
