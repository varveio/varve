// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/storage"
	"golang.org/x/sys/unix"
)

// folderOpens is which files of an inventory's folder were opened, and
// which were read, while a call ran, by their paths under the folder.
type folderOpens struct {
	opened map[string]bool
	read   map[string]bool
}

// watchOpens runs run and answers the files directly in location and in
// each of its folders that were opened and read meanwhile, by whichever
// code of this process, swath's included: the kernel reports each to an
// inotify watch of the folder holding it.
func watchOpens(t *testing.T, location string, run func()) folderOpens {
	t.Helper()
	watcher, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(watcher) }()

	folders := map[int]string{}
	entries, err := os.ReadDir(location)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"."}
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	for _, name := range names {
		watch, err := unix.InotifyAddWatch(watcher, filepath.Join(location, name), unix.IN_OPEN|unix.IN_ACCESS)
		if err != nil {
			t.Fatal(err)
		}
		folders[watch] = name
	}

	run()

	opens := folderOpens{opened: map[string]bool{}, read: map[string]bool{}}
	buffer := make([]byte, 1<<16)
	for {
		size, err := unix.Read(watcher, buffer)
		if errors.Is(err, unix.EAGAIN) {
			return opens
		}
		if err != nil {
			t.Fatal(err)
		}

		for offset := 0; offset < size; {
			watch := int(int32(binary.NativeEndian.Uint32(buffer[offset:])))
			mask := binary.NativeEndian.Uint32(buffer[offset+4:])
			length := int(binary.NativeEndian.Uint32(buffer[offset+12:]))
			name := string(buffer[offset+unix.SizeofInotifyEvent : offset+unix.SizeofInotifyEvent+length])
			offset += unix.SizeofInotifyEvent + length

			if mask&unix.IN_Q_OVERFLOW != 0 {
				t.Fatal("the watch lost events")
			}
			for end := len(name); end > 0 && name[end-1] == 0; end-- {
				name = name[:end-1]
			}
			if name == "" || mask&unix.IN_ISDIR != 0 {
				continue
			}

			file := filepath.Join(folders[watch], name)
			if mask&unix.IN_OPEN != 0 {
				opens.opened[file] = true
			}
			if mask&unix.IN_ACCESS != 0 {
				opens.read[file] = true
			}
		}
	}
}

// refreshNewFolder makes the folder name with one file in the Filesystem,
// registers it and refreshes it into a version of the inventory in use.
func (record versionedRecord) refreshNewFolder(t *testing.T, name string) {
	t.Helper()
	before := record.handle(t).ManifestSHA256
	record.write(t, name+"/f.txt", 3)
	record.register(t, name, true)
	record.refresh(t, name, storage.PathRefreshRequest{})
	if record.handle(t).ManifestSHA256 == before {
		t.Fatalf("the refresh of %s wrote no version", name)
	}
}

// TestRegisterAndRefreshOpenNoMoreFilesAfterManyVersions: a register and a
// refresh of a new folder open and read no more of the inventory's files
// after 40 refreshes of other folders than after 10: the version's
// manifest and the files the folder's keys route to, not every file an
// earlier refresh wrote. Both folders sort between two folders refreshed
// before them, so their keys have neighbours of the same kind.
func TestRegisterAndRefreshOpenNoMoreFilesAfterManyVersions(t *testing.T) {
	record := newVersionedRecord(t)
	location := record.handle(t).Location

	counts := map[int]folderOpens{}
	versions := 0
	for _, mark := range []int{10, 40} {
		for ; versions < mark; versions++ {
			record.refreshNewFolder(t, fmt.Sprintf("scatter/s%02d", versions))
		}
		counts[mark] = watchOpens(t, location, func() {
			record.refreshNewFolder(t, fmt.Sprintf("scatter/s%02dx", mark/2))
		})
	}

	few, many := counts[10], counts[40]
	t.Logf("after 10 versions: %d files opened, %d read; after 40: %d opened, %d read", len(few.opened), len(few.read), len(many.opened), len(many.read))
	if len(few.opened) == 0 || len(few.read) == 0 {
		t.Fatalf("the watch saw nothing opened or read: %+v", few)
	}
	if len(many.opened) > len(few.opened) || len(many.read) > len(few.read) {
		t.Errorf("after 40 versions a register and a refresh opened %d files and read %d; after 10 versions %d and %d", len(many.opened), len(many.read), len(few.opened), len(few.read))
	}
}
