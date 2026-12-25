// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"encoding/hex"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// TestCursorKeysOfASecret pins the keys New derives from a cursor secret,
// so that a cursor issued before a release still verifies after it: each
// is HKDF-SHA256 of the secret, with no salt, under its own label, and
// the literals were computed outside Go. The entry cursor was sealed the
// same way, outside Go, under the key of the recorded storages. The
// identifier the service answers (CursorSecretID) is storage.CursorSecretID of
// the same secret, and it is neither key. These keys are reachable only
// inside the package: the exported boundary sees a cursor, not its key.
func TestCursorKeysOfASecret(t *testing.T) {
	secret := make([]byte, storage.MinCursorSecret)
	for i := range secret {
		secret[i] = byte(i)
	}
	service, err := New(struct{ Store }{}, Readers{Placement: readsEveryBucket}, secret, nil)
	if err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		got  [32]byte
		want string
	}{
		"recorded storage": {service.entryCursorKey, "7d7680c31028aeb39915997a6a633155215c52371f1c2066212899d94128a9de"},
		"public Bucket":    {service.publicCursorKey, "ee390f409110257eea3de83e0dade7a432c8b69791d5578fdb68a4f94d7a43ad"},
	} {
		if got := hex.EncodeToString(test.got[:]); got != test.want {
			t.Errorf("the %s cursor key = %s, want %s", name, got, test.want)
		}
	}

	const sealed = "eyJzIjoiZnNfdGVzdCIsInAiOiJhdGxhcyIsIm8iOiJuYW1lIiwibCI6MiwiciI6ImxpdmUiLCJhIjp7Im4iOiJZUT09In1976xPD2QEpKpGtcz_FYZzImanjHsM_JW5VviP6dJGh98"
	cursor, err := decodeEntryCursor(sealed, service.entryCursorKey[:], false)
	if err != nil || cursor.Storage != "fs_test" || cursor.Path != "atlas" || cursor.Sort != EntrySortName || cursor.Limit != 2 || string(cursor.After.Name) != "a" {
		t.Errorf("the sealed entry cursor = (%+v, %v), want fs_test atlas by name, 2 a page, after a", cursor, err)
	}

	id := service.CursorSecretID()
	if id != storage.CursorSecretID(secret) || id == service.entryCursorKey || id == service.publicCursorKey {
		t.Errorf("CursorSecretID() = %x, want storage.CursorSecretID of the secret, %x, and neither key", id, storage.CursorSecretID(secret))
	}
}
