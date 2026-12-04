// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// UnmarshalJSON rejects unknown request members.
func (request *MachinePatch) UnmarshalJSON(data []byte) error {
	type closed MachinePatch
	return decodeObjectRoot(data, (*closed)(request))
}
