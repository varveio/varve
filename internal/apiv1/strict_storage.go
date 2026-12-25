// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// The storage request bodies, createStorage's and updateStorage's, take a
// member only under the exact name the contract declares, where
// encoding/json alone would also take a case-folded spelling. A required
// member that is absent, and null for a member the contract does not make
// nullable, are refused, and so is a member, or a key of tags, given more
// than once, which one reading would judge and another decode. Every
// refusal that one member causes is INVALID_REQUEST naming it in
// details.field, nested as the contract writes it (settings.region) and down to
// the key of a tag (tags.team).

// tagsMember says how a closed storage object takes its tags: values that
// are strings, and in a patch null for a value too.
type tagsMember struct {
	nullValues bool
}

// The members of the objects nested in the storage bodies, checked when
// each is decoded; the body's search for its first unknown member reads
// their names too.
var (
	newFilesystemMembers = []objectMember{
		{name: "path", required: true},
		{name: "machine_id"},
		{name: "mount_only"},
		{name: "write_marker"},
		{name: "boot_volume_group", members: bootVolumeGroupMembers},
	}
	bootVolumeGroupMembers = []objectMember{
		{name: "firmlinks", required: true},
	}
	firmlinkMembers = []objectMember{
		{name: "machine_path", required: true},
		{name: "filesystem_path", required: true},
	}
	filesystemPatchMembers = []objectMember{
		{name: "path"},
	}
)

// bucketSettingsShape is one Bucket protocol's settings objects, as the
// generated bucketSettings gives them for each protocol of the StorageProtocol
// enum: the members of its create and of its patch settings, and a new
// value of the type each decodes into.
type bucketSettingsShape struct {
	create, patch       []objectMember
	newCreate, newPatch func() any
}

// UnmarshalJSON decodes a createStorage body and validates settings against its selectors.
func (request *CreateStorageRequest) UnmarshalJSON(data []byte) error {
	declared := []objectMember{
		{name: "slug", nullable: true},
		{name: "description"},
		{name: "tags"},
		{name: "live_listing"},
		{name: "inventory_retention"},
		{name: "cloud_account_id"},
		{name: "anonymous"},
		{name: "reader"},
		{name: "lookup_location"},
		{name: "refresh"},
		{name: "kind", required: true},
		{name: "protocol"},
		{name: "settings", required: true},
	}
	members, err := readStorageObject(data, declared, true)
	if err != nil {
		return err
	}
	if isJSONNull(members["slug"]) {
		var kind StorageKind
		_ = json.Unmarshal(members["kind"], &kind)
		if kind != StorageKindFilesystem {
			return memberError("slug", "cannot be null")
		}
	}

	type closed CreateStorageRequest
	return decodeObject(data, (*closed)(request), "")
}

// readStorageObject uses the parent's selectors to choose the nested schema.
func readStorageObject(data []byte, declared []objectMember, create bool) (map[string]json.RawMessage, error) {
	members, err := readMembers(data, "")
	if err != nil {
		return nil, err
	}

	raw, hasSettings := members["settings"]
	kind, protocol, selectorErr := storageSelectors(members, hasSettings, create)
	var target any
	if hasSettings && selectorErr == nil {
		var nested []objectMember
		switch {
		case kind == StorageKindFilesystem && create:
			nested, target = newFilesystemMembers, new(NewFilesystem)
		case kind == StorageKindFilesystem:
			nested, target = filesystemPatchMembers, new(FilesystemPatch)
		case create:
			nested, target = bucketSettings[protocol].create, bucketSettings[protocol].newCreate()
		default:
			nested, target = bucketSettings[protocol].patch, bucketSettings[protocol].newPatch()
		}
		declared[len(declared)-1].members = nested
	}

	if _, err := readObject(data, "", declared); err != nil {
		return nil, err
	}
	if selectorErr != nil {
		return nil, selectorErr
	}
	if err := checkStorageTags(members, tagsMember{nullValues: !create}); err != nil {
		return nil, err
	}
	if target != nil {
		if err := json.Unmarshal(raw, target); err != nil {
			return nil, err
		}
	}
	return members, nil
}

func storageSelectors(members map[string]json.RawMessage, hasSettings, create bool) (StorageKind, StorageProtocol, error) {
	rawKind, hasKind := members["kind"]
	rawProtocol, hasProtocol := members["protocol"]
	if !hasSettings && !create {
		switch {
		case hasKind:
			return "", "", memberError("kind", "requires settings")
		case hasProtocol:
			return "", "", memberError("protocol", "requires settings")
		default:
			return "", "", nil
		}
	}
	if !hasKind {
		return "", "", memberError("kind", "is required")
	}

	var kind StorageKind
	if json.Unmarshal(rawKind, &kind) != nil || !kind.Valid() {
		return "", "", memberError("kind", "must be filesystem or bucket")
	}
	if kind == StorageKindFilesystem {
		if hasProtocol {
			return "", "", memberError("protocol", "is not taken by a Filesystem")
		}
		return kind, "", nil
	}
	if !hasProtocol {
		return "", "", memberError("protocol", "is required")
	}
	var protocol StorageProtocol
	if json.Unmarshal(rawProtocol, &protocol) != nil || !protocol.Valid() {
		return "", "", memberError("protocol", "is not a supported Bucket protocol")
	}
	return kind, protocol, nil
}

// UnmarshalJSON decodes a Filesystem create settings object.
func (request *NewFilesystem) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "settings", newFilesystemMembers)
	if err != nil {
		return err
	}
	if group, given := members["boot_volume_group"]; given {
		if err := checkBootVolumeGroup(group, "settings.boot_volume_group"); err != nil {
			return err
		}
	}

	type closed NewFilesystem
	return decodeObject(data, (*closed)(request), "settings")
}

// checkBootVolumeGroup checks the members of a boot volume group a request
// gives at the member path at. An answer's group is decoded without it.
func checkBootVolumeGroup(data []byte, at string) error {
	members, err := readObject(data, at, bootVolumeGroupMembers)
	if err != nil {
		return err
	}

	at = memberPath(at, "firmlinks")
	var firmlinks []json.RawMessage
	if err := json.Unmarshal(members["firmlinks"], &firmlinks); err != nil {
		return memberError(at, "is not an array")
	}
	for index, firmlink := range firmlinks {
		if _, err := readObject(firmlink, fmt.Sprintf("%s[%d]", at, index), firmlinkMembers); err != nil {
			return err
		}
	}

	return nil
}

// UnmarshalJSON decodes a writeStorageMarker body.
func (request *WriteMarkerRequest) UnmarshalJSON(data []byte) error {
	if _, err := readObject(data, "", []objectMember{{name: "force"}}); err != nil {
		return err
	}

	type closed WriteMarkerRequest
	return decodeObject(data, (*closed)(request), "")
}

// UnmarshalJSON decodes an updateStorage patch. The body is an object, {}
// included. Null clears description, cloud_account_id, inventory_id, all
// tags, or a tag by key. Slug, live_listing, inventory_retention, anonymous,
// reader and settings and its selectors refuse null.
func (patch *StoragePatch) UnmarshalJSON(data []byte) error {
	declared := []objectMember{
		{name: "slug"},
		{name: "description", nullable: true},
		{name: "tags", nullable: true},
		{name: "live_listing"},
		{name: "inventory_retention"},
		{name: "cloud_account_id", nullable: true},
		{name: "anonymous"},
		{name: "reader"},
		{name: "inventory_id", nullable: true},
		{name: "kind"},
		{name: "protocol"},
		{name: "settings"},
	}
	_, err := readStorageObject(data, declared, false)
	if err != nil {
		return err
	}

	type closed StoragePatch
	return decodeObject(data, (*closed)(patch), "")
}

// UnmarshalJSON decodes Filesystem patch settings, whose path is
// never empty.
func (patch *FilesystemPatch) UnmarshalJSON(data []byte) error {
	if _, err := readObject(data, "settings", filesystemPatchMembers); err != nil {
		return err
	}

	type closed FilesystemPatch
	if err := decodeObject(data, (*closed)(patch), "settings"); err != nil {
		return err
	}
	if patch.Path.Set && patch.Path.Value == "" {
		return memberError("settings.path", "is empty")
	}

	return nil
}

// checkStorageTags refuses tags that are not an object of strings, naming
// the key whose value is at fault. Keys themselves are left to tag
// validation, which names them in its own way.
func checkStorageTags(members map[string]json.RawMessage, rule tagsMember) error {
	raw, present := members["tags"]
	if !present || isJSONNull(raw) {
		return nil
	}

	tags, err := readMembers(raw, "tags")
	if err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		field := memberPath("tags", key)
		if isJSONNull(tags[key]) {
			if rule.nullValues {
				continue
			}
			return memberError(field, "cannot be null")
		}
		var value string
		if err := json.Unmarshal(tags[key], &value); err != nil {
			return memberError(field, "is not a string")
		}
	}

	return nil
}
