// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package listingread reads swath listings for the record's storages: a
// Bucket's children live or from its inventory, inventories and their
// versions, imports, usage, grouped figures, file patterns and range
// updates. A composition builds its reads once (New) over the record's
// inventory handles; they serve storage.Readers and the refresher's
// resolver. Its inbox (Reads.Inbox) keeps the listings and patches clients
// send. It links neither the SQLite adapter nor the server, so a
// composition over another store can read listings with it.
package listingread
