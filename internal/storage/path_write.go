// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// PathPatch is what one write sets and removes on a path, as a JSON Merge
// Patch gives it. A nil Description leaves the description, and
// RemoveDescription removes it. In Tags and Attributes a key with a value
// sets it and a key with nil removes it; other keys are left alone.
// RemoveTags and RemoveAttributes remove every key a request may remove,
// leaving those in Varve's namespace.
type PathPatch struct {
	Description       *string
	RemoveDescription bool
	Tags              map[string]*string
	RemoveTags        bool
	Attributes        map[string]AttributeValue
	RemoveAttributes  bool
}

// sets reports whether the patch sets anything, which is what makes an
// edit of a path that is not registered register it.
func (patch PathPatch) sets() bool {
	if patch.Description != nil {
		return true
	}
	for _, value := range patch.Tags {
		if value != nil {
			return true
		}
	}
	for _, value := range patch.Attributes {
		if value != nil {
			return true
		}
	}

	return false
}

// PathWrite is what CreatePath or UpdatePath did.
type PathWrite struct {
	// Path is the path as it is stored: on a Filesystem that ignores case,
	// the spelling the disk returned for a path the write looked at.
	Path    string
	Created bool
	Changed bool
	// State is the path's state as the write's transaction left it, its
	// registration included; empty when the write did not read it.
	State MetadataState
}

// PathLook looks at a path on a Filesystem's disk before a write may
// register it. LookAtPath walks path one component at a time from the
// Filesystem's root at locator, follows no symbolic link and reads no
// contents. It refuses a path that is a symbolic link or has one among its
// components with INVALID_PATH, and returns path in the spelling the disk
// returns for each component that exists. A root it cannot open is no
// refusal: path is returned as given.
type PathLook interface {
	LookAtPath(ctx context.Context, locator, path string) (string, error)
}

// CreatePath registers path, whatever the patch holds, and applies the patch
// in the same transaction. A path already registered is a repeat: the patch
// is applied and Created is false.
func (s *Service) CreatePath(ctx context.Context, id extid.StorageID, path string, patch PathPatch) (PathWrite, error) {
	return s.writePath(ctx, id, path, patch, true)
}

// UpdatePath applies the patch to path in one transaction. A patch that sets
// something registers a path that is not registered; one that only removes
// writes nothing to such a path.
func (s *Service) UpdatePath(ctx context.Context, id extid.StorageID, path string, patch PathPatch) (PathWrite, error) {
	return s.writePath(ctx, id, path, patch, patch.sets())
}

// writePath checks and looks as preparePathWrite does, reads the figures
// that registering a new path of a Bucket publishes (registrationFigures),
// then writes in one transaction.
func (s *Service) writePath(ctx context.Context, id extid.StorageID, path string, patch PathPatch, register bool) (PathWrite, error) {
	write, state, err := s.preparePathWrite(ctx, id, path, patch, register)
	if err != nil {
		return PathWrite{}, err
	}
	if register && state.Registration == nil {
		source, err := s.registrationSource(ctx, id)
		if err != nil {
			return PathWrite{}, err
		}
		if write.Figures, err = s.registrationFigures(ctx, id, source, write.Path, nil); err != nil {
			return PathWrite{}, err
		}
	}

	results, err := s.repository.ApplyRegistrationsAtomically(ctx, id, []RegistrationWrite{write}, s.now().UTC())
	var attributed *RegistrationWriteError
	if errors.As(err, &attributed) {
		err = attributed.Err
	}
	if err != nil {
		return PathWrite{}, mapStorageNotFound(id, err)
	}
	if len(results) != 1 {
		return PathWrite{}, fmt.Errorf("storage: path write gave %d results", len(results))
	}

	return PathWrite{Path: write.Path, Created: results[0].Created, Changed: results[0].Created || results[0].MetadataChanged, State: results[0].State}, nil
}

// preparePathWrite checks the whole patch, looks on the disk at a path that
// has no row and that the write would register, and returns the write as
// the repository takes it, with the path's state as stored before it. The
// write's path is the stored spelling. Edits of a registered path, and a
// patch that only removes, read no storage.
func (s *Service) preparePathWrite(ctx context.Context, id extid.StorageID, path string, patch PathPatch, register bool) (RegistrationWrite, MetadataState, error) {
	if err := validatePath(id, path); err != nil {
		return RegistrationWrite{}, MetadataState{}, err
	}
	input, err := pathPatchInput(patch)
	if err != nil {
		return RegistrationWrite{}, MetadataState{}, err
	}

	state, err := s.repository.GetMetadataState(ctx, id.Owner(), path)
	if err != nil {
		return RegistrationWrite{}, MetadataState{}, mapStorageNotFound(id, err)
	}
	if state.Registration == nil && register {
		stored, err := s.lookAtNewPath(ctx, id, path)
		if err != nil {
			return RegistrationWrite{}, MetadataState{}, err
		}
		if stored != path {
			path = stored
			if state, err = s.repository.GetMetadataState(ctx, id.Owner(), path); err != nil {
				return RegistrationWrite{}, MetadataState{}, mapStorageNotFound(id, err)
			}
		}
	}
	if err := checkPatchedAttributes(state, input); err != nil {
		return RegistrationWrite{}, MetadataState{}, err
	}

	input.OnlyIfRegistered = !register
	return RegistrationWrite{Path: path, Input: input}, state, nil
}

// lookAtNewPath looks at a path that has no row on the disk of a Filesystem
// this machine reads, and returns it as it will be stored. A Bucket, a
// Filesystem of another machine, and a service whose inspector has no look
// get no look.
func (s *Service) lookAtNewPath(ctx context.Context, id extid.StorageID, path string) (string, error) {
	look, ok := s.files.(PathLook)
	if !ok || id.Type != extid.Filesystem || path == "" {
		return path, nil
	}
	filesystem, err := s.repository.GetFilesystemByID(ctx, id.Payload)
	if err != nil {
		return "", mapStorageNotFound(id, err)
	}
	if !filesystem.OnRecordMachine {
		return path, nil
	}

	stored, err := look.LookAtPath(ctx, filesystem.CurrentLocator, path)
	if err != nil {
		return "", err
	}
	if !storagepath.Valid(id, stored) {
		return "", fmt.Errorf("storage: the disk spelled %q as an invalid path", path)
	}

	return stored, nil
}

// KeyClass is the grammar of a tag or attribute key but for its bound,
// MaxKeyLength, as a regular expression without anchors; a key in it is
// ASCII, so its length in bytes is its length in characters.
const KeyClass = `[a-z0-9][a-z0-9._-]*`

var keyGrammar = regexp.MustCompile(`^` + KeyClass + `$`)

// MaxKeyLength is the longest tag or attribute key, in characters.
const MaxKeyLength = 128

// checkWriteKey refuses a key a request writes when it is outside the key
// grammar or in Varve's namespace, which a request may not set or remove.
func checkWriteKey(key string) error {
	if !keyGrammar.MatchString(key) || len(key) > MaxKeyLength {
		return apierr.New(apierr.CodeInvalidKey, fmt.Sprintf(`"%s" is not a key: a key is at most %d lowercase letters, digits, '.', '_' and '-', starting with a letter or digit`, key, MaxKeyLength), map[string]any{
			"key":    key,
			"reason": "grammar",
		})
	}
	if strings.HasPrefix(key, ReservedKeyPrefix) {
		return apierr.New(apierr.CodeInvalidKey, fmt.Sprintf(`"%s" is written by Varve itself: a request may not set or remove a key beginning %q`, key, ReservedKeyPrefix), map[string]any{
			"key":    key,
			"reason": "reserved",
		})
	}

	return nil
}

// pathPatchInput checks every member of the patch and returns it as the
// repository writes it. Keys are checked before values, a removal's key
// included, and members are checked in key order so the first refusal is
// the same on every run.
func pathPatchInput(patch PathPatch) (RegisterPathInput, error) {
	input := RegisterPathInput{
		Tags:             map[string]string{},
		ClearDescription: patch.RemoveDescription,
		ClearTags:        patch.RemoveTags,
		ClearAttributes:  patch.RemoveAttributes,
	}

	if patch.Description != nil {
		description, err := cleanDescription(*patch.Description)
		if err != nil {
			return RegisterPathInput{}, atField(err, "description")
		}
		input.Description = &description
	}

	for _, key := range slices.Sorted(maps.Keys(patch.Tags)) {
		if err := checkWriteKey(key); err != nil {
			return RegisterPathInput{}, err
		}
		value := patch.Tags[key]
		if value == nil {
			input.RemoveTags = append(input.RemoveTags, key)
			continue
		}
		cleaned, err := cleanTagValue(*value)
		if err != nil {
			return RegisterPathInput{}, atField(err, "tags."+key)
		}
		input.Tags[key] = cleaned
	}

	for _, key := range slices.Sorted(maps.Keys(patch.Attributes)) {
		if err := checkWriteKey(key); err != nil {
			return RegisterPathInput{}, err
		}
		value := patch.Attributes[key]
		if value == nil {
			input.RemoveAttributes = append(input.RemoveAttributes, key)
			continue
		}
		canonical, _, err := canonicalAttributeValue(value)
		if err != nil {
			return RegisterPathInput{}, atField(err, "attributes."+key)
		}
		if input.Attributes == nil {
			input.Attributes = map[string]AttributeValue{}
		}
		input.Attributes[key] = canonical
	}

	return input, nil
}

// cleanTagValue trims a tag value and refuses one that is empty, holds NUL
// or is not UTF-8.
func cleanTagValue(value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", apierr.New(apierr.CodeInvalidRequest, "a tag value must be valid UTF-8", nil)
	}
	if strings.ContainsRune(value, '\x00') {
		return "", apierr.New(apierr.CodeInvalidRequest, "a tag value must not contain NUL", nil)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", apierr.New(apierr.CodeInvalidRequest, "a tag value must not be empty", nil)
	}

	return value, nil
}

// checkPatchedAttributes applies the attribute size limit to what the path
// would hold after the patch, so the refusal names its member. The adapter
// checks the same limit again inside the transaction.
func checkPatchedAttributes(state MetadataState, input RegisterPathInput) error {
	if len(input.Attributes) == 0 {
		return nil
	}

	merged := map[string]AttributeValue{}
	if state.Registration != nil {
		for key, value := range state.Registration.Attributes {
			if !input.ClearAttributes || strings.HasPrefix(key, ReservedKeyPrefix) {
				merged[key] = value
			}
		}
	}
	for _, key := range input.RemoveAttributes {
		delete(merged, key)
	}
	maps.Copy(merged, input.Attributes)

	if _, err := CanonicalAttributesJSON(merged); err != nil {
		return atField(err, "attributes")
	}

	return nil
}

// atField is an INVALID_REQUEST refusal naming the one member at fault.
// Another failure is returned as it is.
func atField(err error, field string) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest {
		return err
	}

	return apierr.Wrap(apierr.CodeInvalidRequest, fmt.Sprintf(`"%s": %s`, field, failure.Message()), map[string]any{"field": field}, err)
}
