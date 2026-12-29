// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"

	"github.com/varveio/varve/internal/extid"
)

// FilesystemRepository stores Filesystems: their lookup and addition.
type FilesystemRepository interface {
	ListFilesystemLocators(context.Context) ([]string, error)
	GetFilesystemByLocator(context.Context, string) (FilesystemRecord, error)
	// AddFilesystem adds a Filesystem at the top of a mount, or finds the
	// one recorded there, and registers a folder in it, in one write
	// transaction in which the addition's Judge and Check decide first; a
	// refusal writes nothing. A Filesystem found there that the Judge says
	// holds its own marker is recorded as requiring it. Both callbacks may
	// run more than once on transaction retry and must be safe to rerun.
	AddFilesystem(context.Context, FilesystemAddition) (FilesystemAdded, error)
	// AddRemoteFilesystem adds a remote or imported Filesystem by (protocol, uri),
	// or finds the one recorded at that identity already, in one write transaction.
	AddRemoteFilesystem(context.Context, RemoteFilesystemAddition) (Resource, bool, error)
	ListFilesystems(context.Context) ([]FilesystemRecord, error)
	GetFilesystemBySlug(context.Context, string) (FilesystemRecord, error)
	GetFilesystemByID(context.Context, extid.Payload) (FilesystemRecord, error)
}
