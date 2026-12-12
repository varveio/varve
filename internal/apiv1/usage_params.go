// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// Parts is the list include asks for, read as queryPathsGet reads a list:
// each value one element as written, a comma included, and one empty value
// the empty list. Absent include is nil; it and the empty list ask for no
// part. getMachineUsage reads its include through these parameters too.
func (params GetUsageParams) Parts() []UsagePart {
	if params.Include == nil {
		return nil
	}

	return listOf[UsagePart](*params.Include)
}
