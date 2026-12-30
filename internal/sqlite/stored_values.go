// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// storedTime is at as the record holds an instant: the microseconds since
// the Unix epoch, which is all of a storage.Instant. The schema refuses one
// outside the years 1 to 9999, which RFC 3339 cannot write.
func storedTime(at time.Time) int64 {
	return at.UnixMicro()
}

// storedBound is the first instant the record can hold that is not before at:
// a stored time is before or from at exactly when it is before or from that.
func storedBound(at time.Time) int64 {
	stored := storedTime(at)
	if timeOf(stored).Before(at) {
		stored++
	}
	return stored
}

// timeOf is the instant that stored holds, in UTC.
func timeOf(stored int64) time.Time {
	return time.UnixMicro(stored).UTC()
}

// storedNullTime is at as storedTime, and NULL when at is nil, zero or
// outside the years the record holds: it keeps such a time as unknown.
func storedNullTime(at *time.Time) sql.NullInt64 {
	if at == nil || at.IsZero() || !storage.WritableYear(at) {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: storedTime(*at), Valid: true}
}

// nullTimeOf is the instant that stored holds, nil for NULL.
func nullTimeOf(stored sql.NullInt64) *time.Time {
	if !stored.Valid {
		return nil
	}
	return new(timeOf(stored.Int64))
}

// storedDigest is a SHA-256, which the domain spells in 64 hexadecimal
// digits, as the record holds it: its 32 bytes, NULL for "". Any other text
// is a blob of no bytes, which the schema refuses and no row equals.
func storedDigest(digest string) []byte {
	if digest == "" {
		return nil
	}
	stored, err := hex.DecodeString(digest)
	if err != nil || len(stored) != sha256.Size {
		return []byte{}
	}
	return stored
}

// digestOf is the SHA-256 that stored holds in hexadecimal digits, "" for
// NULL.
func digestOf(stored []byte) string {
	return hex.EncodeToString(stored)
}
