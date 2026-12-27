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
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/storagepath"
)

// PathPatch is what one write sets and removes on a path, as a JSON Merge
// Patch gives it. A nil Description leaves the description, and
// RemoveDescription removes it. In Tags and Attributes a key with a value
// sets it and a key with nil (or [] for Attributes) removes it; other keys
// are left alone. RemoveTags and RemoveAttributes remove every key a request
// may remove, leaving those in Varve's namespace. AddAttributes adds members
// to string-set attributes (or promotes a non-empty scalar string), and
// RemoveAttributeValues removes members from string-set attributes.
type PathPatch struct {
	Description           *string
	RemoveDescription     bool
	Tags                  map[string]*string
	RemoveTags            bool
	Attributes            map[string]AttributeValue
	RemoveAttributes      bool
	AddAttributes         map[string][]string
	RemoveAttributeValues map[string][]string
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
		if value != nil && !isEmptyAttributeArray(value) {
			return true
		}
	}
	if len(patch.AddAttributes) > 0 {
		return true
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
	// registration included, when StateRead. A nil registration is then a
	// path that the write's transaction found unregistered and left so,
	// whatever another call has written since.
	State MetadataState
	// StateRead reports that the write's transaction read State. A write
	// that did not read it leaves State empty.
	StateRead bool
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
		source, err := s.UpdatableFiguresSource(ctx, id)
		if err != nil {
			return PathWrite{}, err
		}
		if write.Figures, err = s.registrationFigures(ctx, id, source, write.Path, 0); err != nil {
			return PathWrite{}, err
		}
	}

	results, err := s.repository.ApplyRegistrationsAtomically(ctx, id, []RegistrationWrite{write}, Instant(s.now()))
	var attributed *RegistrationWriteError
	if errors.As(err, &attributed) {
		err = attributed.Err
	}
	if err != nil {
		return PathWrite{}, MapStorageNotFound(id, err)
	}
	if len(results) != 1 {
		return PathWrite{}, fmt.Errorf("storage: path write gave %d results", len(results))
	}

	return PathWrite{Path: write.Path, Created: results[0].Created, Changed: results[0].Created || results[0].MetadataChanged, State: results[0].State, StateRead: true}, nil
}

// preparePathWrite checks the whole patch, looks on the disk at a path that
// has no row and that the write would register, and returns the write as
// the repository takes it, with the path's state as stored before it. The
// write's path is the stored spelling. Edits of a registered path, and a
// patch that only removes, read no storage.
func (s *Service) preparePathWrite(ctx context.Context, id extid.StorageID, path string, patch PathPatch, register bool) (RegistrationWrite, MetadataState, error) {
	if err := ValidatePath(id, path); err != nil {
		return RegistrationWrite{}, MetadataState{}, err
	}
	input, err := pathPatchInput(patch)
	if err != nil {
		return RegistrationWrite{}, MetadataState{}, err
	}

	state, err := s.repository.GetMetadataState(ctx, id.Owner(), path)
	if err != nil {
		return RegistrationWrite{}, MetadataState{}, MapStorageNotFound(id, err)
	}
	if state.Registration == nil && register {
		stored, err := s.lookAtNewPath(ctx, id, path)
		if err != nil {
			return RegistrationWrite{}, MetadataState{}, err
		}
		if stored != path {
			path = stored
			if state, err = s.repository.GetMetadataState(ctx, id.Owner(), path); err != nil {
				return RegistrationWrite{}, MetadataState{}, MapStorageNotFound(id, err)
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
// Filesystem of another machine, and a service with no inspector get no
// look.
func (s *Service) lookAtNewPath(ctx context.Context, id extid.StorageID, path string) (string, error) {
	if s.files == nil || id.Type != extid.Filesystem || path == "" {
		return path, nil
	}
	filesystem, err := s.repository.GetFilesystemByID(ctx, id.Payload)
	if err != nil {
		return "", MapStorageNotFound(id, err)
	}
	if !filesystem.OnRecordMachine {
		return path, nil
	}

	stored, err := s.files.LookAtPath(ctx, filesystem.CurrentLocator, path)
	if err != nil {
		return "", err
	}
	if !storagepath.Valid(id, stored) {
		return "", fmt.Errorf("storage: the disk spelled %q as an invalid path", path)
	}

	return stored, nil
}

// checkWriteKey refuses a key a request writes when it is outside the key
// grammar or in Varve's namespace, which a request may not set or remove.
func checkWriteKey(key string) error {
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

	if patch.RemoveAttributes {
		if len(patch.Attributes) > 0 {
			return RegisterPathInput{}, apierr.New(apierr.CodeInvalidRequest, `"attributes" cannot be set alongside clearing all attributes`, map[string]any{"field": "attributes"})
		}
		if len(patch.AddAttributes) > 0 {
			return RegisterPathInput{}, apierr.New(apierr.CodeInvalidRequest, `"add_attributes" cannot be used when clearing all attributes`, map[string]any{"field": "add_attributes"})
		}
		if len(patch.RemoveAttributeValues) > 0 {
			return RegisterPathInput{}, apierr.New(apierr.CodeInvalidRequest, `"remove_attribute_values" cannot be used when clearing all attributes`, map[string]any{"field": "remove_attribute_values"})
		}
	}

	for _, key := range slices.Sorted(maps.Keys(patch.Attributes)) {
		if err := checkWriteKey(key); err != nil {
			return RegisterPathInput{}, err
		}
		value := patch.Attributes[key]
		if value == nil || isEmptyAttributeArray(value) {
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

	for _, key := range slices.Sorted(maps.Keys(patch.AddAttributes)) {
		if err := checkWriteKey(key); err != nil {
			return RegisterPathInput{}, err
		}
		if _, inSet := patch.Attributes[key]; inSet {
			return RegisterPathInput{}, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"add_attributes.%s" cannot edit a key also given in attributes`, key), map[string]any{"field": "add_attributes." + key})
		}
		members, err := validateAttributeSetMembers(patch.AddAttributes[key], "add_attributes."+key)
		if err != nil {
			return RegisterPathInput{}, err
		}
		if input.AddAttributes == nil {
			input.AddAttributes = map[string][]string{}
		}
		input.AddAttributes[key] = members
	}

	for _, key := range slices.Sorted(maps.Keys(patch.RemoveAttributeValues)) {
		if err := checkWriteKey(key); err != nil {
			return RegisterPathInput{}, err
		}
		if _, inSet := patch.Attributes[key]; inSet {
			return RegisterPathInput{}, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"remove_attribute_values.%s" cannot edit a key also given in attributes`, key), map[string]any{"field": "remove_attribute_values." + key})
		}
		if _, inAdd := patch.AddAttributes[key]; inAdd {
			return RegisterPathInput{}, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"remove_attribute_values.%s" cannot edit a key also given in add_attributes`, key), map[string]any{"field": "remove_attribute_values." + key})
		}
		members, err := validateAttributeSetMembers(patch.RemoveAttributeValues[key], "remove_attribute_values."+key)
		if err != nil {
			return RegisterPathInput{}, err
		}
		if input.RemoveAttributeValues == nil {
			input.RemoveAttributeValues = map[string][]string{}
		}
		input.RemoveAttributeValues[key] = members
	}

	return input, nil
}

// cleanTagValue trims a tag value and refuses one that is empty, holds NUL,
// is not UTF-8, or exceeds MaxTagValueBytes.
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
	if len(value) > MaxTagValueBytes {
		return "", apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("a tag value must be at most %d UTF-8 bytes", MaxTagValueBytes), nil)
	}

	return value, nil
}

// checkPatchedAttributes applies the attribute mutation rules and size limit
// to what the path would hold after the patch, so the refusal names its
// member. The adapter checks the same rules again inside the transaction.
func checkPatchedAttributes(state MetadataState, input RegisterPathInput) error {
	if len(input.Attributes) == 0 && len(input.AddAttributes) == 0 && len(input.RemoveAttributeValues) == 0 {
		return nil
	}

	var existing map[string]AttributeValue
	if state.Registration != nil {
		existing = state.Registration.Attributes
	}
	if _, _, err := ApplyAttributeMutationsInput(existing, input); err != nil {
		return err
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
