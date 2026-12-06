// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/varveio/varve/internal/wire"
)

// UnmarshalJSON rejects unknown request members.
func (request *PathPatch) UnmarshalJSON(data []byte) error {
	type closed PathPatch
	return decodeObjectRoot(data, (*closed)(request))
}

// UnmarshalJSON requires a non-null path and rejects unknown request members.
func (request *CreatePathRequest) UnmarshalJSON(data []byte) error {
	type closed CreatePathRequest
	body := struct {
		*closed
		Path      wire.Field[string] `json:"path"`
		Anonymous optionalMember     `json:"anonymous"`
		Refresh   optionalMember     `json:"refresh"`
	}{
		closed:    (*closed)(request),
		Anonymous: optionalMember{"anonymous", &request.Anonymous},
		Refresh:   optionalMember{"refresh", &request.Refresh},
	}
	if err := refuseNullRoot(data, "path"); err != nil {
		return err
	}
	if err := wire.UnmarshalClosed(data, &body); err != nil {
		return err
	}

	return assignRequired("path", body.Path, &request.Path)
}

// UnmarshalJSON rejects unknown request members.
func (request *PathQuery) UnmarshalJSON(data []byte) error {
	type closed PathQuery
	body := struct {
		*closed
		Filter     optionalMember `json:"filter"`
		Include    optionalMember `json:"include"`
		Sort       optionalMember `json:"sort"`
		Direction  optionalMember `json:"direction"`
		Limit      optionalMember `json:"limit"`
		Cursor     optionalMember `json:"cursor"`
		GroupBy    optionalMember `json:"group_by"`
		GroupSort  optionalMember `json:"group_sort"`
		GroupLimit optionalMember `json:"group_limit"`
		Unfiltered optionalMember `json:"group_unfiltered_keys"`
	}{
		closed:     (*closed)(request),
		Filter:     optionalMember{"filter", &request.Filter},
		Include:    optionalMember{"include", &request.Include},
		Sort:       optionalMember{"sort", &request.Sort},
		Direction:  optionalMember{"direction", &request.Direction},
		Limit:      optionalMember{"limit", &request.Limit},
		Cursor:     optionalMember{"cursor", &request.Cursor},
		GroupBy:    optionalMember{"group_by", &request.GroupBy},
		GroupSort:  optionalMember{"group_sort", &request.GroupSort},
		GroupLimit: optionalMember{"group_limit", &request.GroupLimit},
		Unfiltered: optionalMember{"group_unfiltered_keys", &request.GroupUnfilteredKeys},
	}
	return decodeObjectRoot(data, &body)
}

// UnmarshalJSON rejects unknown and null members.
func (request *PathFilter) UnmarshalJSON(data []byte) error {
	type closed PathFilter
	body := struct {
		*closed
		StorageIds        optionalMember `json:"storage_ids"`
		UnderPath         optionalMember `json:"under_path"`
		Machine           optionalMember `json:"machine"`
		Terms             optionalMember `json:"terms"`
		EffectiveTags     optionalMember `json:"effective_tags"`
		Tags              optionalMember `json:"tags"`
		MissingTags       optionalMember `json:"missing_tags"`
		ObservationStatus optionalMember `json:"observation_status"`
		RegisteredAt      optionalMember `json:"registered_at"`
		ObservedAt        optionalMember `json:"observed_at"`
		LastModifiedAt    optionalMember `json:"last_modified_at"`
		SizeBytes         optionalMember `json:"size_bytes"`
		IncludeVarve      optionalMember `json:"include_varve"`
		AllocatedBytes    optionalMember `json:"allocated_bytes"`
	}{
		closed:            (*closed)(request),
		StorageIds:        optionalMember{"storage_ids", &request.StorageIds},
		UnderPath:         optionalMember{"under_path", &request.UnderPath},
		Machine:           optionalMember{"machine", &request.Machine},
		Terms:             optionalMember{"terms", &request.Terms},
		EffectiveTags:     optionalMember{"effective_tags", &request.EffectiveTags},
		Tags:              optionalMember{"tags", &request.Tags},
		MissingTags:       optionalMember{"missing_tags", &request.MissingTags},
		ObservationStatus: optionalMember{"observation_status", &request.ObservationStatus},
		RegisteredAt:      optionalMember{"registered_at", &request.RegisteredAt},
		ObservedAt:        optionalMember{"observed_at", &request.ObservedAt},
		LastModifiedAt:    optionalMember{"last_modified_at", &request.LastModifiedAt},
		SizeBytes:         optionalMember{"size_bytes", &request.SizeBytes},
		IncludeVarve:      optionalMember{"include_varve", &request.IncludeVarve},
		AllocatedBytes:    optionalMember{"allocated_bytes", &request.AllocatedBytes},
	}
	return wire.UnmarshalClosed(data, &body)
}

// UnmarshalJSON rejects unknown and null members.
func (request *TimeRange) UnmarshalJSON(data []byte) error {
	type closed TimeRange
	body := struct {
		*closed
		Gte optionalMember `json:"gte"`
		Lt  optionalMember `json:"lt"`
	}{
		closed: (*closed)(request),
		Gte:    optionalMember{"gte", &request.Gte},
		Lt:     optionalMember{"lt", &request.Lt},
	}
	return wire.UnmarshalClosed(data, &body)
}

// UnmarshalJSON rejects unknown and null members.
func (request *SizeRange) UnmarshalJSON(data []byte) error {
	type closed SizeRange
	body := struct {
		*closed
		Gte optionalMember `json:"gte"`
		Lt  optionalMember `json:"lt"`
	}{
		closed: (*closed)(request),
		Gte:    optionalMember{"gte", &request.Gte},
		Lt:     optionalMember{"lt", &request.Lt},
	}
	return wire.UnmarshalClosed(data, &body)
}

// UnmarshalJSON accepts tag keys with non-null arrays of values.
func (request *TagFilter) UnmarshalJSON(data []byte) error {
	var members map[string]json.RawMessage
	if err := wire.UnmarshalClosed(data, &members); err != nil {
		return err
	}

	if members == nil {
		*request = nil
		return nil
	}
	if *request == nil {
		*request = make(TagFilter, len(members))
	}
	for key, raw := range members {
		var values []TagValue
		member := optionalMember{key, &values}
		if err := member.UnmarshalJSON(raw); err != nil {
			return err
		}
		(*request)[key] = values
	}
	return nil
}

// UnmarshalJSON requires a non-null id and rejects unknown request members.
func (request *MachineScope) UnmarshalJSON(data []byte) error {
	type closed MachineScope
	body := struct {
		*closed
		ID   wire.Field[MachineID] `json:"id"`
		Path optionalMember        `json:"path"`
	}{
		closed: (*closed)(request),
		Path:   optionalMember{"path", &request.Path},
	}
	if err := wire.UnmarshalClosed(data, &body); err != nil {
		return err
	}

	return assignRequired("id", body.ID, &request.ID)
}

func decodeObjectRoot(data []byte, target any) error {
	if isJSONNull(data) {
		return notAnObject("")
	}

	return wire.UnmarshalClosed(data, target)
}

// refuseNullRoot refuses a body of null for a request that requires the
// member name. The body is at fault, so the refusal names no member.
func refuseNullRoot(data []byte, name string) error {
	if isJSONNull(data) {
		return fmt.Errorf("missing required member %q", name)
	}
	return nil
}

func assignRequired[T any](name string, field wire.Field[T], target *T) error {
	if !field.Set {
		return &MissingMemberError{Name: name, Field: name}
	}
	if field.Null {
		return fmt.Errorf("required member %q is null", name)
	}
	*target = field.Value
	return nil
}

// optionalMember decodes a present, non-null member into its request field.
// A refusal of a member nested in it names that member by its path.
type optionalMember struct {
	name   string
	target any
}

func (member optionalMember) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		return &NullMemberError{Field: member.name}
	}

	err := wire.UnmarshalClosed(data, member.target)
	var null *NullMemberError
	if errors.As(err, &null) {
		return &NullMemberError{Field: member.name + "." + null.Field}
	}
	var unknown *wire.UnknownMemberError
	if errors.As(err, &unknown) {
		return &wire.UnknownMemberError{Name: unknown.Name, Field: member.name + "." + unknown.Field}
	}
	var missing *MissingMemberError
	if errors.As(err, &missing) {
		return &MissingMemberError{Name: missing.Name, Field: member.name + "." + missing.Field}
	}
	var wrongType *json.UnmarshalTypeError
	if errors.As(err, &wrongType) {
		targetType := reflect.TypeOf(member.target)
		for targetType.Kind() == reflect.Pointer {
			targetType = targetType.Elem()
		}

		// Type errors within collections name the declared member.
		// Within structs, keep the path to the nested member.
		switch kind := targetType.Kind(); {
		case wrongType.Field == "", kind == reflect.Array, kind == reflect.Map, kind == reflect.Slice:
			wrongType.Field = member.name
		default:
			wrongType.Field = memberPath(member.name, wrongType.Field)
		}
	}

	return err
}

// MissingMemberError refuses a request object that lacks a required member.
type MissingMemberError struct {
	// Name is the missing member's name.
	Name string
	// Field is the member's path, its name for a member of the body.
	Field string
}

func (err *MissingMemberError) Error() string {
	return fmt.Sprintf("missing required member %q", err.Name)
}

// NullMemberError refuses null for a request member that does not take it.
type NullMemberError struct {
	// Field is the member's path, its name for a member of the body.
	Field string
}

func (err *NullMemberError) Error() string {
	return fmt.Sprintf("member %q is null", err.Field)
}
