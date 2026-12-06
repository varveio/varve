// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/wire"
)

// The applyPathBatch body and each of its items take a member only under
// the exact name the contract declares, where encoding/json alone would
// also take a case-folded spelling: {"ITEMS":[...]} is refused, not read
// as items. A member given more than once is refused too. A refusal of a
// member names it in details.field, an item's member after the item's
// index, as items[0].zebra; any other refusal of an item names items.

// UnmarshalJSON requires a non-null items and refuses any other member
// than items, atomic and dry_run, and any other member of an item than
// path, description, tags, attributes and refresh. The members are checked
// in the order sent, an item's members when the scan reaches items, so the
// one named is the first at fault as sent.
func (request *PathBatchRequest) UnmarshalJSON(data []byte) error {
	members, names, err := readMembersInOrder(data, "")
	if err != nil {
		return err
	}
	for _, name := range names {
		switch name {
		case "items":
			if err := readBatchItems(members[name]); err != nil {
				return err
			}
		case "atomic", "dry_run", "anonymous":
		default:
			return memberError(name, "is not a member")
		}
	}

	type closed PathBatchRequest
	body := struct {
		*closed
		Items     wire.Field[[]PathBatchItem] `json:"items"`
		Anonymous optionalMember              `json:"anonymous"`
		Atomic    optionalMember              `json:"atomic"`
		DryRun    optionalMember              `json:"dry_run"`
	}{
		closed:    (*closed)(request),
		Anonymous: optionalMember{"anonymous", &request.Anonymous},
		Atomic:    optionalMember{"atomic", &request.Atomic},
		DryRun:    optionalMember{"dry_run", &request.DryRun},
	}
	if err := wire.UnmarshalClosed(data, &body); err != nil {
		return err
	}

	return assignRequired("items", body.Items, &request.Items)
}

// readBatchItems refuses a member of an item in items that is not path,
// description, tags, attributes or refresh, naming it after the item's
// index. An items or an item that is not an object is left to its decoding.
func readBatchItems(items json.RawMessage) error {
	var raw []json.RawMessage
	if json.Unmarshal(items, &raw) != nil {
		return nil
	}

	declared := []objectMember{
		{name: "path", nullable: true},
		{name: "description", nullable: true},
		{name: "tags", nullable: true},
		{name: "attributes", nullable: true},
		{name: "refresh"},
	}
	for index, item := range raw {
		if !bytes.HasPrefix(item, []byte("{")) {
			continue
		}
		if _, err := readObject(item, fmt.Sprintf("items[%d]", index), declared); err != nil {
			return err
		}
	}
	return nil
}

// UnmarshalJSON requires a non-null path. Every refusal names items.
func (request *PathBatchItem) UnmarshalJSON(data []byte) error {
	type closed PathBatchItem
	body := struct {
		*closed
		Path wire.Field[string] `json:"path"`
	}{closed: (*closed)(request)}
	if err := wire.UnmarshalClosed(data, &body); err != nil {
		return batchItemError(err)
	}

	if err := assignRequired("path", body.Path, &request.Path); err != nil {
		return batchItemError(err)
	}
	return nil
}

// batchItemError is INVALID_REQUEST naming items for an item's refusal.
func batchItemError(err error) error {
	return apierr.New(apierr.CodeInvalidRequest, err.Error(), map[string]any{"field": "items"})
}
