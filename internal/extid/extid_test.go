// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package extid

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestPayloadVectors(t *testing.T) {
	vectors := []struct {
		raw     string
		payload string
	}{
		{"000000000000000000000000", "00000000000000000000"},
		{"000000000102030405060708", "00000001081g81860s40"},
		{"650000000001020304050607", "ck000000041061050o3g"},
		{"ffffffffffffffffffffffff", "vvvvvvvvvvvvvvvvvvvg"},
	}

	for _, vector := range vectors {
		t.Run(vector.payload, func(t *testing.T) {
			raw, err := hex.DecodeString(vector.raw)
			if err != nil {
				t.Fatal(err)
			}
			var value Payload
			copy(value[:], raw)
			if got := value.Encode(); got != vector.payload {
				t.Fatalf("Payload() = %q, want %q", got, vector.payload)
			}
			parsed, err := ParsePayload(vector.payload)
			if err != nil {
				t.Fatalf("ParsePayload() error = %v", err)
			}
			if parsed != value {
				t.Fatalf("ParsePayload() = %x, want %x", parsed, value)
			}
		})
	}
}

func TestParsePayloadAcceptsUppercase(t *testing.T) {
	value, err := ParsePayload("CK000000041061050O3G")
	if err != nil {
		t.Fatal(err)
	}
	if got := value.Encode(); got != "ck000000041061050o3g" {
		t.Fatalf("Payload() = %q", got)
	}
}

func TestParsePayloadRejectsEveryNoncanonicalFinalCharacter(t *testing.T) {
	for _, final := range "123456789abcdefhijklmnopqrstuv" {
		input := "0000000000000000000" + string(final)
		if _, err := ParsePayload(input); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParsePayload(%q) error = %v, want ErrInvalid", input, err)
		}
	}
}

func TestParsePayloadRejectsMalformedValues(t *testing.T) {
	for _, input := range []string{
		"0000000000000000000",
		"000000000000000000000",
		"0000000000000000000w",
		"0000000000000000000=",
	} {
		if _, err := ParsePayload(input); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParsePayload(%q) error = %v, want ErrInvalid", input, err)
		}
	}
}

func TestNewUsesTimestampAndExactlyEightRandomBytes(t *testing.T) {
	random := bytes.NewReader([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9})
	value, err := NewPayload(time.Unix(0x65000000, 999), random)
	if err != nil {
		t.Fatal(err)
	}
	want := Payload{0x65, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8}
	if value != want {
		t.Fatalf("New() = %x, want %x", value, want)
	}
	remaining, err := io.ReadAll(random)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(remaining, []byte{9}) {
		t.Fatalf("random bytes remaining = %v, want [9]", remaining)
	}
}

func TestNewReturnsRandomReadFailures(t *testing.T) {
	if _, err := NewPayload(time.Time{}, strings.NewReader("short")); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short read error = %v, want io.ErrUnexpectedEOF", err)
	}
	want := errors.New("random failed")
	if _, err := NewPayload(time.Time{}, errorReader{err: want}); !errors.Is(err, want) {
		t.Fatalf("read failure = %v, want wrapped error", err)
	}
}

type errorReader struct {
	err error
}

func (reader errorReader) Read([]byte) (int, error) {
	return 0, reader.err
}

func TestParseTypedUsesRightAnchoredRegisteredType(t *testing.T) {
	typed, err := Parse("FS_CK000000041061050O3G")
	if err != nil {
		t.Fatal(err)
	}
	if typed.Type != Filesystem || typed.String() != "fs_ck000000041061050o3g" {
		t.Fatalf("ParseTyped() = %#v (%q)", typed, typed.String())
	}

	for _, input := range []string{
		"ck000000041061050o3g",
		"_ck000000041061050o3g",
		"fs_extra_ck000000041061050o3g",
		"unknown_ck000000041061050o3g",
		"fs-ck000000041061050o3g",
		"fs_ck000000041061050o3h",
	} {
		if _, err := Parse(input); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseTyped(%q) error = %v, want ErrInvalid", input, err)
		}
	}
}

func TestTypedStringCanonicalizesTypeCase(t *testing.T) {
	typed := ID{Type: Type("FS")}
	if got := typed.String(); got != "fs_00000000000000000000" {
		t.Fatalf("String() = %q", got)
	}
}

func TestParseTypedAsRejectsWrongExpectedType(t *testing.T) {
	if _, err := ParseAs("bk_ck000000041061050o3g", Filesystem); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseTypedAs() error = %v, want ErrInvalid", err)
	}
}

func TestParseStorageID(t *testing.T) {
	for _, input := range []string{
		"fs_ck000000041061050o3g",
		"bk_ck000000041061050o3g",
	} {
		storageID, err := ParseStorageID(input)
		if err != nil {
			t.Fatalf("ParseStorageID(%q) error = %v", input, err)
		}
		if storageID.String() != input {
			t.Fatalf("ParseStorageID(%q).String() = %q", input, storageID.String())
		}
	}
	if _, err := ParseStorageID("xx_ck000000041061050o3g"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown storage ID error = %v, want ErrInvalid", err)
	}
}

func TestMachineIDsAndTheUnionThatAcceptsThem(t *testing.T) {
	const machine = "mch_ck000000041061050o3g"
	if _, err := ParseStorageID(machine); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseStorageID(%q) error = %v, want ErrInvalid", machine, err)
	}
	if _, err := ParseMachineID("fs_ck000000041061050o3g"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseMachineID of a Filesystem ID error = %v, want ErrInvalid", err)
	}
	if _, err := ParseStorageOrMachineID("inv_ck000000041061050o3g"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseStorageOrMachineID of an inventory ID error = %v, want ErrInvalid", err)
	}

	owner, err := ParseStorageOrMachineID(machine)
	if err != nil || owner.String() != machine {
		t.Fatalf("ParseStorageOrMachineID(%q) = (%v, %v)", machine, owner, err)
	}
	if _, ok := owner.Storage(); ok {
		t.Fatal("a machine ID converted to a storage ID")
	}
	if id, ok := owner.Machine(); !ok || id.String() != machine {
		t.Fatalf("Machine() = (%v, %t)", id, ok)
	}
	for _, input := range []string{"fs_ck000000041061050o3g", "bk_ck000000041061050o3g"} {
		owner, err := ParseStorageOrMachineID(input)
		storage, ok := owner.Storage()
		if err != nil || !ok || storage.String() != input || storage.Owner() != owner {
			t.Fatalf("ParseStorageOrMachineID(%q) = (%v, %v)", input, owner, err)
		}
	}
}

func TestInventoryIDs(t *testing.T) {
	value := Payload{0x65, 0, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7}
	want := "inv_ck000000041061050o3g"

	id := NewInventoryID(value)
	if id.String() != want {
		t.Fatalf("NewInventoryID = %q, want %q", id.String(), want)
	}
	parsed, err := ParseInventoryID(strings.ToUpper(want))
	if err != nil {
		t.Fatalf("ParseInventoryID(%q) error = %v", want, err)
	}
	if parsed != id {
		t.Fatalf("ParseInventoryID(%q) = %#v, want %#v", want, parsed, id)
	}

	for _, input := range []string{
		"bk_inv_ck000000041061050o3g",
		"fs_inv_ck000000041061050o3g",
		"bk_ck000000041061050o3g",
		"inv_ck000000041061050o3h",
		"inv_",
		"İnv_ck000000041061050o3g",
	} {
		if _, err := ParseInventoryID(input); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseInventoryID(%q) error = %v, want ErrInvalid", input, err)
		}
	}
	if _, err := ParseStorageID(want); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseStorageID(inventory ID) error = %v, want ErrInvalid", err)
	}
}

func TestHasTypedShapeTakesOnlyATypeCodeBeforeThePayload(t *testing.T) {
	for _, input := range []string{
		"fs_00000000000000000000",
		"mch_ck000000041061050o3g",
		"FS_CK000000041061050O3G",
		"zz9_00000000000000000000",
		"fs_extra_00000000000000000000",
	} {
		if !HasTypedShape(input) {
			t.Errorf("HasTypedShape(%q) = false, want true", input)
		}
	}

	for _, input := range []string{
		"my-disk_00000000000000000000",
		"my.disk_00000000000000000000",
		"9fs_00000000000000000000",
		"_00000000000000000000",
		"fs_0000000000000000000w",
		"fs_0000000000000000000",
	} {
		if HasTypedShape(input) {
			t.Errorf("HasTypedShape(%q) = true, want false", input)
		}
	}
}
