// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"encoding/json"
	"errors"
	"fmt"
)

var (
	entryFactsMembers = []objectMember{
		{name: "size_bytes", nullable: true},
		{name: "allocated_bytes", nullable: true},
		{name: "last_modified_at", nullable: true},
	}
	subtreeFactsMembers = []objectMember{
		{name: "file_count", required: true},
		{name: "size_bytes", required: true, nullable: true},
		{name: "allocated_bytes", required: true, nullable: true},
		{name: "unsized_files", required: true},
		{name: "unmeasured_entries", required: true},
		{name: "last_modified_at", required: true, nullable: true},
	}
	exclusionsMembers = []objectMember{
		{name: "permission_denied", required: true},
		{name: "nested_mount", required: true},
		{name: "symlink", required: true},
		{name: "over_budget", required: true},
		{name: "io_error", required: true},
	}
	pathReadObservationMembers = []objectMember{
		{name: "kind", required: true},
		{name: "coverage", required: true},
		{name: "unread_entries_only"},
		{name: "entry", nullable: true, members: entryFactsMembers},
		{name: "subtree", nullable: true, members: subtreeFactsMembers},
		{name: "exclusions", nullable: true, members: exclusionsMembers},
	}
	pathReadResultMembers = []objectMember{
		{name: "path", required: true},
		{name: "reached", required: true},
		{name: "blocked"},
		{name: "unwalked"},
		{name: "observation", nullable: true, members: pathReadObservationMembers},
	}
	completePathRefreshMembers = []objectMember{
		{name: "plan_token", required: true},
		{name: "paths", required: true},
		{name: "results", required: true},
		{name: "require_full"},
		{name: "allow_new_registrations"},
		{name: "storage_empty"},
		{name: "unread_path"},
		{name: "handle"},
		{name: "patch_manifest_digest"},
	}
)

// UnmarshalJSON requires non-null plan_token, paths and results, and
// refuses a null require_full, allow_new_registrations, storage_empty,
// unread_path, handle or patch_manifest_digest. It rejects unknown members of the body, of each
// result and of its observation, and validates required subtree and
// exclusions fields.
func (request *CompletePathRefreshRequest) UnmarshalJSON(data []byte) error {
	if _, err := readObject(data, "", completePathRefreshMembers); err != nil {
		return err
	}

	var body struct {
		PlanToken             string            `json:"plan_token"`
		Paths                 []string          `json:"paths"`
		Results               []json.RawMessage `json:"results"`
		RequireFull           *bool             `json:"require_full"`
		AllowNewRegistrations *bool             `json:"allow_new_registrations"`
		StorageEmpty          *bool             `json:"storage_empty"`
		UnreadPath            *string           `json:"unread_path"`
		Handle                *DropOffHandle    `json:"handle"`
		PatchManifestDigest   *ManifestDigest   `json:"patch_manifest_digest"`
	}
	if err := decodeObject(data, &body, ""); err != nil {
		return err
	}

	results := make([]PathReadResult, len(body.Results))
	for index, raw := range body.Results {
		if err := decodePathReadResult(raw, fmt.Sprintf("results[%d]", index), &results[index]); err != nil {
			return err
		}
	}
	*request = CompletePathRefreshRequest{
		PlanToken:             body.PlanToken,
		Paths:                 body.Paths,
		Results:               results,
		RequireFull:           body.RequireFull,
		AllowNewRegistrations: body.AllowNewRegistrations,
		StorageEmpty:          body.StorageEmpty,
		UnreadPath:            body.UnreadPath,
		Handle:                body.Handle,
		PatchManifestDigest:   body.PatchManifestDigest,
	}
	return nil
}

// UnmarshalJSON requires non-null path and reached, refuses a null blocked
// or unwalked, and rejects unknown members. An observation may be null or
// left out; completePathRefresh checks it against reached.
func (result *PathReadResult) UnmarshalJSON(data []byte) error {
	return decodePathReadResult(data, "", result)
}

func decodePathReadResult(data []byte, at string, result *PathReadResult) error {
	members, err := readObject(data, at, pathReadResultMembers)
	if err != nil {
		return err
	}

	var body struct {
		Path        string          `json:"path"`
		Reached     bool            `json:"reached"`
		Blocked     *bool           `json:"blocked"`
		Unwalked    *bool           `json:"unwalked"`
		Observation json.RawMessage `json:"observation"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			if at != "" {
				return memberError("results", "has the wrong type")
			}
			if typeErr.Field != "" {
				return memberError(trimElementIndex(typeErr.Field), "has the wrong type")
			}
		}
		return err
	}

	var observation *PathReadObservation
	if raw, present := members["observation"]; present && !isJSONNull(raw) {
		observation = new(PathReadObservation)
		if err := decodePathReadObservation(raw, memberPath(at, "observation"), observation); err != nil {
			return err
		}
	}
	*result = PathReadResult{
		Path:        body.Path,
		Reached:     body.Reached,
		Blocked:     body.Blocked,
		Unwalked:    body.Unwalked,
		Observation: observation,
	}
	return nil
}

// UnmarshalJSON requires non-null kind and coverage, refuses a null
// unread_entries_only, rejects unknown members (including on entry, subtree,
// and exclusions), and checks required members of subtree and exclusions.
func (observation *PathReadObservation) UnmarshalJSON(data []byte) error {
	return decodePathReadObservation(data, "", observation)
}

func decodePathReadObservation(data []byte, at string, observation *PathReadObservation) error {
	members, err := readObject(data, at, pathReadObservationMembers)
	if err != nil {
		return err
	}
	for _, nested := range []struct {
		name     string
		declared []objectMember
	}{
		{"entry", entryFactsMembers},
		{"subtree", subtreeFactsMembers},
		{"exclusions", exclusionsMembers},
	} {
		if raw, present := members[nested.name]; present && !isJSONNull(raw) {
			if _, err := readObject(raw, memberPath(at, nested.name), nested.declared); err != nil {
				return err
			}
		}
	}

	type closed PathReadObservation
	return decodeObject(data, (*closed)(observation), at)
}
