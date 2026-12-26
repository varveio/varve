// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"time"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/loopback"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// host is what the command line asks of the machine it runs on. thisHost is
// the real one.
type host struct {
	// windows is whether targets are read, commands to type are written,
	// help pages are chosen, and unix sockets are refused, as on Windows.
	windows bool
	// env is the value of an environment variable, "" when it is not set.
	env func(name string) string
	now func() time.Time
	// after sends the time once the wait is over.
	after func(wait time.Duration) <-chan time.Time
	// stepsWait is how long a command waits for an endpoint when only the
	// steps it prints depend on the answer.
	stepsWait time.Duration
	// readScreen reads the terminals stdout and stderr are.
	readScreen    func(stdout, stderr io.Writer) screen
	readBuildInfo func() (*debug.BuildInfo, bool)
	// lookupLocalhost resolves localhost for a plain-HTTP endpoint.
	lookupLocalhost loopback.LookupFunc
	// transport is the base HTTP transport cloned for http:// and https://
	// endpoints; nil clones http.DefaultTransport.
	transport *http.Transport

	// readMounts reads the mount table.
	readMounts func(context.Context) ([]mounts.Entry, error)
	// bootDisk reads the running machine's macOS boot disk, when it has one.
	bootDisk storage.BootDisk
	// deviceOf is the device that holds the folder at path.
	deviceOf func(path string) (uint64, error)
	// locateMount finds the mount a directory is on. Nil uses mounts.Locate on
	// the opened directory.
	locateMount storage.MountLocator
	// locatePath finds the mount a folder is on.
	locatePath func(ctx context.Context, path string, locate localfs.OpenedLocator) (localfs.Place, error)
	// spellPath spells a path inside a Filesystem whose top is the folder root
	// as its disk does. Nil uses the host's marker disk.
	spellPath func(ctx context.Context, root, filesystemID, path string) string
	// spellTop is spellPath for a root whose top accept takes. Nil uses the
	// host's marker disk.
	spellTop func(ctx context.Context, root string, accept func(storage.TopMarker) bool, path string) string
}

// thisHost is the machine this process runs on.
func thisHost() host {
	return host{
		windows:         windowsTargetGrammar,
		env:             os.Getenv,
		now:             time.Now,
		after:           time.After,
		stepsWait:       2 * time.Second,
		readScreen:      screenOf,
		readBuildInfo:   debug.ReadBuildInfo,
		lookupLocalhost: net.DefaultResolver.LookupNetIP,
		readMounts:      mounts.Read,
		bootDisk:        mounts.ThisBootDisk{},
		deviceOf:        localfs.DeviceOf,
		locatePath:      localfs.LocatePath,
	}
}

// openedMountLocator finds the mount of an opened directory on this host.
func (h host) openedMountLocator() localfs.OpenedLocator {
	return localfs.PathMountLocator(h.locateMount)
}

// markerDisk reads and writes markers through opened folders, on the mounts
// this host has.
func (h host) markerDisk() localfs.MarkerDisk {
	return localfs.MarkerDisk{Locate: h.openedMountLocator()}
}

// spellPathWith spells path inside root using h.spellPath when set, or the
// host's marker disk.
func (h host) spellPathWith(ctx context.Context, root, filesystemID, path string) string {
	if h.spellPath != nil {
		return h.spellPath(ctx, root, filesystemID, path)
	}
	return h.markerDisk().SpellPath(ctx, root, filesystemID, path)
}

// spellTopWith spells path inside root when accept takes its top, using
// h.spellTop when set, or the host's marker disk.
func (h host) spellTopWith(ctx context.Context, root string, accept func(storage.TopMarker) bool, path string) string {
	if h.spellTop != nil {
		return h.spellTop(ctx, root, accept, path)
	}
	return h.markerDisk().SpellTop(ctx, root, accept, path)
}

// grammar reads targets as the host's platform does.
func (h host) grammar() grammar {
	return grammar{windows: h.windows, workingDir: physicalWorkingDir}
}

// formsToType says whether text output prints the form to type: not on
// Windows, whose shells have no quoting that carries a control character
// (api/v1/spec/cli/output-names.md#the-form-to-type, *The form to type*).
func (h host) formsToType() bool {
	return !h.windows
}
