// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"net"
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
	// readScreen reads the terminals stdout and stderr are.
	readScreen    func(stdout, stderr io.Writer) screen
	readBuildInfo func() (*debug.BuildInfo, bool)
	// lookupLocalhost resolves localhost for a plain-HTTP endpoint.
	lookupLocalhost loopback.LookupFunc
	// spellPath spells a path inside a Filesystem whose top is the folder root
	// as its disk does.
	spellPath func(ctx context.Context, root, filesystemID, path string) string
	// bootDisk reads the running machine's macOS boot disk, when it has one.
	bootDisk storage.BootDisk
}

// thisHost is the machine this process runs on.
func thisHost() host {
	return host{
		windows:         windowsTargetGrammar,
		env:             os.Getenv,
		now:             time.Now,
		after:           time.After,
		readScreen:      screenOf,
		readBuildInfo:   debug.ReadBuildInfo,
		lookupLocalhost: net.DefaultResolver.LookupNetIP,
		spellPath:       localfs.SpellPath,
		bootDisk:        mounts.ThisBootDisk{},
	}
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
