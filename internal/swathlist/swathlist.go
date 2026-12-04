// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package swathlist runs the swath lister built into this executable for
// the inventories the open server takes. It describes the listing of a
// Filesystem or of a Bucket as varve lists it live (Listing), names an
// inventory's files (InventoryFiles), takes its owner and supervisor locks
// (Ownership), starts each attempt in a child that inherits the owner lock
// and reports how its listing ended as typed lines (Workspace.StartInventory,
// RunChild), and reads what swath leaves behind: progress, reports, the run
// folder's state and the committed manifest. The owner lock proves whether
// any varve process can still write that inventory's folder.
package swathlist

import "strings"

// ignoreEndpointEnvironment is the environment entry the child runs with,
// and a resume of its run needs, so that swath takes an S3 endpoint only
// from its options.
const ignoreEndpointEnvironment = "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS=true"

// childEnvironment returns the listing child's environment. It preserves
// cloud credentials, removes VARVE_TOKEN, VARVE_TOKEN_FILE and SWATH_
// variables, and adds ignoreEndpointEnvironment. swath's variables are its
// diagnostics, and two of them (SWATH_CPUPROFILE, SWATH_MEMPROFILE) name a
// file swath truncates and writes, which could be the record database while
// varve has it closed; a caller who wants them runs varve swath directly.
func childEnvironment(environment []string) []string {
	child := make([]string, 0, len(environment)+1)
	for _, variable := range environment {
		name, _, _ := strings.Cut(variable, "=")
		if strings.HasPrefix(name, "SWATH_") || name == "VARVE_TOKEN" || name == "VARVE_TOKEN_FILE" {
			continue
		}
		child = append(child, variable)
	}

	return append(child, ignoreEndpointEnvironment)
}
