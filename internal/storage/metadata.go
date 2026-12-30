// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/pathcond"
)

// The rules of a description and of tags
// (api/v1/spec/api/tags-and-descriptions.md) are the same for a path, a
// storage, a machine and a cloud account. Every write of any of them checks
// with the functions of this file, and only how the result is stored differs.

// CheckWriteKey refuses a tag or attribute key a request writes or removes
// when it is outside the key grammar (reason grammar) or in Varve's
// namespace, ReservedKeyPrefix (reason reserved).
func CheckWriteKey(key string) error {
	if err := pathcond.CheckReadKey(key); err != nil {
		return err
	}
	if strings.HasPrefix(key, ReservedKeyPrefix) {
		return apierr.New(apierr.CodeInvalidKey, fmt.Sprintf(`"%s" is written by Varve itself: a request may not set or remove a key beginning %q`, key, ReservedKeyPrefix), map[string]any{
			"key":    key,
			"reason": "reserved",
		})
	}

	return nil
}

// CleanTagValue returns the value of the tag key as it is stored, without
// leading and trailing white space. It refuses one that is then empty or
// longer than MaxTagValueBytes, and one that holds U+0000 or is not UTF-8.
func CleanTagValue(key, value string) (string, error) {
	field := "tags." + key
	value, err := cleanText(field, value)
	if err != nil {
		return "", err
	}
	if len(value) > MaxTagValueBytes {
		return "", invalidStorageMember(field, fmt.Sprintf("is longer than %d UTF-8 bytes", MaxTagValueBytes))
	}

	return value, nil
}

// CleanDescription returns a description as it is stored, without leading
// and trailing white space. It refuses one that is then empty, holds U+0000
// or is not UTF-8.
func CleanDescription(description string) (string, error) {
	return cleanText("description", description)
}

// cleanText is the part of the rule that a tag value and a description
// share, for the member field.
func cleanText(field, value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", invalidStorageMember(field, "is not valid UTF-8")
	}
	if strings.ContainsRune(value, '\x00') {
		return "", invalidStorageMember(field, "holds U+0000")
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", invalidStorageMember(field, "is empty or only white space")
	}

	return value, nil
}

// cleanOptionalDescription is CleanDescription of a description that may be
// absent, nil.
func cleanOptionalDescription(description *string) (*string, error) {
	if description == nil {
		return nil, nil
	}
	cleaned, err := CleanDescription(*description)
	if err != nil {
		return nil, err
	}

	return &cleaned, nil
}

// checkTagPatch checks what a request sets and removes among a thing's tags
// and returns it as a new map with the values as they are stored. A nil value
// removes its key. The keys are checked in ascending order of their bytes,
// each before its value, so the first refusal is the same on every run.
func checkTagPatch(patch map[string]*string) (map[string]*string, error) {
	checked := make(map[string]*string, len(patch))
	for _, key := range slices.Sorted(maps.Keys(patch)) {
		if err := CheckWriteKey(key); err != nil {
			return nil, err
		}
		value := patch[key]
		if value != nil {
			cleaned, err := CleanTagValue(key, *value)
			if err != nil {
				return nil, err
			}
			value = &cleaned
		}
		checked[key] = value
	}

	return checked, nil
}

// EditedTags is tags after patch, one that checkTagPatch returned, as a new
// map. clearAll first removes every tag a request may remove, which leaves
// those in Varve's namespace. Then each entry of patch sets its key to its
// value, or removes it when nil.
func EditedTags(tags map[string]string, clearAll bool, patch map[string]*string) map[string]string {
	edited := make(map[string]string, len(tags)+len(patch))
	for key, value := range tags {
		if !clearAll || strings.HasPrefix(key, ReservedKeyPrefix) {
			edited[key] = value
		}
	}
	for key, value := range patch {
		if value == nil {
			delete(edited, key)
		} else {
			edited[key] = *value
		}
	}

	return edited
}

// newMetadata checks the description and tags a request gives a new thing and
// returns them as they are stored: a nil description for none, and a map that
// is never nil.
func newMetadata(description *string, tags map[string]string) (*string, map[string]string, error) {
	cleaned, err := cleanOptionalDescription(description)
	if err != nil {
		return nil, nil, err
	}

	patch := make(map[string]*string, len(tags))
	for key, value := range tags {
		patch[key] = &value
	}
	if patch, err = checkTagPatch(patch); err != nil {
		return nil, nil, err
	}

	return cleaned, EditedTags(nil, false, patch), nil
}
