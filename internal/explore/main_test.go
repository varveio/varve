// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"crypto/rand"
	"os"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestMain(m *testing.M) {
	testtemp.Resolve()

	os.Exit(m.Run())
}

// readsEveryBucket is the placement of a server in the command's own process.
func readsEveryBucket() storage.Placement {
	return storage.Placement{DefaultBucketReader: storage.DefaultBucketReader}
}

// newTestService is New over store and readers, which read every Bucket,
// with a fresh cursor secret.
func newTestService(store Store, readers Readers, now func() time.Time) *Service {
	secret := make([]byte, storage.MinCursorSecret)
	rand.Read(secret)
	readers.Placement = readsEveryBucket
	service, err := New(store, readers, secret, now)
	if err != nil {
		panic(err)
	}
	return service
}
