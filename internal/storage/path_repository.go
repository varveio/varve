// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// PathRepository reads and writes registered paths: their rows,
// registration, direct tags, description and attributes.
type PathRepository interface {
	GetRegisteredPath(context.Context, extid.StorageOrMachineID, string) (PathRecord, error)
	ListRegistrationsForPaths(context.Context, extid.StorageID, []string) ([]PathRecord, error)
	GetMetadataState(context.Context, extid.StorageOrMachineID, string) (MetadataState, error)
	NearestRegisteredAncestor(context.Context, extid.StorageOrMachineID, string) (string, error)
	ListNearestRegisteredChildren(context.Context, extid.StorageID, string) ([]string, error)
	ListTagsForPaths(context.Context, extid.StorageOrMachineID, []string) ([]TagRecord, error)
	ListStorageTagKeys(context.Context) ([]TagKeyRecord, error)
	// ListUsageRegistrations reads the registered paths whose bytes begin
	// with a prefix, every one for "", with their descriptions and direct
	// tags.
	ListUsageRegistrations(context.Context, extid.StorageID, string) ([]Registration, error)
	RegisterPathWithMetadata(context.Context, extid.StorageID, string, RegisterPathInput, time.Time) (bool, error)
	ApplyRegistrations(context.Context, extid.StorageID, []RegistrationWrite, time.Time) ([]RegistrationWriteResult, error)
	ApplyRegistrationsAtomically(context.Context, extid.StorageID, []RegistrationWrite, time.Time) ([]RegistrationWriteResult, error)
	PatchTags(context.Context, extid.StorageOrMachineID, string, map[string]string, time.Time) (RegistrationWriteResult, error)
	DeleteTag(context.Context, extid.StorageOrMachineID, string, string, time.Time) (bool, error)
	SetDescription(context.Context, extid.StorageOrMachineID, string, string, time.Time) (RegistrationWriteResult, error)
	ClearDescription(context.Context, extid.StorageOrMachineID, string, time.Time) (bool, error)
	SetPathAttributes(context.Context, extid.StorageID, string, map[string]AttributeValue, time.Time) (RegistrationWriteResult, error)
	RemovePathAttributes(context.Context, extid.StorageID, string, []string, time.Time) (bool, error)
	// UnregisterPath returns the path's state with ErrPathHasMetadata, so
	// the refusal can say what the path holds. It calls answer with the
	// state before the delete, in its transaction: an error from answer
	// deletes nothing and is returned as it is.
	UnregisterPath(context.Context, NamedStorage, string, bool, func(MetadataState) error) (MetadataState, error)
	// RelinkSources reads the registered path and those under it, as
	// RelinkPath moves them. RelinkPath reads them again inside its
	// transaction and calls check with them before it writes: an error from
	// check writes nothing and is returned as it is.
	RelinkSources(context.Context, NamedStorage, string) ([]RelinkSource, error)
	RelinkPath(context.Context, NamedStorage, []RelinkMove, time.Time, func([]RelinkSource) error) ([]RelinkedPath, error)
}

// RegisterPathInput is the optional direct metadata committed with one
// registration. Nil description and attributes leave those fields unchanged.
// The removals apply before the values, in the same transaction, so a key
// both removed by ClearTags and set by Tags ends set. ClearTags and
// ClearAttributes leave every key in Varve's namespace.
type RegisterPathInput struct {
	Tags        map[string]string
	Description *string
	Attributes  map[string]AttributeValue

	RemoveTags       []string
	ClearTags        bool
	ClearDescription bool
	RemoveAttributes []string
	ClearAttributes  bool

	// OnlyIfRegistered writes to a path that already has a row and creates
	// none: on a path that has no row the write changes nothing.
	OnlyIfRegistered bool
}

// RegistrationWrite is one validated registration within a batch. Figures
// are those that registering Path, when the write does, publishes in its
// transaction (RegistrationFigures); without them a new path of a Bucket
// whose figures are complete is registered with none, and every other
// path keeps its own.
type RegistrationWrite struct {
	Path    string
	Input   RegisterPathInput
	Figures *RegistrationFigures
}

// TagKeyRecord is one direct tag key observed on registered paths.
type TagKeyRecord struct {
	Key             string
	RegisteredCount int64
}
