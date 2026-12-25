// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"bytes"
	"errors"

	"github.com/varveio/varve/internal/wire"
)

// UnmarshalJSON refuses a body of null, a null member, and unknown request
// members. An omitted body never reaches it.
func (request *CreateInventoryRequest) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("the body is null, not an object")
	}

	type closed CreateInventoryRequest
	body := struct {
		*closed
		Anonymous optionalMember `json:"anonymous"`
	}{
		closed:    (*closed)(request),
		Anonymous: optionalMember{"anonymous", &request.Anonymous},
	}

	return wire.UnmarshalClosed(data, &body)
}

// UnmarshalJSON refuses a body of null, a null member but
// register_min_objects, which null turns off, and unknown request members.
// An omitted body never reaches it.
func (request *AnalyzeInventoryRequest) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("the body is null, not an object")
	}

	type closed AnalyzeInventoryRequest
	body := struct {
		*closed
		RegisterParents optionalMember `json:"register_parents"`
		RegisterLimit   optionalMember `json:"register_limit"`
	}{
		closed:          (*closed)(request),
		RegisterParents: optionalMember{"register_parents", &request.RegisterParents},
		RegisterLimit:   optionalMember{"register_limit", &request.RegisterLimit},
	}

	return wire.UnmarshalClosed(data, &body)
}
