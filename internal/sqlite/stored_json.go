// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// The format byte that leads a stored JSON value, in
// path_profiles.profile, path_profiles.patterns and
// path_pattern_rules.rules. The migration's CHECK constraints name the same
// bytes.
const (
	storedJSONPlain byte = 0x00 // the JSON as it is
	storedJSONZstd  byte = 0x01 // the JSON as one zstd frame
)

const (
	// storedJSONPlainBelow is the length below which a value is stored
	// as it is: a zstd frame saves little or nothing on it.
	storedJSONPlainBelow = 128

	// storedJSONMaxBytes bounds a stored JSON value, before compression
	// on write and after decompression on read. A value above it is
	// refused, so that a corrupt or hostile record cannot make a read
	// allocate without bound.
	storedJSONMaxBytes = 16 << 20
)

// jsonEncoder and jsonDecoder are made on first use and shared by every
// Store; EncodeAll and DecodeAll are safe for concurrent use. Their
// options are constant, so neither can fail.
var (
	jsonEncoder = sync.OnceValue(func() *zstd.Encoder {
		encoder, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
		if err != nil {
			panic(err)
		}
		return encoder
	})
	jsonDecoder = sync.OnceValue(func() *zstd.Decoder {
		decoder, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(storedJSONMaxBytes))
		if err != nil {
			panic(err)
		}
		return decoder
	})
)

// encodeStoredJSON is the stored form of value, a JSON object, for column:
// its format byte followed by the JSON compressed, or as it is where it
// is shorter than storedJSONPlainBelow or compressing does not make it
// smaller. It refuses a value that is not
// one JSON object, or larger than storedJSONMaxBytes.
func encodeStoredJSON(column string, value []byte) ([]byte, error) {
	if len(value) > storedJSONMaxBytes {
		return nil, fmt.Errorf("sqlite: a %s of %d bytes is larger than the record stores", column, len(value))
	}
	if trimmed := bytes.TrimLeft(value, " \t\r\n"); len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(value) {
		return nil, fmt.Errorf("sqlite: a %s to store is not a JSON object", column)
	}

	if len(value) >= storedJSONPlainBelow {
		stored := jsonEncoder().EncodeAll(value, append(make([]byte, 0, len(value)/4), storedJSONZstd))
		if len(stored) < 1+len(value) {
			return stored, nil
		}
	}
	return append([]byte{storedJSONPlain}, value...), nil
}

// decodeStoredJSON is the JSON of stored, the value of column as
// encodeStoredJSON stored it; nil for nil, a null column. An unknown
// format byte, a plain value larger than storedJSONMaxBytes, or a payload
// that does not decompress whole within storedJSONMaxBytes, is an error.
func decodeStoredJSON(column string, stored []byte) ([]byte, error) {
	if stored == nil {
		return nil, nil
	}
	if len(stored) < 2 {
		return nil, fmt.Errorf("sqlite: a stored %s is truncated", column)
	}
	switch stored[0] {
	case storedJSONPlain:
		if len(stored)-1 > storedJSONMaxBytes {
			return nil, fmt.Errorf("sqlite: a stored %s is corrupt", column)
		}
		return stored[1:], nil
	case storedJSONZstd:
		value, err := jsonDecoder().DecodeAll(stored[1:], nil)
		if err != nil || len(value) > storedJSONMaxBytes {
			return nil, fmt.Errorf("sqlite: a stored %s is corrupt", column)
		}
		return value, nil
	}
	return nil, fmt.Errorf("sqlite: a stored %s has the unknown format %#02x", column, stored[0])
}

// DecodeStoredJSON is the JSON of a value of path_profiles.profile,
// path_profiles.patterns or path_pattern_rules.rules as the record holds
// it, nil for a null one, for tests and tools that read those columns
// directly. It returns an error where the value is not in a format Varve
// writes, or is corrupt.
func DecodeStoredJSON(stored []byte) ([]byte, error) {
	return decodeStoredJSON("JSON value", stored)
}
