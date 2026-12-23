// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package listingrun runs an inventory's listing with the swath lister in
// a child process (Runner), the storage.ListingRunner of a
// storage.InventoryLister: it writes each listing in the inventory's
// folder under the home its composer gives, holds the owner lock that
// shows another process the listing goes on, stops the child, and reads
// the outcome, progress and listing it left. It takes the home and its
// limits from its composer (Options) and links neither the SQLite adapter
// nor the service or server, so a composition over another store can run
// listings with it.
package listingrun
