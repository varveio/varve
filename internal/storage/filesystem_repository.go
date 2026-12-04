// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// FilesystemRepository stores Filesystems: their lookup, addition and
// marker expectation.
type FilesystemRepository interface {
	ListFilesystemLocators(context.Context) ([]string, error)
	GetFilesystemByLocator(context.Context, string) (FilesystemRecord, error)
	// AddFilesystem adds a Filesystem at the top of a mount, or finds the
	// one recorded there, and registers a folder in it, in one write
	// transaction in which the addition's Judge decides first; a refusal
	// writes nothing. A Filesystem found there that the Judge says holds
	// its own marker is recorded as requiring it.
	AddFilesystem(context.Context, FilesystemAddition) (FilesystemAdded, error)
	ListFilesystems(context.Context) ([]FilesystemRecord, error)
	GetFilesystemBySlug(context.Context, string) (FilesystemRecord, error)
	GetFilesystemByID(context.Context, extid.Payload) (FilesystemRecord, error)
	// SetFilesystemMarkerExpected records that a Filesystem expects its
	// marker.
	SetFilesystemMarkerExpected(context.Context, extid.Payload, time.Time) (FilesystemRecord, error)
}
