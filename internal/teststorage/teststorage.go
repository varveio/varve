// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package teststorage composes storage services for the tests of other
// packages, in one place, so that what a composition must give the
// service is decided here rather than at every test.
package teststorage

import (
	"crypto/rand"
	"io"
	"os"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// New is storage.New over repository, machine and readers, with now and
// random as storage.New takes them, giving what storage.New requires as
// Varve's own composition does where machine and readers leave it out:
// this host's name, the provider's location lookup and a cursor secret of
// the service's own. It panics where storage.New refuses.
func New(repository storage.Repository, machine storage.Machine, readers storage.Readers, now func() time.Time, random io.Reader) *storage.Service {
	if machine.Hostname == nil {
		machine.Hostname = os.Hostname
	}
	if readers.Locations == nil {
		readers.Locations = storage.ProviderLocations
	}
	secret := make([]byte, storage.MinCursorSecret)
	rand.Read(secret)
	service, err := storage.New(repository, machine, readers, secret, now, random)
	if err != nil {
		panic(err)
	}
	return service
}
