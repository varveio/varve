// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package teststorage

// NoInventoryResult is the assignments of an UPDATE of inventories that take
// a completed inventory's result away, for a test that gives the row another
// status: the record refuses a result on an inventory that is not completed.
const NoInventoryResult = `
	artifact_state = NULL,
	coverage = NULL,
	unread_entries_only = NULL,
	object_count = NULL,
	total_bytes = NULL,
	allocated_bytes = NULL,
	unsized_files = 0,
	unmeasured_entries = 0,
	observed_through = NULL,
	manifest_sha256 = NULL,
	hierarchical_namespace = NULL,
	volume_id_kind = NULL,
	volume_id_value = NULL,
	published_at = NULL,
	filesystem_total_bytes = NULL,
	filesystem_free_bytes = NULL,
	filesystem_available_bytes = NULL,
	filesystem_measured_at = NULL,
	use_error = NULL,
	use_error_details = NULL`
