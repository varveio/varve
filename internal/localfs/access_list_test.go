// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package localfs

import (
	"encoding/binary"
	"slices"
	"testing"
)

// answerOf builds a synthetic macOS fgetattrlist response buffer of 3128 bytes
// with words written at their byte offsets.
func answerOf(words map[int]uint32) []byte {
	answer := make([]byte, 3128)
	for at, word := range words {
		binary.NativeEndian.PutUint32(answer[at:], word)
	}
	return answer
}

// TestListsAccess verifies listsAccess against hand-built <sys/attr.h> and
// <sys/kauth.h> responses.
func TestListsAccess(t *testing.T) {
	const magic = 0x012cc16d
	for _, test := range []struct {
		name    string
		answer  []byte
		want    bool
		refused bool
	}{
		{"no list", answerOf(map[int]uint32{0: 12, 4: 8, 8: 0}), false, false},
		{"a list without an entry", answerOf(map[int]uint32{0: 56, 4: 8, 8: 44, 12: magic, 48: 0}), false, false},
		{"KAUTH_FILESEC_NOACL", answerOf(map[int]uint32{0: 56, 4: 8, 8: 44, 12: magic, 48: 0xffffffff}), false, false},
		{"one entry", answerOf(map[int]uint32{0: 80, 4: 8, 8: 68, 12: magic, 48: 1}), true, false},
		{"aligned offset", answerOf(map[int]uint32{0: 88, 4: 16, 8: 68, 20: magic, 56: 1}), true, false},
		{"128 entries", answerOf(map[int]uint32{0: 3128, 4: 8, 8: 3116, 12: magic, 48: 128}), true, false},
		{"another magic number", answerOf(map[int]uint32{0: 80, 4: 8, 8: 68, 12: 7, 48: 1}), false, true},
		{"an answer longer than the buffer", answerOf(map[int]uint32{0: 3152, 4: 8, 8: 3140, 12: magic, 48: 129}), false, true},
		{"a list that ends after the answer", answerOf(map[int]uint32{0: 56, 4: 8, 8: 68, 12: magic, 48: 1}), false, true},
		{"a list shorter than its header", answerOf(map[int]uint32{0: 55, 4: 8, 8: 43, 12: magic, 48: 1}), false, true},
		{"an offset before the list", answerOf(map[int]uint32{0: 80, 4: 0xfffffff8, 8: 68, 12: magic, 48: 1}), false, true},
		{"a buffer that nothing was written to", answerOf(nil), false, true},
		{"a short buffer", slices.Clone(answerOf(map[int]uint32{0: 11})[:11]), false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := listsAccess(test.answer)
			if got != test.want || (err != nil) != test.refused {
				t.Errorf("listsAccess = %t, %v, want %t and an error: %t", got, err, test.want, test.refused)
			}
		})
	}
}
