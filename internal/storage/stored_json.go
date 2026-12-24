// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// StoredJSONMaxBytes bounds a profile, a summary of patterns or a rule set
// as a record stores it, before any compression.
const StoredJSONMaxBytes = 16 << 20

// CheckStoredJSON refuses value for column, what the record stores there,
// where it is not one JSON object or is larger than StoredJSONMaxBytes.
func CheckStoredJSON(column string, value []byte) error {
	if len(value) > StoredJSONMaxBytes {
		return fmt.Errorf("a %s of %d bytes is larger than the record stores", column, len(value))
	}
	if trimmed := bytes.TrimLeft(value, " \t\r\n"); len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(value) {
		return fmt.Errorf("a %s to store is not a JSON object", column)
	}
	return nil
}
