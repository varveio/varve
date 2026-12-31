// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package extid

import (
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const payloadLength = 20

var encoding = base32.HexEncoding.WithPadding(base32.NoPadding)

// ErrInvalid is returned when an ID is malformed, noncanonical, unknown, or
// has a type that is not accepted by its caller.
var ErrInvalid = errors.New("invalid ID")

// Payload is the 12-byte payload shared by every Varve typed ID.
type Payload [12]byte

// NewPayload builds a payload from the low 32 bits of the Unix timestamp followed by
// exactly eight bytes read from random.
func NewPayload(now time.Time, random io.Reader) (Payload, error) {
	var value Payload
	binary.BigEndian.PutUint32(value[:4], uint32(now.Unix()))
	if _, err := io.ReadFull(random, value[4:]); err != nil {
		return Payload{}, fmt.Errorf("read random ID bytes: %w", err)
	}
	return value, nil
}

// ParsePayload parses a case-insensitive base32hex payload and rejects
// noncanonical padding bits.
func ParsePayload(input string) (Payload, error) {
	var value Payload
	if len(input) != payloadLength {
		return value, fmt.Errorf("%w: payload must be %d characters", ErrInvalid, payloadLength)
	}
	for _, character := range input {
		if !isBase32Hex(character) {
			return value, fmt.Errorf("%w: payload contains a non-base32hex character", ErrInvalid)
		}
	}

	decoded, err := encoding.DecodeString(strings.ToUpper(input))
	if err != nil || len(decoded) != len(value) {
		return value, fmt.Errorf("%w: malformed payload", ErrInvalid)
	}
	copy(value[:], decoded)
	if value.Encode() != strings.ToLower(input) {
		return Payload{}, fmt.Errorf("%w: payload has noncanonical padding", ErrInvalid)
	}
	return value, nil
}

// Encode returns the lowercase, unpadded base32hex payload.
func (value Payload) Encode() string {
	return strings.ToLower(encoding.EncodeToString(value[:]))
}

func isBase32Hex(character rune) bool {
	return character >= '0' && character <= '9' ||
		character >= 'a' && character <= 'v' ||
		character >= 'A' && character <= 'V'
}

// Type is a registered external ID discriminator.
type Type string

// Registered external ID types.
const (
	Machine    Type = "mch"
	Filesystem Type = "fs"
	Bucket     Type = "bk"
	Inventory  Type = "inv"
	// CloudAccount is a cloud account, which owns Buckets and is no storage
	// resource.
	CloudAccount Type = "ca"
	// Analysis is an analysis of an inventory, which the record does not hold.
	Analysis Type = "ana"
)

var registeredTypes = map[Type]struct{}{
	Machine:      {},
	Filesystem:   {},
	Bucket:       {},
	Inventory:    {},
	CloudAccount: {},
	Analysis:     {},
}

// ID is a payload qualified by its registered external entity type.
type ID struct {
	Type    Type
	Payload Payload
}

// Parse parses a typed ID by anchoring the payload at the right edge and
// looking up the complete leading type code. The type code is ASCII in
// either case; a letter that only Unicode folds to ASCII, such as `İ`, is
// refused.
func Parse(input string) (ID, error) {
	code, payload, ok := splitTyped(input)
	if !ok {
		return ID{}, fmt.Errorf("%w: missing type separator", ErrInvalid)
	}
	if !isTypeCode(code) {
		return ID{}, fmt.Errorf("%w: unknown type %q", ErrInvalid, code)
	}

	typeCode := Type(strings.ToLower(code))
	if _, ok := registeredTypes[typeCode]; !ok {
		return ID{}, fmt.Errorf("%w: unknown type %q", ErrInvalid, code)
	}
	value, err := ParsePayload(payload)
	if err != nil {
		return ID{}, err
	}
	return ID{Type: typeCode, Payload: value}, nil
}

// HasTypedShape reports whether input is spelled like a typed ID: a type
// code, registered or not, then `_` and 20 base32hex characters. A type code
// is a letter followed by letters, digits and underscores, as the ID-shape
// exclusion in the HTTP contract's Slug description spells it
// (`^[a-z][a-z0-9_]*_[0-9a-v]{20}$`), so a slug such as
// `my-disk_00000000000000000000` is not an ID. Unlike that expression, it
// also accepts uppercase letters in the type code and the payload. It does
// not require a canonical payload, so it catches every name a reader could
// take for an ID.
func HasTypedShape(input string) bool {
	code, payload, ok := splitTyped(input)
	if !ok || !isTypeCode(code) {
		return false
	}
	for _, character := range payload {
		if !isBase32Hex(character) {
			return false
		}
	}
	return true
}

// isTypeCode reports whether code is a letter followed by letters, digits
// and underscores, in either case, as Parse reads type codes.
func isTypeCode(code string) bool {
	if code == "" || !isLetter(code[0]) {
		return false
	}
	for _, character := range []byte(code[1:]) {
		if !isLetter(character) && !(character >= '0' && character <= '9') && character != '_' {
			return false
		}
	}
	return true
}

func isLetter(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// splitTyped anchors the payload at the right edge: the final 20 characters
// are the payload, the one before them must be `_`, and everything before
// that is the complete type code.
func splitTyped(input string) (code, payload string, ok bool) {
	separator := len(input) - payloadLength - 1
	if separator <= 0 || input[separator] != '_' {
		return "", "", false
	}

	return input[:separator], input[separator+1:], true
}

// ParseAs parses a typed ID and requires the expected registered type.
func ParseAs(input string, expected Type) (ID, error) {
	typed, err := Parse(input)
	if err != nil {
		return ID{}, err
	}
	if typed.Type != expected {
		return ID{}, fmt.Errorf("%w: expected type %q, got %q", ErrInvalid, expected, typed.Type)
	}
	return typed, nil
}

// String returns the lowercase canonical qualified ID.
func (typed ID) String() string {
	return strings.ToLower(string(typed.Type)) + "_" + typed.Payload.Encode()
}

// StorageID is the logical union of a Filesystem ID and a Bucket ID. It has no
// independent serialized type code.
type StorageID struct {
	ID
}

// ParseStorageID parses either a Filesystem ID or a Bucket ID.
func ParseStorageID(input string) (StorageID, error) {
	typed, err := Parse(input)
	if err != nil {
		return StorageID{}, err
	}
	if typed.Type != Filesystem && typed.Type != Bucket {
		return StorageID{}, fmt.Errorf("%w: expected storage type, got %q", ErrInvalid, typed.Type)
	}
	return StorageID{ID: typed}, nil
}

// Owner returns the storage ID as the owner of a registered path, the form
// the operations that also accept a machine's root take.
func (id StorageID) Owner() StorageOrMachineID {
	return StorageOrMachineID{ID: id.ID}
}

// MachineID is the ID of a machine, the parent of its Filesystems.
type MachineID struct {
	ID
}

// NewMachineID qualifies a payload as a machine ID.
func NewMachineID(value Payload) MachineID {
	return MachineID{ID: ID{Type: Machine, Payload: value}}
}

// ParseMachineID parses a machine ID.
func ParseMachineID(input string) (MachineID, error) {
	typed, err := ParseAs(input, Machine)
	if err != nil {
		return MachineID{}, err
	}
	return MachineID{ID: typed}, nil
}

// Owner returns the machine ID as the owner of its root, the one registered
// path a machine has.
func (id MachineID) Owner() StorageOrMachineID {
	return StorageOrMachineID{ID: id.ID}
}

// StorageOrMachineID is the union of a storage ID and a machine ID. Only the
// operations that accept a machine's root take it: reading a registered path
// and writing its direct tags and description.
type StorageOrMachineID struct {
	ID
}

// ParseStorageOrMachineID parses a Filesystem, Bucket or machine ID.
func ParseStorageOrMachineID(input string) (StorageOrMachineID, error) {
	typed, err := Parse(input)
	if err != nil {
		return StorageOrMachineID{}, err
	}
	if typed.Type != Filesystem && typed.Type != Bucket && typed.Type != Machine {
		return StorageOrMachineID{}, fmt.Errorf("%w: expected storage or machine type, got %q", ErrInvalid, typed.Type)
	}
	return StorageOrMachineID{ID: typed}, nil
}

// Storage returns the ID as a storage ID when it names a Filesystem or a
// Bucket.
func (id StorageOrMachineID) Storage() (StorageID, bool) {
	if id.Type != Filesystem && id.Type != Bucket {
		return StorageID{}, false
	}
	return StorageID{ID: id.ID}, true
}

// Machine returns the ID as a machine ID when it names a machine.
func (id StorageOrMachineID) Machine() (MachineID, bool) {
	if id.Type != Machine {
		return MachineID{}, false
	}
	return MachineID{ID: id.ID}, true
}

// InventoryID is the ID of one inventory of a storage resource. It does not
// name its resource: an inventory is addressed under the resource that owns
// it. Clients treat it as opaque; only the server parses it.
type InventoryID struct {
	ID
}

// NewInventoryID qualifies a payload as an inventory ID.
func NewInventoryID(value Payload) InventoryID {
	return InventoryID{ID: ID{Type: Inventory, Payload: value}}
}

// ParseInventoryID parses an inventory ID.
func ParseInventoryID(input string) (InventoryID, error) {
	typed, err := ParseAs(input, Inventory)
	if err != nil {
		return InventoryID{}, err
	}
	return InventoryID{ID: typed}, nil
}
