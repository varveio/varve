// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// Inbox returns the inbox of a host's receiver (storage.NewInventoryReceiver).
// It puts what a client sends for a storage into the storage's folder in root's
// folder inventoriesFolder.
//
// root is the lister's root (listingrun.Options.Home) and the home the receiver
// is given: an absolute folder that exists, with every link in its path
// resolved. The folders missing below it are made owner-only, and one that is a
// link is refused. A host can have an inbox for each of several roots.
func (reads Reads) Inbox(root, inventoriesFolder string) storage.ListingInbox {
	return swathlist.NewListingInbox(root, inventoriesFolder, reads.ReadReceived)
}

// InboxIn returns the inbox of a host's receiver anchored to the already-open
// listing home folder home without reopening home by path. The caller owns
// home, must keep it open while the inbox is in use, and is responsible for
// closing it.
func (reads Reads) InboxIn(home *localfs.Folder, inventoriesFolder string) storage.ListingInbox {
	return swathlist.NewListingInboxIn(home, inventoriesFolder, reads.ReadReceived)
}
