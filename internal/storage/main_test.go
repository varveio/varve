// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"crypto/rand"
	"io"
	"os"
	"testing"
	"time"

	"github.com/varveio/varve/internal/testtemp"
)

func TestMain(m *testing.M) {
	testtemp.Resolve()

	os.Exit(m.Run())
}

// newTestService is New over repository, machine and readers, as the
// package's own tests compose a service, giving what New requires where
// machine and readers leave it out as teststorage.New does for the tests
// of other packages.
func newTestService(repository Repository, machine Machine, readers Readers, now func() time.Time, random io.Reader) *Service {
	if machine.Hostname == nil {
		machine.Hostname = os.Hostname
	}
	if readers.Locations == nil {
		readers.Locations = ProviderLocations
	}
	secret := make([]byte, MinCursorSecret)
	rand.Read(secret)
	service, err := New(repository, machine, readers, secret, now, random)
	if err != nil {
		panic(err)
	}
	return service
}
