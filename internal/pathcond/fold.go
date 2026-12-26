// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

// FoldASCII lowers ASCII letters in text and leaves every other byte unchanged.
// Free-text matching compares ASCII letters case-insensitively while treating
// all non-ASCII characters literally (api/v1/spec/api/schemas/PathFilter.md).
func FoldASCII(text string) string {
	folded := []byte(text)
	for index, char := range folded {
		if 'A' <= char && char <= 'Z' {
			folded[index] = char + ('a' - 'A')
		}
	}
	return string(folded)
}
