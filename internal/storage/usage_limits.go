// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// UsageReadLimit is the most rows of the inventory in use under a level of
// a Bucket that a sort of the level by anything but name reads to size its
// entries, on a server that is not read-only (a read-only server's reader
// states its own, UsageLimits). The rows are counted before the read from
// where their keys lie in the inventory, which reads none of them; a read
// of that many takes about half a minute from a local disk. It is a
// variable so that tests can lower it.
var UsageReadLimit int64 = DefaultUsageReadLimit

// DefaultUsageReadLimit is UsageReadLimit as a server has it.
const DefaultUsageReadLimit = 100_000_000

// UsageFolderLimit is the most folders a usage report's read holds the
// figures of at once (usage.Request.FolderLimit): the child folders, and
// the folders under them that a deeper tree or the largest view lists.
// It is chosen by the memory of the process, which is more than the
// heap the read holds, about 650 bytes for each folder: its answer, the
// copies of it on the way to the wire, and the collector's room. varve du
// on its own record, which reads, answers and prints in one process,
// grows by about 2.5 KB for each folder in a table and 4 KB with
// -o json, measured on a level of 100,000 and of 150,000 child folders
// and on 200,000 and 300,000 folders two levels down
// (service.TestUsageReadMemory and the command itself): at 300,000 a read
// takes about 0.75 GB, 1.2 GB as JSON, near 1 GB, which a person's own
// machine holds. It is a variable so that tests can lower it.
var UsageFolderLimit = DefaultUsageFolderLimit

// DefaultUsageFolderLimit is UsageFolderLimit as a server has it.
const DefaultUsageFolderLimit = 300_000

// UsageLimits bound what the reads of a Bucket's inventory hold: Rows, the
// rows of the inventory in use under a level that a sort by anything but
// name reads (UsageReadLimit), and Folders, the folders a usage report
// holds the figures of at once (UsageFolderLimit).
type UsageLimits struct {
	Rows    int64
	Folders int
}

// usageLimits are the UsageLimits of the reader of usage reports: those
// it states, as a read-only server's does, and else UsageReadLimit and
// UsageFolderLimit.
func (s *Service) usageLimits() UsageLimits {
	if limited, ok := s.usages.(interface{ UsageLimits() UsageLimits }); ok {
		return limited.UsageLimits()
	}
	return UsageLimits{Rows: UsageReadLimit, Folders: UsageFolderLimit}
}

// UsageLimitManyFolders is the reason of USAGE_FILE_LIMIT for a read that
// would hold the figures of more folders than UsageLimits.Folders at
// once: a smaller depth, or a listing of the folders by name, answers.
const UsageLimitManyFolders = "many_folders"

// usageFolderLimit is USAGE_FILE_LIMIT for a usage report of path whose
// read would hold the figures of more folders than limits.Folders at
// once (usage.ErrFolderLimit).
func usageFolderLimit(id extid.StorageID, path string, limits UsageLimits) error {
	message := fmt.Sprintf("the path has more folders at the levels asked than a request holds, %d at once; a depth of 0 holds none, and a listing of the path gives its folders by name, a page at a time", limits.Folders)
	return apierr.New(apierr.CodeUsageFileLimit, message, map[string]any{
		"storage_id":    id.String(),
		"path":          path,
		"limit_folders": limits.Folders,
		"reason":        UsageLimitManyFolders,
	})
}
