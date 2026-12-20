// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import (
	"fmt"
	"regexp"

	"github.com/varveio/varve/internal/apierr"
)

// KeyClass is the grammar of a tag or attribute key but for its bound,
// MaxKeyLength, as a regular expression without anchors; a key in it is
// ASCII, so its length in bytes is its length in characters.
const KeyClass = `[a-z0-9][a-z0-9._-]*`

var keyGrammar = regexp.MustCompile(`^` + KeyClass + `$`)

// MaxKeyLength is the longest tag or attribute key, in characters.
const MaxKeyLength = 128

// CheckReadKey refuses a key a request reads or filters by when it is
// outside the key grammar. Reading a key that begins varve. is allowed.
func CheckReadKey(key string) error {
	if !keyGrammar.MatchString(key) || len(key) > MaxKeyLength {
		return apierr.New(apierr.CodeInvalidKey, fmt.Sprintf(`"%s" is not a key: a key is at most %d lowercase letters, digits, '.', '_' and '-', starting with a letter or digit`, key, MaxKeyLength), map[string]any{
			"key":    key,
			"reason": "grammar",
		})
	}

	return nil
}
