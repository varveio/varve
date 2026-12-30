// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
)

// The applyPathBatch body and each of its items take a member only under
// the exact name the contract declares, where encoding/json alone would
// also take a case-folded spelling: {"ITEMS":[...]} is refused, not read
// as items. A member given more than once is refused too. A refusal of a
// member names it in details.field, an item's member after the item's
// index, as items[0].zebra, and so does one of a tag's value, as
// items[0].tags.team; any other refusal of an item names items.

var pathBatchItemMembers = []objectMember{
	{name: "path", nullable: true},
	{name: "description", nullable: true},
	{name: "tags", nullable: true},
	{name: "attributes", nullable: true},
	{name: "refresh"},
}

var pathBatchItemRequiredMembers = []objectMember{
	{name: "path", required: true},
	{name: "description", nullable: true},
	{name: "tags", nullable: true},
	{name: "attributes", nullable: true},
	{name: "refresh"},
}

// UnmarshalJSON requires a non-null items and refuses any other member
// than items, atomic, dry_run and anonymous, and any other member of an item
// than path, description, tags, attributes and refresh. The members are
// checked in the order sent, an item's members when the scan reaches items,
// so the one named is the first at fault as sent.
func (request *PathBatchRequest) UnmarshalJSON(data []byte) error {
	members, names, err := readMembersInOrder(data, "")
	if err != nil {
		return err
	}
	for _, name := range names {
		switch name {
		case "items":
			if isJSONNull(members[name]) {
				return memberError("items", "cannot be null")
			}
			if err := readBatchItems(members[name]); err != nil {
				return err
			}
		case "atomic", "dry_run", "anonymous":
			if isJSONNull(members[name]) {
				return memberError(name, "cannot be null")
			}
		default:
			return memberError(name, "is not a member")
		}
	}
	if _, present := members["items"]; !present {
		return memberError("items", "is required")
	}

	type closed PathBatchRequest
	return decodeObject(data, (*closed)(request), "")
}

// readBatchItems refuses a member of an item in items that is not path,
// description, tags, attributes or refresh, and tags of the wrong type,
// naming the member after the item's index. An items or an item that is not an object is left to its decoding.
func readBatchItems(items json.RawMessage) error {
	var raw []json.RawMessage
	if json.Unmarshal(items, &raw) != nil {
		return nil
	}

	for index, item := range raw {
		if !bytes.HasPrefix(bytes.TrimSpace(item), []byte("{")) {
			continue
		}
		at := fmt.Sprintf("items[%d]", index)
		members, err := readObject(item, at, pathBatchItemMembers)
		if err != nil {
			return err
		}
		if err := checkTags(members, at, tagsMember{nullValues: true}); err != nil {
			return err
		}
	}
	return nil
}

// UnmarshalJSON requires a non-null path. Every refusal names items.
func (request *PathBatchItem) UnmarshalJSON(data []byte) error {
	type closed PathBatchItem
	if err := decodeClosed(data, (*closed)(request), "", pathBatchItemRequiredMembers); err != nil {
		return batchItemError(err)
	}
	return nil
}

// batchItemError is INVALID_REQUEST naming items for an item's refusal.
func batchItemError(err error) error {
	return apierr.New(apierr.CodeInvalidRequest, err.Error(), map[string]any{"field": "items"})
}
