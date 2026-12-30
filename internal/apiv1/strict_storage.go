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
// details.field, nested as the contract writes it (options.region) and down to
// the key of a tag (tags.team).

// tagsMember says how a body takes its tags: values that are strings, and in
// a patch null for a value too. A body that registers a path is a patch of the
// path when it is registered already.
type tagsMember struct {
	nullValues bool
}

// The members of the objects nested in the storage bodies, checked when
// each is decoded; the body's search for its first unknown member reads
// their names too.
var (
	newFilesystemMembers = []objectMember{
		{name: "path"},
		{name: "external_uri"},
		{name: "machine_id"},
		{name: "mount_only"},
		{name: "write_marker"},
		{name: "marker_id"},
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

// UnmarshalJSON decodes an addStorage body, which has exactly one of uri and
// filesystem, and the other members only beside the one that takes them.
func (request *CreateStorageRequest) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "", []objectMember{
		{name: "uri"},
		{name: "filesystem", members: newFilesystemMembers},
		{name: "options"},
		{name: "pricing_settings", members: pricingMembers(false)},
		{name: "slug", nullable: true},
		{name: "description"},
		{name: "tags"},
		{name: "attributes"},
		{name: "live_listing"},
		{name: "inventory_retention"},
		{name: "cloud_account_id"},
		{name: "anonymous"},
		{name: "reader"},
		{name: "lookup_location"},
		{name: "refresh"},
	})
	if err != nil {
		return err
	}
	_, bucket := members["uri"]
	_, filesystem := members["filesystem"]
	switch {
	case bucket && filesystem:
		return memberError("filesystem", `is not taken beside "uri": a storage is a Filesystem or a Bucket`)
	case !bucket && !filesystem:
		return memberError("uri", `is required for a Bucket, or "filesystem" for a Filesystem`)
	case bucket && isJSONNull(members["slug"]):
		return memberError("slug", "cannot be null")
	case filesystem && isJSONNull(members["slug"]):
		if fsMembers, fsErr := readMembers(members["filesystem"], "filesystem"); fsErr == nil {
			if _, hasExternalURI := fsMembers["external_uri"]; hasExternalURI {
				return memberError("slug", "cannot be null")
			}
		}
	}
	for _, name := range []string{"options", "pricing_settings"} {
		if _, given := members[name]; given && filesystem {
			return memberError(name, "is not taken by a Filesystem")
		}
	}
	if err := checkTags(members, "", tagsMember{}); err != nil {
		return err
	}
	// PricingSettings are in answers too, where a member a later server adds
	// is let through, so they are checked here and not when decoded.
	if raw, given := members["pricing_settings"]; given {
		if _, err := readObject(raw, "pricing_settings", pricingMembers(false)); err != nil {
			return err
		}
	}
	if err := checkOptionValues(members, false); err != nil {
		return err
	}

	type closed CreateStorageRequest
	return decodeObject(data, (*closed)(request), "")
}

// UnmarshalJSON decodes a checkNewStorage body.
func (request *CheckStorageRequest) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "", []objectMember{
		{name: "uri", required: true},
		{name: "options"},
		{name: "cloud_account_id"},
		{name: "anonymous"},
	})
	if err != nil {
		return err
	}
	if err := checkOptionValues(members, false); err != nil {
		return err
	}

	type closed CheckStorageRequest
	return decodeObject(data, (*closed)(request), "")
}

// OptionValues are a Bucket's options on the wire, by name: each a string or
// a bool, and in a patch nil for one to remove.
type OptionValues map[string]any

// checkOptionValues refuses options that are not an object of strings and
// booleans, naming the option at fault. Whether the Bucket's protocol has the
// option, and of which type, is for the operation.
func checkOptionValues(members map[string]json.RawMessage, patch bool) error {
	return checkOptionValuesAt(members, "options", patch)
}

func checkOptionValuesAt(members map[string]json.RawMessage, field string, patch bool) error {
	raw, present := members["options"]
	if !present {
		return nil
	}
	options, err := readMembers(raw, field)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(options)) {
		var value any
		if err := json.Unmarshal(options[name], &value); err != nil {
			return memberError(memberPath(field, name), "is not a string or a boolean")
		}
		switch value.(type) {
		case string, bool:
		case nil:
			if !patch {
				return memberError(memberPath(field, name), "cannot be null")
			}
		default:
			return memberError(memberPath(field, name), "is not a string or a boolean")
		}
	}
	return nil
}

// pricingMembers are the members of PricingSettings, which only a patch
// takes as null.
func pricingMembers(nullable bool) []objectMember {
	var members []objectMember
	for _, name := range []string{"location", "location_type", "data_locations", "region", "account_kind", "redundancy"} {
		members = append(members, objectMember{name: name, nullable: nullable})
	}
	return members
}

// UnmarshalJSON decodes the pricing settings of an updateStorage patch.
func (patch *PricingSettingsPatch) UnmarshalJSON(data []byte) error {
	type closed PricingSettingsPatch
	return decodeClosed(data, (*closed)(patch), "pricing_settings", pricingMembers(true))
}

// UnmarshalJSON decodes the filesystem of an addStorage body.
func (request *NewFilesystem) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "filesystem", newFilesystemMembers)
	if err != nil {
		return err
	}
	_, hasPath := members["path"]
	_, hasExternalURI := members["external_uri"]
	switch {
	case hasPath && hasExternalURI:
		return memberError("filesystem.external_uri", `is not taken beside "filesystem.path"`)
	case !hasPath && !hasExternalURI:
		return memberError("filesystem.path", "is required")
	case hasExternalURI:
		for _, name := range []string{"machine_id", "mount_only", "write_marker", "marker_id", "boot_volume_group"} {
			if _, given := members[name]; given {
				return memberError("filesystem."+name, `is not taken beside "filesystem.external_uri"`)
			}
		}
	}
	if group, given := members["boot_volume_group"]; given {
		if err := checkBootVolumeGroup(group, "filesystem.boot_volume_group"); err != nil {
			return err
		}
	}

	type closed NewFilesystem
	return decodeObject(data, (*closed)(request), "filesystem")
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
	type closed WriteMarkerRequest
	return decodeClosed(data, (*closed)(request), "", []objectMember{{name: "force"}})
}

// UnmarshalJSON decodes an updateStorage patch. The body is an object, {}
// included. Null clears description, cloud_account_id, inventory_id, all
// tags, all container attributes, a tag or attribute by key, an option by
// name, and the pricing settings, whole or by member. Every other member
// refuses null.
func (patch *StoragePatch) UnmarshalJSON(data []byte) error {
	members, err := readObject(data, "", []objectMember{
		{name: "slug"},
		{name: "description", nullable: true},
		{name: "tags", nullable: true},
		{name: "attributes", nullable: true},
		{name: "add_attributes"},
		{name: "remove_attribute_values"},
		{name: "live_listing"},
		{name: "inventory_retention"},
		{name: "cloud_account_id", nullable: true},
		{name: "anonymous"},
		{name: "reader"},
		{name: "inventory_id", nullable: true},
		{name: "filesystem", members: filesystemPatchMembers},
		{name: "options"},
		{name: "pricing_settings", nullable: true, members: pricingMembers(true)},
	})
	if err != nil {
		return err
	}
	if err := checkTags(members, "", tagsMember{nullValues: true}); err != nil {
		return err
	}
	if err := checkStringListMap(members, "add_attributes"); err != nil {
		return err
	}
	if err := checkStringListMap(members, "remove_attribute_values"); err != nil {
		return err
	}
	if err := checkOptionValues(members, true); err != nil {
		return err
	}

	type closed StoragePatch
	return decodeObject(data, (*closed)(patch), "")
}

// UnmarshalJSON decodes the filesystem of an updateStorage patch,
// whose path is never empty.
func (patch *FilesystemPatch) UnmarshalJSON(data []byte) error {
	if _, err := readObject(data, "filesystem", filesystemPatchMembers); err != nil {
		return err
	}

	type closed FilesystemPatch
	if err := decodeObject(data, (*closed)(patch), "filesystem"); err != nil {
		return err
	}
	if patch.Path.Set && patch.Path.Value == "" {
		return memberError("filesystem.path", "is empty")
	}

	return nil
}

// checkTags refuses the member tags of the object at the member path at, ""
// for the body itself, when it is not an object of strings, naming the key
// whose value is at fault. Every body that writes tags is checked here. Keys
// themselves are left to tag validation, which names them in its own way.
func checkTags(members map[string]json.RawMessage, at string, rule tagsMember) error {
	raw, present := members["tags"]
	if !present || isJSONNull(raw) {
		return nil
	}

	at = memberPath(at, "tags")
	tags, err := readMembers(raw, at)
	if err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		field := memberPath(at, key)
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
