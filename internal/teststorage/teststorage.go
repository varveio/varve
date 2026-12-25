// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package teststorage composes storage services for the tests of other
// packages, in one place, so that what a composition must give the
// service is decided here rather than at every test.
package teststorage

import (
	"bytes"
	"crypto/rand"
	"io"
	"os"
	"time"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
)

// cursorSecret is the one cursor secret of every service New and
// NewExplore make in this process, as Varve's own compositions give one
// secret to both: a server refuses a Backend whose Service and Explore
// were given different ones. A test that needs another secret calls
// storage.New or explore.New itself.
var cursorSecret = func() []byte {
	secret := make([]byte, storage.MinCursorSecret)
	rand.Read(secret)
	return secret
}()

// CursorSecret is a copy of the cursor secret New and NewExplore give,
// for a test that composes services of its own beside theirs.
func CursorSecret() []byte {
	return bytes.Clone(cursorSecret)
}

// New is storage.New over repository, machine and readers, with now and
// random as storage.New takes them, giving what storage.New requires as
// Varve's own composition does where machine and readers leave it out:
// this host's name, the provider's location lookup and the process's
// cursor secret (cursorSecret). It panics where storage.New refuses.
func New(repository storage.Repository, machine storage.Machine, readers storage.Readers, now func() time.Time, random io.Reader) *storage.Service {
	if machine.Hostname == nil {
		machine.Hostname = os.Hostname
	}
	if readers.Locations == nil {
		readers.Locations = storage.ProviderLocations
	}
	service, err := storage.New(repository, machine, readers, cursorSecret, now, random)
	if err != nil {
		panic(err)
	}
	return service
}

// NewExplore is explore.New over store and readers, with now as explore.New
// takes it and the process's cursor secret, the one New gives (cursorSecret).
// Readers that leave Placement out are those of a server in the command's
// own process, which reads every Bucket. It panics where explore.New refuses.
func NewExplore(store explore.Store, readers explore.Readers, now func() time.Time) *explore.Service {
	if readers.Placement == nil {
		readers.Placement = func() storage.Placement {
			return storage.Placement{DefaultBucketReader: storage.DefaultBucketReader}
		}
	}
	service, err := explore.New(store, readers, cursorSecret, now)
	if err != nil {
		panic(err)
	}
	return service
}
