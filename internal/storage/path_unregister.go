// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

var (
	// ErrPathIsRoot reports unregistering the root of a storage, which goes
	// only with its storage.
	ErrPathIsRoot = errors.New("path is the root of its storage")
	// ErrPathHasMetadata reports unregistering without force a path that
	// still has a description, tags or attributes.
	ErrPathHasMetadata = errors.New("path has metadata")
)

// NamedStorage is a storage as a request named it: its ID, and the slug the
// request gave, empty when the request gave the ID. A write that holds a
// slug acts only while the slug still names that storage.
type NamedStorage struct {
	ID   extid.StorageID
	Slug string
}

// UnregisterPath deletes the row of one registered path, with the tags and
// attributes that belong to it. Registered paths below it stay. The root is
// refused with PATH_IS_ROOT, and a path with a description, tags or
// attributes with PATH_HAS_METADATA unless force is true. A path that is not
// registered is ErrPathRecordNotFound.
//
// answer is called with the path's state as it is just before the delete,
// inside the transaction that deletes it, so a caller builds its answer from
// exactly what went. An error from answer deletes nothing and is returned as
// it is.
func (s *Service) UnregisterPath(ctx context.Context, named NamedStorage, path string, force bool, answer func(MetadataState) error) error {
	if err := validatePath(named.ID, path); err != nil {
		return err
	}

	state, err := s.repository.UnregisterPath(ctx, named, path, force, answer)
	switch {
	case errors.Is(err, ErrPathIsRoot):
		return apierr.New(apierr.CodePathIsRoot, "the root of a storage is not unregistered: it goes when its storage is removed", map[string]any{
			"storage_id": named.ID.String(),
		})
	case errors.Is(err, ErrPathHasMetadata):
		return pathHasMetadata(named.ID, path, state)
	case err != nil:
		return mapStorageNotFound(named.ID, err)
	}

	return nil
}

// pathHasMetadata is PATH_HAS_METADATA for a path whose state holds a
// description, direct tags or attributes, naming what it holds.
func pathHasMetadata(id extid.StorageID, path string, state MetadataState) error {
	hasDescription := false
	attributeKeys := []string{}
	if state.Registration != nil {
		hasDescription = state.Registration.Description != nil
		attributeKeys = slices.AppendSeq(attributeKeys, maps.Keys(state.Registration.Attributes))
		slices.Sort(attributeKeys)
	}
	tagKeys := []string{}
	for _, tag := range state.Tags {
		if tag.Path == path {
			tagKeys = append(tagKeys, tag.Key)
		}
	}
	slices.Sort(tagKeys)

	held := []string{}
	if hasDescription {
		held = append(held, "a description")
	}
	if len(tagKeys) > 0 {
		held = append(held, counted(len(tagKeys), "tag"))
	}
	if len(attributeKeys) > 0 {
		held = append(held, counted(len(attributeKeys), "attribute"))
	}

	return apierr.New(apierr.CodePathHasMetadata, fmt.Sprintf("%s has %s; unregistering it would delete them", path, listed(held)), map[string]any{
		"storage_id":     id.String(),
		"path":           path,
		"description":    hasDescription,
		"tag_keys":       tagKeys,
		"attribute_keys": attributeKeys,
	})
}

// counted is "1 tag" or "3 tags".
func counted(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}

	return fmt.Sprintf("%d %ss", count, noun)
}

// listed joins items as "a", "a and b" or "a, b and c".
func listed(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}

	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}
