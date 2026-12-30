// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// ruleRows are what the statements of schemaRules are written beside:
// storageRows, inventoryRows and registered paths of the Filesystem 1 and of
// the Bucket 3.
var ruleRows = slices.Concat(storageRows, inventoryRows, []string{
	"UPDATE cloud_accounts SET provider_account_id = '1234'",
	insertRow("cloud_accounts", newAccount, "cloud_account_pk = 2", "cloud_account_id = X'000000000000000000000009'", "slug = 'other'", "provider_account_id = '5678'"),
	insertRow("inventories", newImported, "inventory_pk = 9", "storage_pk = 2", "location = '/copy'", "published_at = NULL"),
	insertRow("inventories", newImported, "inventory_pk = 10", "storage_pk = 2", "ownership = 'received'", "location = none", "commit_key = "+blob32("0a"), "manifest_sha256 = "+blob32("0a")),
	"INSERT INTO paths (path_pk, storage_pk, path, registration_method, registered_at, updated_at) VALUES (1, 1, '', 'manual', 0, 0), (2, 3, '', 'manual', 0, 0), (3, 1, 'runs', 'manual', 0, 0), (4, 3, 'auto/', 'parent', 0, 0)",
	"INSERT INTO path_attributes (path_pk, key, kind, value) VALUES (3, 'owner', 's', 'ana'), (3, 'labels', 'm', 'gold'), (3, 'labels', 'm', 'silver')",
})

// Rows that the schema takes, each column as "column = value".
var (
	newMachine   = []string{"machine_id = randomblob(12)", "slug = 'new'", "created_at = 0", "updated_at = 0"}
	newAccount   = []string{"cloud_account_id = randomblob(12)", "slug = 'new'", "name = 'new'", "provider = 'aws'", "created_at = 0", "updated_at = 0"}
	newDisk      = []string{"kind = 'machine_filesystem'", "filesystem_uri = 'file:///new'", "machine_pk = 1", "marker_required = 0", "storage_id = randomblob(12)", "created_at = 0", "updated_at = 0"}
	newRemote    = []string{"kind = 'remote_filesystem'", "filesystem_uri = 'hdfs://nn/new'", "slug = 'new'", "protocol = 'hdfs'", "options = '{}'", "reader = 'client'", "storage_id = randomblob(12)", "created_at = 0", "updated_at = 0"}
	newBucket    = []string{"kind = 'bucket'", "slug = 'new'", "protocol = 's3'", "options = '{}'", "reader = 'server'", "bucket_namespace = 'aws'", "bucket_name = 'new'", "anonymous = 0", "storage_id = randomblob(12)", "created_at = 0", "updated_at = 0"}
	newListed    = []string{"inventory_id = randomblob(12)", "storage_pk = 3", "ownership = 'managed'", "origin = 'server'", "attempt = 1", "auth_mode = 'signed'", "created_at = 0", "status = 'pending'"}
	newImported  = []string{"inventory_id = randomblob(12)", "storage_pk = 3", "ownership = 'external'", "origin = 'imported'", "location = '/new'", "created_at = 0", "status = 'completed'", "finished_at = 2", "coverage = 'full'", "file_count = 4", "observed_from = 1", "observed_at = 2", "published_at = 2", "manifest_sha256 = " + blob32("ff")}
	newPath      = []string{"storage_pk = 1", "path = 'new'", "registered_at = 0", "updated_at = 0"}
	newAttribute = []string{"path_pk = 3", "key = 'new'", "kind = 's'", "value = 'new'"}
	newClass     = []string{"path_pk = 3", "storage_class = ''", "file_count = 2", "size_bytes = 10", "unsized_files = 0", "billable_bytes = 10", "files_at_minimum = 0", "class_minimum_bytes = 0"}
	newProfile   = []string{"path_pk = 3", "profile_version = 1", "producer = 'varve'", "profile = X'007b7d'"}
	newRules     = []string{"path_pk = 3", "rules_format = 1", "rules = X'007b7d'"}
)

// zeroInstant is the first microsecond of year 1, which the code reads as no
// time.
const zeroInstant = "-62135596800000000"

// withNUL is before NUL after, as text.
const withNUL = "CAST(X'6265666F7265006166746572' AS TEXT)"

func blob32(pair string) string { return "X'" + strings.Repeat(pair, 32) + "'" }

// insertRow inserts row with columns set or replaced, or left out where the
// value is none.
func insertRow(table string, row []string, columns ...string) string {
	var names, values []string
	for _, column := range slices.Concat(row, columns) {
		name, value, _ := strings.Cut(column, " = ")
		at := slices.Index(names, name)
		switch {
		case at >= 0 && value == "none":
			names, values = slices.Delete(names, at, at+1), slices.Delete(values, at, at+1)
		case at >= 0:
			values[at] = value
		default:
			names, values = append(names, name), append(values, value)
		}
	}
	return "INSERT INTO " + table + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(values, ", ") + ")"
}

// observe gives the path with this key a live, whole observation of kind,
// with columns set or replaced.
func observe(path, kind string, columns ...string) string {
	set := map[string]string{"observed_kind": "'" + kind + "'", "observation_coverage": "'full'", "observation_source": "'live'", "observed_at": "1", "current_through_at": "1"}
	for _, column := range columns {
		name, value, _ := strings.Cut(column, " = ")
		set[name] = value
	}
	var pairs []string
	for _, name := range slices.Sorted(maps.Keys(set)) {
		pairs = append(pairs, name+" = "+set[name])
	}
	return "UPDATE paths SET " + strings.Join(pairs, ", ") + " WHERE path_pk = " + path
}

// fromInventory are the columns of an observation read from a listing.
var fromInventory = []string{"observation_source = 'inventory'", "observation_version_stamp_sha256 = " + blob32("aa")}

// schemaRules has, for each named CHECK of the baseline, a statement that
// breaks it and no rule that SQLite reaches before it. A CHECK without one
// here either is not tested or can never refuse anything.
var schemaRules = map[string]string{
	"machines_id_len":        insertRow("machines", newMachine, "machine_id = X'00'"),
	"machines_slug":          insertRow("machines", newMachine, "slug = "+withNUL),
	"machines_description":   "UPDATE machines SET description = 'a' || char(27)",
	"machines_tags_object":   "UPDATE machines SET tags = '[]'",
	"machines_created_at":    "UPDATE machines SET created_at = " + zeroInstant,
	"machines_updated_at":    "UPDATE machines SET updated_at = " + zeroInstant,
	"record_machine_one_row": "UPDATE record_machine SET singleton = 2",

	"cloud_accounts_id_len":                       insertRow("cloud_accounts", newAccount, "cloud_account_id = X'00'"),
	"cloud_accounts_slug_nonempty":                insertRow("cloud_accounts", newAccount, "slug = ''"),
	"cloud_accounts_name_nonempty":                "UPDATE cloud_accounts SET name = ''",
	"cloud_accounts_provider_nonempty":            insertRow("cloud_accounts", newAccount, "provider = ''"),
	"cloud_accounts_provider_account_id_nonempty": insertRow("cloud_accounts", newAccount, "provider_account_id = ''"),
	"cloud_accounts_description":                  "UPDATE cloud_accounts SET description = printf('%.4097c', 'x')",
	"cloud_accounts_tags_object":                  `UPDATE cloud_accounts SET tags = '{"team":null}'`,
	"cloud_accounts_settings_object":              `UPDATE cloud_accounts SET account_settings = '{"aws_profile":"a","aws_profile":"b"}'`,
	"cloud_accounts_created_at":                   "UPDATE cloud_accounts SET created_at = " + zeroInstant,
	"cloud_accounts_updated_at":                   "UPDATE cloud_accounts SET updated_at = " + zeroInstant,
	"cloud_accounts_texts_no_nul":                 "UPDATE cloud_accounts SET name = " + withNUL,

	"storages_id_len":                      insertRow("storages", newBucket, "storage_id = X'00'"),
	"storages_slug_nonempty":               insertRow("storages", newDisk, "slug = ''"),
	"storages_kind":                        insertRow("storages", newBucket, "kind = 'tape'"),
	"storages_created_at":                  "UPDATE storages SET created_at = " + zeroInstant,
	"storages_updated_at":                  "UPDATE storages SET updated_at = " + zeroInstant,
	"storages_live_listing_bool":           "UPDATE storages SET live_listing = 2",
	"storages_retention":                   "UPDATE storages SET inventory_retention = 'three'",
	"storages_generation_nonneg":           "UPDATE storages SET registration_generation = -1",
	"storages_attributes_object":           `UPDATE storages SET attributes = '{"a":1,"a":2}'`,
	"storages_marker_bool":                 insertRow("storages", newDisk, "marker_required = 2"),
	"storages_boot_group_shape":            insertRow("storages", newDisk, "boot_volume_group = '{}'"),
	"storages_options_object":              insertRow("storages", newBucket, "options = '[]'"),
	"storages_reader":                      insertRow("storages", newBucket, "reader = 'nobody'"),
	"storages_anonymous_bool":              insertRow("storages", newBucket, "anonymous = 2"),
	"storages_pricing_object":              insertRow("storages", newBucket, "pricing_settings = '[]'"),
	"storages_slug_required":               insertRow("storages", newBucket, "slug = none"),
	"storages_fs_uri_iff_filesystem":       insertRow("storages", newBucket, "filesystem_uri = 'hdfs://nn/new'"),
	"storages_machine_iff_machine_fs":      insertRow("storages", newBucket, "machine_pk = 1"),
	"storages_marker_iff_machine_fs":       insertRow("storages", newRemote, "marker_required = 1"),
	"storages_machine_only_columns":        insertRow("storages", newRemote, "display_mount_uri = 'file:///new'"),
	"storages_volume_id_pair":              insertRow("storages", newDisk, "registered_volume_id_kind = 'uuid'"),
	"storages_protocol_iff_not_machine_fs": insertRow("storages", newDisk, "protocol = 'hdfs'"),
	"storages_options_iff_protocol":        insertRow("storages", newBucket, "options = none"),
	"storages_reader_rule":                 insertRow("storages", newBucket, "reader = none"),
	"storages_external_rule":               insertRow("storages", newRemote, "protocol = 'external'", "reader = none", `options = '{"a":"b"}'`),
	"storages_bucket_identity_iff_bucket":  insertRow("storages", newBucket, "bucket_name = none"),
	"storages_anonymous_iff_bucket":        insertRow("storages", newBucket, "anonymous = none"),
	"storages_bucket_only_columns":         insertRow("storages", newRemote, "pricing_settings = '{}'"),
	"storages_anonymous_has_no_account":    insertRow("storages", newBucket, "anonymous = 1", "cloud_account_pk = 1"),
	"storages_texts_no_nul":                insertRow("storages", newBucket, "bucket_name = "+withNUL),
	"storages_texts_nonempty":              insertRow("storages", newBucket, "bucket_name = ''"),
	"storages_uri_scheme":                  insertRow("storages", newDisk, "filesystem_uri = 'FILE:///new'"),
	"storages_file_uri_iff_machine_fs":     insertRow("storages", newDisk, "filesystem_uri = 'hdfs://nn/new'"),
	"storages_file_uri_canonical":          insertRow("storages", newDisk, "filesystem_uri = 'file:////'"),
	"storages_display_uri_differs":         insertRow("storages", newDisk, "display_mount_uri = 'file:///new'"),
	"storages_endpoint_is_namespace":       insertRow("storages", newBucket, `options = '{"endpoint_url":"https://store.example"}'`),

	"inventories_inventory_id":                 insertRow("inventories", newListed, "inventory_id = X'00'"),
	"inventories_interruption_reason":          "UPDATE inventories SET interruption_reason = 'bored' WHERE inventory_pk = 5",
	"inventories_status":                       insertRow("inventories", newListed, "status = 'lost'"),
	"inventories_stage":                        "UPDATE inventories SET stage = 'starting' WHERE inventory_pk = 4",
	"inventories_auth_mode":                    insertRow("inventories", newListed, "auth_mode = 'guest'"),
	"inventories_attempt":                      insertRow("inventories", newListed, "attempt = 0"),
	"inventories_created_at":                   "UPDATE inventories SET created_at = " + zeroInstant,
	"inventories_ownership":                    insertRow("inventories", newListed, "ownership = 'lent'"),
	"inventories_storage_match":                insertRow("inventories", newImported, "storage_match = 'guess'"),
	"inventories_attempt_started_at":           "UPDATE inventories SET attempt_started_at = " + zeroInstant + " WHERE inventory_pk = 4",
	"inventories_finished_at":                  "UPDATE inventories SET finished_at = " + zeroInstant + " WHERE inventory_pk = 5",
	"inventories_cancel_requested_at":          "UPDATE inventories SET cancel_requested_at = " + zeroInstant + " WHERE inventory_pk = 7",
	"inventories_listing_error":                "UPDATE inventories SET listing_error = '{}' WHERE inventory_pk = 6",
	"inventories_coverage":                     "UPDATE inventories SET coverage = 'half' WHERE inventory_pk = 2",
	"inventories_file_count":                   "UPDATE inventories SET file_count = -1 WHERE inventory_pk = 2",
	"inventories_size_bytes":                   "UPDATE inventories SET size_bytes = -1 WHERE inventory_pk = 2",
	"inventories_allocated_bytes":              "UPDATE inventories SET allocated_bytes = -1 WHERE inventory_pk = 2",
	"inventories_unsized_files":                "UPDATE inventories SET file_count = 1, unsized_files = 2 WHERE inventory_pk = 2",
	"inventories_unmeasured_entries":           "UPDATE inventories SET unmeasured_entries = -1 WHERE inventory_pk = 2",
	"inventories_observed_from":                "UPDATE inventories SET observed_from = " + zeroInstant + " WHERE inventory_pk = 2",
	"inventories_observed_at":                  "UPDATE inventories SET observed_at = " + zeroInstant + " WHERE inventory_pk = 2",
	"inventories_unread_entries_only":          "UPDATE inventories SET unread_entries_only = 1 WHERE inventory_pk = 2",
	"inventories_manifest_sha256":              "UPDATE inventories SET manifest_sha256 = X'00' WHERE inventory_pk = 2",
	"inventories_volume_id_pair":               "UPDATE inventories SET volume_id_kind = 'uuid' WHERE inventory_pk = 2",
	"inventories_use_error_details":            "UPDATE inventories SET use_error = 'INVENTORY_NOT_USABLE', use_error_details = '[]' WHERE inventory_pk = 2",
	"inventories_origin":                       insertRow("inventories", newListed, "origin = 'found'"),
	"inventories_commit_key":                   insertRow("inventories", newImported, "commit_key = X'00'"),
	"inventories_committed_manifest_sha256":    insertRow("inventories", newImported, "committed_manifest_sha256 = X'00'"),
	"inventories_imported_from":                insertRow("inventories", newListed, "imported_from = '/old'"),
	"inventories_report_format":                insertRow("inventories", newImported, "report_format = 's3_inventory'"),
	"inventories_report_request_key":           insertRow("inventories", newListed, "report_request_key = "+blob32("aa")),
	"inventories_hierarchical_namespace":       insertRow("inventories", newImported, "hierarchical_namespace = 2"),
	"inventories_published_at":                 insertRow("inventories", newImported, "published_at = "+zeroInstant),
	"inventories_filesystem_total_bytes":       "UPDATE inventories SET filesystem_total_bytes = 0 WHERE inventory_pk = 2",
	"inventories_filesystem_free_bytes":        "UPDATE inventories SET filesystem_free_bytes = -1 WHERE inventory_pk = 2",
	"inventories_filesystem_available_bytes":   "UPDATE inventories SET filesystem_available_bytes = -1 WHERE inventory_pk = 2",
	"inventories_filesystem_measured_at":       "UPDATE inventories SET filesystem_measured_at = " + zeroInstant + " WHERE inventory_pk = 2",
	"inventories_texts_no_nul":                 insertRow("inventories", newListed, "scope_prefix = "+withNUL),
	"inventories_origin_ownership":             insertRow("inventories", newImported, "origin = 'client'"),
	"inventories_completed_has_result":         "UPDATE inventories SET observed_at = NULL WHERE inventory_pk = 2",
	"inventories_result_when_completed":        "UPDATE inventories SET file_count = 1 WHERE inventory_pk = 4",
	"inventories_use_error_details_need_error": "UPDATE inventories SET use_error_details = '{}' WHERE inventory_pk = 2",
	"inventories_interruption":                 "UPDATE inventories SET interruption_reason = 'network' WHERE inventory_pk = 2",
	"inventories_failure":                      "UPDATE inventories SET listing_error = NULL WHERE inventory_pk = 6",
	"inventories_finished":                     "UPDATE inventories SET finished_at = 2 WHERE inventory_pk = 4",
	"inventories_attempt_started":              "UPDATE inventories SET attempt_started_at = NULL WHERE inventory_pk = 4",
	"inventories_cancel_requested":             "UPDATE inventories SET cancel_requested_at = 1 WHERE inventory_pk = 4",
	"inventories_filesystem_space":             "UPDATE inventories SET filesystem_total_bytes = 1 WHERE inventory_pk = 2",
	"inventories_imported_or_attempted":        "UPDATE inventories SET attempt = NULL, auth_mode = NULL WHERE inventory_pk = 2",
	"inventories_kept_elsewhere":               insertRow("inventories", newImported, "location = none"),
	"inventories_snapshot_external":            "UPDATE inventories SET snapshot = X'01' WHERE inventory_pk = 2",

	"inventory_selections_manifest_sha256":            "UPDATE inventory_selections SET manifest_sha256 = X'00'",
	"inventory_selections_put_in_use_at":              "UPDATE inventory_selections SET put_in_use_at = " + zeroInstant,
	"inventory_selections_figures_manifest_sha256":    "UPDATE inventory_selections SET figures_manifest_sha256 = X'00'",
	"inventory_selections_figures_stamp":              "UPDATE inventory_selections SET figures_registration_generation = 1",
	"inventory_selections_profiles_manifest_sha256":   "UPDATE inventory_selections SET profiles_manifest_sha256 = X'00'",
	"inventory_selections_observation_lineage_sha256": "UPDATE inventory_selections SET observation_lineage_sha256 = X'00'",

	"paths_path":                             insertRow("paths", newPath, "path = "+withNUL),
	"paths_description":                      "UPDATE paths SET description = ''",
	"paths_registration_method":              "UPDATE paths SET registration_method = 'guess'",
	"paths_registered_at":                    "UPDATE paths SET registered_at = " + zeroInstant,
	"paths_updated_at":                       "UPDATE paths SET updated_at = " + zeroInstant,
	"paths_refresh_generation":               "UPDATE paths SET refresh_generation = -1",
	"paths_varve_home":                       "UPDATE paths SET varve_home = 2",
	"paths_own_file_count":                   "UPDATE paths SET own_file_count = -1",
	"paths_own_size_bytes":                   "UPDATE paths SET own_size_bytes = -1",
	"paths_own_unsized_files":                "UPDATE paths SET own_unsized_files = -1",
	"paths_own_last_modified_at":             "UPDATE paths SET own_last_modified_at = " + zeroInstant,
	"paths_own_newest_files":                 "UPDATE paths SET own_newest_files = -1",
	"paths_observed_kind":                    observe("3", "tape"),
	"paths_observation_coverage":             observe("3", "other", "observation_coverage = 'half'"),
	"paths_entry_size_bytes":                 observe("3", "file", "entry_size_bytes = -1"),
	"paths_entry_allocated_bytes":            observe("3", "file", "entry_size_bytes = 1", "entry_allocated_bytes = -1"),
	"paths_entry_last_modified_at":           observe("3", "file", "entry_size_bytes = 1", "entry_last_modified_at = "+zeroInstant),
	"paths_subtree_file_count":               observe("3", "directory", "subtree_file_count = -1", "subtree_size_bytes = 1"),
	"paths_subtree_size_bytes":               observe("3", "directory", "subtree_file_count = 1", "subtree_size_bytes = -1"),
	"paths_subtree_allocated_bytes":          observe("3", "directory", "subtree_file_count = 1", "subtree_size_bytes = 1", "subtree_allocated_bytes = -1"),
	"paths_subtree_last_modified_at":         observe("3", "directory", "subtree_file_count = 1", "subtree_size_bytes = 1", "subtree_last_modified_at = "+zeroInstant),
	"paths_observed_from":                    observe("3", "other", "observed_from = "+zeroInstant),
	"paths_observed_at":                      observe("3", "other", "observed_at = "+zeroInstant),
	"paths_current_through_at":               observe("3", "other", "current_through_at = "+zeroInstant),
	"paths_observation_source":               observe("3", "other", "observation_source = 'rumor'"),
	"paths_observation_inventory_id":         observe("3", "other", "observation_inventory_id = X'00'", "observation_version_stamp_sha256 = "+blob32("aa")),
	"paths_observation_version_stamp_sha256": observe("3", "other", "observation_source = 'inventory'", "observation_version_stamp_sha256 = X'00'"),
	"paths_observation_details":              observe("3", "other", "observation_details = '[]'"),
	"paths_own_figures_whole":                "UPDATE paths SET own_file_count = 1",
	"paths_observation_whole":                "UPDATE paths SET observed_at = 1",
	"paths_observation_lineage":              observe("3", "other", "observation_source = 'inventory'"),
	"paths_entry_size_kind":                  observe("3", "other", "entry_size_bytes = 1"),
	"paths_entry_allocated_kind":             observe("3", "other", "entry_allocated_bytes = 1"),
	"paths_subtree_allocated_kind":           observe("4", "prefix", "subtree_file_count = 1", "subtree_size_bytes = 1", "subtree_allocated_bytes = 1"),
	"paths_live_file_size":                   observe("3", "file", "entry_allocated_bytes = 1"),
	"paths_live_directory_size":              observe("3", "directory", "subtree_file_count = 1", "subtree_allocated_bytes = 1"),
	"paths_entry_modified_needs_size":        observe("3", "other", "entry_last_modified_at = 1"),
	"paths_subtree_kind":                     observe("3", "file", "entry_size_bytes = 1", "subtree_file_count = 1"),
	"paths_subtree_whole":                    observe("4", "prefix", append([]string{"subtree_file_count = 1"}, fromInventory...)...),
	"paths_observation_details_members":      observe("3", "other", `observation_details = '{"io_error_count":-1}'`),
	"paths_observation_details_fit":          observe("3", "other", `observation_details = '{"unread_entries_only_count":1}'`),
	"paths_absent_is_full":                   observe("3", "absent", "observation_coverage = 'truncated'"),
	"paths_entry_measured":                   observe("4", "object"),
	"paths_folder_counted":                   observe("4", "prefix"),
	"paths_object_and_prefix_measured":       observe("4", "object_and_prefix", "entry_size_bytes = 1"),

	"path_tags_key":                        "INSERT INTO path_tags (path_pk, key, value) VALUES (3, '', 'v')",
	"path_tags_value":                      "INSERT INTO path_tags (path_pk, key, value) VALUES (3, 'k', 'a' || char(13))",
	"path_attributes_key":                  insertRow("path_attributes", newAttribute, "key = ''"),
	"path_attributes_kind":                 insertRow("path_attributes", newAttribute, "kind = 'x'"),
	"path_attributes_value":                insertRow("path_attributes", newAttribute, "value = "+withNUL),
	"path_attributes_numeric_value_finite": insertRow("path_attributes", newAttribute, "kind = 'n'", "value = '9e999'", "numeric_value = 9e999"),
	"path_attributes_numeric_value_kind":   insertRow("path_attributes", newAttribute, "numeric_value = 1"),
	"path_attributes_number":               insertRow("path_attributes", newAttribute, "kind = 'n'", "value = '7'", "numeric_value = 8"),
	"path_attributes_boolean":              insertRow("path_attributes", newAttribute, "kind = 'b'", "value = 'yes'"),
	"path_attributes_member":               insertRow("path_attributes", newAttribute, "kind = 'm'", "value = ''"),

	"path_storage_class_totals_storage_class":       insertRow("path_storage_class_totals", newClass, "storage_class = printf('%.257c', 'x')"),
	"path_storage_class_totals_file_count":          insertRow("path_storage_class_totals", newClass, "file_count = 0"),
	"path_storage_class_totals_size_bytes":          insertRow("path_storage_class_totals", newClass, "size_bytes = -1"),
	"path_storage_class_totals_unsized_files":       insertRow("path_storage_class_totals", newClass, "unsized_files = 3"),
	"path_storage_class_totals_billable_bytes":      insertRow("path_storage_class_totals", newClass, "billable_bytes = 9"),
	"path_storage_class_totals_files_at_minimum":    insertRow("path_storage_class_totals", newClass, "files_at_minimum = 3"),
	"path_storage_class_totals_class_minimum_bytes": insertRow("path_storage_class_totals", newClass, "class_minimum_bytes = -1"),
	"path_profiles_profile_version":                 insertRow("path_profiles", newProfile, "profile_version = 0"),
	"path_profiles_producer":                        insertRow("path_profiles", newProfile, "producer = "+withNUL),
	"path_profiles_profile":                         insertRow("path_profiles", newProfile, "profile = X'027b7d'"),
	"path_profiles_patterns":                        insertRow("path_profiles", newProfile, "patterns = X'00'"),
	"path_pattern_rules_rules_format":               insertRow("path_pattern_rules", newRules, "rules_format = 0"),
	"path_pattern_rules_rules":                      insertRow("path_pattern_rules", newRules, "rules = X'00'"),
}

// replacing is an INSERT OR REPLACE of statement.
func replacing(statement string) string {
	return strings.Replace(statement, "INSERT", "INSERT OR REPLACE", 1)
}

// refusingTriggers has, for each trigger of the baseline that refuses a
// write, statements that it alone refuses: without it each is written, or
// refused by another rule.
var refusingTriggers = map[string][]string{
	"machines_never_replaced_insert": {
		replacing(insertRow("machines", newMachine, "slug = 'rig'")),
		replacing(insertRow("machines", newMachine, "machine_pk = 2")),
		replacing(insertRow("machines", newMachine, "machine_id = X'000000000000000000000102'")),
	},
	"machines_never_replaced_update": {"UPDATE OR REPLACE machines SET slug = 'rig' WHERE machine_pk = 1"},
	"cloud_accounts_never_replaced_insert": {
		replacing(insertRow("cloud_accounts", newAccount, "slug = 'lab'")),
		replacing(insertRow("cloud_accounts", newAccount, "cloud_account_pk = 1")),
		replacing(insertRow("cloud_accounts", newAccount, "cloud_account_id = zeroblob(12)")),
		replacing(insertRow("cloud_accounts", newAccount, "provider_account_id = '1234'")),
	},
	"cloud_accounts_never_replaced_update": {
		"UPDATE OR REPLACE cloud_accounts SET slug = 'other' WHERE cloud_account_pk = 1",
		"UPDATE OR REPLACE cloud_accounts SET provider_account_id = '5678' WHERE cloud_account_pk = 1",
		"UPDATE OR REPLACE cloud_accounts SET cloud_account_pk = 2 WHERE cloud_account_pk = 1",
		"UPDATE OR REPLACE cloud_accounts SET cloud_account_id = X'000000000000000000000009' WHERE cloud_account_pk = 1",
	},
	"storages_identity_fixed": {
		"UPDATE storages SET storage_id = randomblob(12) WHERE storage_pk = 1",
		"UPDATE storages SET bucket_name = 'moved' WHERE storage_pk = 3",
		"UPDATE storages SET filesystem_uri = 'hdfs://nn/moved' WHERE storage_pk = 2",
		"UPDATE storages SET slug = NULL WHERE storage_pk = 1",
		"UPDATE storages SET marker_required = 0 WHERE storage_pk = 1",
	},
	"storages_never_replaced_insert": {
		replacing(insertRow("storages", newDisk, "storage_pk = 1")),
		replacing(insertRow("storages", newDisk, "slug = 'work'")),
		replacing(insertRow("storages", newDisk, "filesystem_uri = 'file:///work'")),
		replacing(insertRow("storages", newRemote, "filesystem_uri = 'hdfs://nn/lake'")),
		replacing(insertRow("storages", newBucket, "bucket_name = 'logs'")),
		insertRow("storages", newDisk, "filesystem_uri = 'file:///'") + "; " +
			replacing(insertRow("storages", newDisk, `boot_volume_group = '{"root":"/","firmlinks":[]}'`)),
	},
	"storages_never_replaced_update": {
		"UPDATE OR REPLACE storages SET slug = 'lake' WHERE storage_pk = 1",
		insertRow("storages", newDisk, "storage_pk = 9") + "; UPDATE OR REPLACE storages SET filesystem_uri = 'file:///work' WHERE storage_pk = 9",
		insertRow("storages", newDisk, "filesystem_uri = 'file:///'") + "; " +
			`UPDATE OR REPLACE storages SET boot_volume_group = '{"root":"/","firmlinks":[]}' WHERE storage_pk = 1`,
	},
	"record_machine_never_replaced": {"INSERT OR REPLACE INTO record_machine (singleton, machine_pk) VALUES (1, 2)"},
	"record_machine_fixed":          {"UPDATE record_machine SET machine_pk = 2"},
	"record_machine_kept":           {"DELETE FROM record_machine"},
	"machines_shared_names_insert": {
		insertRow("machines", newMachine, "slug = 'lake'"),
		"INSERT INTO machines (machine_id, slug, created_at, updated_at) SELECT storage_id, 'new', 0, 0 FROM storages WHERE storage_pk = 1",
	},
	"machines_shared_names_update": {
		"UPDATE machines SET slug = 'lake' WHERE machine_pk = 1",
		"UPDATE machines SET machine_id = randomblob(12) WHERE machine_pk = 1",
	},
	"storages_shared_names_insert": {
		insertRow("storages", newBucket, "slug = 'rig'"),
		insertRow("storages", newBucket, "storage_id = X'000000000000000000000102'"),
	},
	"storages_shared_names_update": {"UPDATE storages SET slug = 'rig' WHERE storage_pk = 1"},
	"inventories_identity_fixed": {
		"UPDATE inventories SET inventory_pk = 99 WHERE inventory_pk = 2",
		"UPDATE inventories SET inventory_id = randomblob(12) WHERE inventory_pk = 2",
		"UPDATE inventories SET storage_pk = 3 WHERE inventory_pk = 1",
		"UPDATE inventories SET origin = 'client' WHERE inventory_pk = 10",
		"UPDATE inventories SET published_at = NULL WHERE inventory_pk = 1",
	},
	"inventories_never_replaced_insert": {
		replacing(insertRow("inventories", newImported, "inventory_pk = 2")),
		replacing(insertRow("inventories", newImported, "inventory_id = X'000000000000000000000002'")),
		replacing(insertRow("inventories", newListed, "storage_pk = 2")),
		replacing(insertRow("inventories", newImported, "storage_pk = 2", "location = '/copy'")),
		replacing(insertRow("inventories", newImported, "storage_pk = 2", "ownership = 'received'", "location = none", "commit_key = "+blob32("0a"))),
	},
	"inventories_never_replaced_update": {
		"UPDATE OR REPLACE inventories SET status = 'running', attempt_started_at = 1, interruption_reason = NULL, finished_at = NULL WHERE inventory_pk = 5",
		insertRow("inventories", newImported, "storage_pk = 2", "inventory_pk = 11") + "; UPDATE OR REPLACE inventories SET location = '/copy' WHERE inventory_pk = 11",
		insertRow("inventories", newImported, "storage_pk = 2", "inventory_pk = 11", "ownership = 'received'", "location = none") + "; UPDATE OR REPLACE inventories SET commit_key = " + blob32("0a") + " WHERE inventory_pk = 11",
	},
	"inventory_selections_published_insert": {"INSERT INTO inventory_selections (storage_pk, inventory_pk, manifest_sha256, put_in_use_at) VALUES (2, 9, " + blob32("ff") + ", 0)"},
	"inventory_selections_published_update": {"INSERT INTO inventory_selections (storage_pk, inventory_pk, manifest_sha256, put_in_use_at) VALUES (2, 3, " + blob32("cc") + ", 0); " +
		"UPDATE inventory_selections SET inventory_pk = 9, manifest_sha256 = " + blob32("ff") + " WHERE storage_pk = 2"},
	"paths_identity_fixed": {
		"UPDATE paths SET path = 'moved' WHERE path_pk = 3",
		"UPDATE paths SET storage_pk = 3 WHERE path_pk = 3",
		"UPDATE paths SET path_pk = 99 WHERE path_pk = 3",
	},
	"paths_never_replaced": {
		replacing(insertRow("paths", newPath, "path = 'runs'")),
		replacing(insertRow("paths", newPath, "path_pk = 3")),
	},
	"paths_root_kept":            {"DELETE FROM paths WHERE path_pk = 1"},
	"paths_observed_kind_insert": {insertRow("paths", newPath, "observed_kind = 'object'", "observation_coverage = 'full'", "observation_source = 'live'", "observed_at = 1", "current_through_at = 1", "entry_size_bytes = 1")},
	"paths_observed_kind_update": {
		observe("3", "object", "entry_size_bytes = 1"),
		observe("4", "directory", "subtree_file_count = 1", "subtree_size_bytes = 1"),
	},
	"path_attributes_one_value": {
		insertRow("path_attributes", newAttribute, "key = 'owner'"),
		insertRow("path_attributes", newAttribute, "key = 'labels'"),
	},
	"path_attributes_one_value_changed": {"UPDATE path_attributes SET key = 'labels' WHERE key = 'owner'"},
}

// writingTriggers has, for each trigger that writes, a statement and a query
// whose answer is want after it, and another without the trigger.
var writingTriggers = map[string]struct{ statement, query, want string }{
	"paths_registration_insert": {insertRow("paths", newPath), "SELECT registration_generation FROM storages WHERE storage_pk = 1", "3"},
	"paths_registration_delete": {"DELETE FROM paths WHERE path_pk = 3", "SELECT registration_generation FROM storages WHERE storage_pk = 1", "3"},
	"paths_promote_description": {"UPDATE paths SET description = 'mine' WHERE path_pk = 4", "SELECT registration_method FROM paths WHERE path_pk = 4", "manual"},
	"path_tags_promote":         {"INSERT INTO path_tags (path_pk, key, value) VALUES (4, 'owner', 'ana')", "SELECT registration_method FROM paths WHERE path_pk = 4", "manual"},
	"path_attributes_promote":   {insertRow("path_attributes", newAttribute, "path_pk = 4"), "SELECT registration_method FROM paths WHERE path_pk = 4", "manual"},
}

// uniqueIndexes has, for each unique index, a statement that breaks it once
// the triggers named before it, which refuse the write first, are gone.
var uniqueIndexes = map[string]struct {
	trigger, statement, want string
}{
	"machines_id_idx":                     {"machines_never_replaced_insert", insertRow("machines", newMachine, "machine_id = X'000000000000000000000102'"), "machines.machine_id"},
	"machines_slug_idx":                   {"machines_never_replaced_insert", insertRow("machines", newMachine, "slug = 'rig'"), "machines.slug"},
	"cloud_accounts_id_idx":               {"cloud_accounts_never_replaced_insert", insertRow("cloud_accounts", newAccount, "cloud_account_id = zeroblob(12)"), "cloud_accounts.cloud_account_id"},
	"cloud_accounts_slug_idx":             {"cloud_accounts_never_replaced_insert", insertRow("cloud_accounts", newAccount, "slug = 'lab'"), "cloud_accounts.slug"},
	"cloud_accounts_provider_account_idx": {"cloud_accounts_never_replaced_insert", insertRow("cloud_accounts", newAccount, "provider_account_id = '1234'"), "cloud_accounts.provider, cloud_accounts.provider_account_id"},
	"storages_id_idx":                     {"storages_never_replaced_insert", "INSERT INTO storages (storage_id, kind, filesystem_uri, machine_pk, marker_required, created_at, updated_at) SELECT storage_id, 'machine_filesystem', 'file:///new', 1, 0, 0, 0 FROM storages WHERE storage_pk = 1", "storages.storage_id"},
	"storages_slug_idx":                   {"storages_never_replaced_insert", insertRow("storages", newDisk, "slug = 'work'"), "storages.slug"},
	"storages_machine_place_idx":          {"storages_never_replaced_insert", insertRow("storages", newDisk, "filesystem_uri = 'file:///work'"), "storages.machine_pk, storages.filesystem_uri"},
	"storages_remote_place_idx":           {"storages_never_replaced_insert", insertRow("storages", newRemote, "filesystem_uri = 'hdfs://nn/lake'"), "storages.filesystem_uri"},
	"storages_bucket_idx":                 {"storages_never_replaced_insert", insertRow("storages", newBucket, "bucket_name = 'logs'"), "storages.protocol, storages.bucket_namespace, storages.bucket_name"},
	"storages_machine_root_idx":           {"storages_never_replaced_insert", insertRow("storages", newDisk, "filesystem_uri = 'file:///'") + "; " + insertRow("storages", newDisk, `boot_volume_group = '{"root":"/","firmlinks":[]}'`), "storages.machine_pk"},
	"inventories_id_idx":                  {"inventories_never_replaced_insert", insertRow("inventories", newImported, "inventory_id = X'000000000000000000000002'"), "inventories.inventory_id"},
	"inventories_live_idx":                {"inventories_never_replaced_insert", insertRow("inventories", newListed, "storage_pk = 2"), "inventories.storage_pk"},
	"inventories_location_idx":            {"inventories_never_replaced_insert", insertRow("inventories", newImported, "storage_pk = 2", "location = '/copy'"), "inventories.storage_pk, inventories.location, inventories.manifest_sha256"},
	"inventories_commit_key_idx":          {"inventories_never_replaced_insert", insertRow("inventories", newImported, "storage_pk = 2", "ownership = 'received'", "location = none", "commit_key = "+blob32("0a")), "inventories.storage_pk, inventories.commit_key"},
	"paths_storage_path_idx":              {"paths_never_replaced", insertRow("paths", newPath, "path = 'runs'"), "paths.storage_pk, paths.path"},
}

// foreignKeyIndex is the one unique index that no write breaks, since it holds
// the primary key: a foreign key refers to its columns.
const foreignKeyIndex = "inventories_version_idx"

func ruleStore(t *testing.T) *Store {
	t.Helper()
	store := testStore(t)
	execAll(t, store.db, ruleRows...)
	return store
}

// TestEveryCheckRefuses breaks each named CHECK of the schema, which SQLite
// names in the refusal: a CHECK that is taken away leaves its statement
// written, or refused by another.
func TestEveryCheckRefuses(t *testing.T) {
	store := ruleStore(t)
	for _, name := range slices.Sorted(maps.Keys(schemaRules)) {
		err := acceptedThenUndone(t.Context(), store, schemaRules[name])
		if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed: "+name+" ") {
			t.Errorf("%s: %.300s = %v", name, schemaRules[name], err)
		}
	}
	for _, row := range []string{
		insertRow("machines", newMachine), insertRow("cloud_accounts", newAccount), insertRow("storages", newDisk), insertRow("storages", newRemote),
		insertRow("storages", newBucket), insertRow("inventories", newListed), insertRow("inventories", newImported), insertRow("paths", newPath),
		insertRow("path_attributes", newAttribute), insertRow("path_storage_class_totals", newClass), insertRow("path_profiles", newProfile),
		insertRow("path_pattern_rules", newRules),
	} {
		if err := acceptedThenUndone(t.Context(), store, row); err != nil {
			t.Errorf("%s = %v, want it written", row, err)
		}
	}
}

// TestAFileURIHasOneSpelling writes a machine's filesystem at each spelling of
// an address. The record takes the one that the code writes, so that no other
// spelling makes a second row of a place, or a second root of a machine.
func TestAFileURIHasOneSpelling(t *testing.T) {
	store := ruleStore(t)
	written := []string{"file:///"}
	for _, path := range []string{"/new", "/a b/c", "/a%2Eb", "/.varveio/..x/y..", "/C:/x", "/C:x", `D:\`, `D:\data`, `\\NAS\Lab`, `\\NAS\Lab\data`, "/é"} {
		uri, _, ok := storagepath.MachinePathLocators(path)
		if !ok {
			t.Fatalf("%s names no place", path)
		}
		written = append(written, uri)
	}
	// Windows gives the root of a drive or share of its own a "/" at its end.
	written = append(written, "file:///D:/", "file://nas/lab/")
	for _, uri := range written {
		if err := acceptedThenUndone(t.Context(), store, insertRow("storages", newDisk, "machine_pk = 2", "filesystem_uri = '"+uri+"'")); err != nil {
			t.Errorf("%s = %v, want it written", uri, err)
		}
	}

	for _, uri := range []string{
		"file:////", "file://///", "file:///.", "file:///./", "file:///..", "file:///%2e", "file:///%2E%2E", "file:///%2F", "file:///%2f", "file://", "file:///a/..", "FILE:///", "File:///new",
		"file:///new/", "file:////new", "file:///a//b", "file:///a/./b", "file:///a/../b", "file:///D:/data/", "file:///D://", "file:///%2Fnew",
		"file://nas", "file://nas/", "file://nas//lab", "file://nas/lab/data/", "file://nas/lab//",
	} {
		err := acceptedThenUndone(t.Context(), store, insertRow("storages", newDisk, "machine_pk = 2", "filesystem_uri = '"+uri+"'"))
		if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed: storages_") {
			t.Errorf("%s = %v, want a CHECK that failed", uri, err)
		}
	}
}

// TestACompletedInventoryHasItsFigures leaves out, one at a time, each value
// without which a completed inventory cannot be shown.
func TestACompletedInventoryHasItsFigures(t *testing.T) {
	store := ruleStore(t)
	for _, column := range []string{"coverage", "file_count", "observed_from", "observed_at", "manifest_sha256", "finished_at"} {
		for _, statement := range []string{insertRow("inventories", newImported, column+" = NULL"), "UPDATE inventories SET " + column + " = NULL WHERE inventory_pk = 2"} {
			if err := acceptedThenUndone(t.Context(), store, statement); err == nil || !strings.Contains(err.Error(), "constraint failed: inventories_") {
				t.Errorf("%s = %v, want a CHECK that failed", statement, err)
			}
		}
	}
}

// TestDetailsThatTheRecordKeepsAreRead writes observation details of every
// shape: the record keeps those alone that a read takes.
func TestDetailsThatTheRecordKeepsAreRead(t *testing.T) {
	store := ruleStore(t)
	members := reflect.TypeFor[storage.ObservationDetails]()
	var cases []string
	for i := range members.NumField() {
		name, _, _ := strings.Cut(members.Field(i).Tag.Get("json"), ",")
		for _, value := range []string{"0", "1", "-1", "1.0", "1.5", "1e2", "9223372036854775807", "9223372036854775808", "-9223372036854775808", "null", "true", "false", `"1"`, "[]", "{}"} {
			cases = append(cases, `{"`+name+`":`+value+`}`, `{"`+strings.ToUpper(name)+`":`+value+`}`, `{"`+name+`":1,"`+name+`":`+value+`}`)
		}
	}
	cases = append(cases, "{}", `{"other":1}`, `{"io_error_count":1,"symlink_count":2,"from_report":true}`)

	kept := 0
	for _, details := range cases {
		for _, coverage := range []observation.Coverage{observation.CoverageFull, observation.CoverageTruncated} {
			row := observe("3", "directory", "subtree_file_count = 9223372036854775807", "subtree_size_bytes = 1", "observation_coverage = '"+string(coverage)+"'", "observation_details = '"+details+"'")
			if acceptedThenUndone(t.Context(), store, row) != nil {
				continue
			}
			kept++
			if _, err := storage.UnmarshalObservationDetails([]byte(details), coverage, true); err != nil {
				t.Errorf("the record keeps %s of a %s observation, and a read refuses it: %v", details, coverage, err)
			}
		}
	}
	// Of eight counts 0, 1 and the largest, of which one fits a truncated
	// observation alone and never 0, and of from_report either value.
	if want := 2*(7*3+2+2) + 2; kept != want {
		t.Errorf("the record keeps %d of the details, want %d", kept, want)
	}
}

// TestJSONEndsWhereItsTextDoes writes JSON with a NUL byte and more after it:
// SQLite reads up to the byte, and the code reads all of it.
func TestJSONEndsWhereItsTextDoes(t *testing.T) {
	store := ruleStore(t)
	ending := func(json string) string { return "CAST('" + json + "' || X'0061' AS TEXT)" }
	for _, statement := range []string{
		"UPDATE machines SET tags = " + ending("{}"),
		"UPDATE cloud_accounts SET tags = " + ending("{}"),
		"UPDATE cloud_accounts SET account_settings = " + ending("{}"),
		"UPDATE storages SET attributes = " + ending("{}"),
		insertRow("storages", newBucket, "options = "+ending("{}")),
		insertRow("storages", newBucket, "pricing_settings = "+ending("{}")),
		insertRow("storages", newDisk, "boot_volume_group = "+ending(`{"root":"/","firmlinks":[]}`)),
		"UPDATE inventories SET listing_error = " + ending(`{"code":"LISTING_FAILED"}`) + " WHERE inventory_pk = 6",
		"UPDATE inventories SET use_error = 'INVENTORY_NOT_USABLE', use_error_details = " + ending("{}") + " WHERE inventory_pk = 2",
		observe("3", "other", "observation_details = "+ending("{}")),
	} {
		if err := acceptedThenUndone(t.Context(), store, statement); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
			t.Errorf("%s = %v, want a CHECK that failed", statement, err)
		}
		whole := strings.Replace(statement, " || X'0061'", "", 1)
		if err := acceptedThenUndone(t.Context(), store, whole); err != nil {
			t.Errorf("%s = %v, want it written", whole, err)
		}
	}
}

// TestEveryTriggerActs gives each trigger what it refuses or answers with a
// write, and the same without it.
func TestEveryTriggerActs(t *testing.T) {
	store := ruleStore(t)
	raised := map[string]string{}
	for name, statement := range schemaObjects(t, store, "trigger") {
		if match := regexp.MustCompile(`RAISE\(ABORT, '([^']+)'\)`).FindStringSubmatch(statement); match != nil {
			raised[name] = match[1]
		}
	}
	for _, name := range slices.Sorted(maps.Keys(refusingTriggers)) {
		for _, statement := range refusingTriggers[name] {
			if err := acceptedThenUndone(t.Context(), store, statement); err == nil || raised[name] == "" || !strings.Contains(err.Error(), raised[name]) {
				t.Errorf("%s: %.300s = %v, want %q", name, statement, err, raised[name])
			}
			if err := acceptedThenUndone(t.Context(), store, "DROP TRIGGER "+name+"; "+statement); err != nil && strings.Contains(err.Error(), raised[name]) {
				t.Errorf("without %s: %.300s = %v, want another answer", name, statement, err)
			}
		}
	}
	answer := func(statement, query string) string {
		t.Helper()
		tx, err := store.db.BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
		var got string
		if err := tx.QueryRow(query).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, name := range slices.Sorted(maps.Keys(writingTriggers)) {
		write := writingTriggers[name]
		if got := answer(write.statement, write.query); got != write.want {
			t.Errorf("%s: %s = %s, want %s", name, write.query, got, write.want)
		}
		if got := answer("DROP TRIGGER "+name+"; "+write.statement, write.query); got == write.want {
			t.Errorf("without %s: %s = %s too", name, write.query, got)
		}
	}
}

// TestEveryUniqueIndexRefuses breaks each unique index.
func TestEveryUniqueIndexRefuses(t *testing.T) {
	store := ruleStore(t)
	for _, name := range slices.Sorted(maps.Keys(uniqueIndexes)) {
		index := uniqueIndexes[name]
		without := "DROP TRIGGER " + index.trigger + "; "
		if err := acceptedThenUndone(t.Context(), store, without+index.statement); err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed: "+index.want+" (") {
			t.Errorf("%s: %.300s = %v", name, index.statement, err)
		}
		if err := acceptedThenUndone(t.Context(), store, without+"DROP INDEX "+name+"; "+index.statement); err != nil {
			t.Errorf("without %s: %.300s = %v, want it written", name, index.statement, err)
		}
	}
	use := "UPDATE inventory_selections SET inventory_pk = 2, manifest_sha256 = " + blob32("bb")
	if err := acceptedThenUndone(t.Context(), store, use); err != nil {
		t.Errorf("%s = %v", use, err)
	}
	if err := acceptedThenUndone(t.Context(), store, "DROP INDEX "+foreignKeyIndex+"; "+use); err == nil || !strings.Contains(err.Error(), "foreign key mismatch") {
		t.Errorf("without %s: %s = %v, want a foreign key mismatch", foreignKeyIndex, use, err)
	}
}

// TestEveryRuleOfTheSchemaHasACase fails when the schema has a CHECK without a
// name, or a CHECK, trigger or unique index that no test above breaks, or when
// a case names none of them.
func TestEveryRuleOfTheSchemaHasACase(t *testing.T) {
	store := testStore(t)
	var checks []string
	for table, statement := range schemaObjects(t, store, "table") {
		if table == versionTable {
			continue
		}
		statement = regexp.MustCompile(`--[^\n]*`).ReplaceAllString(statement, "")
		for _, match := range regexp.MustCompile(`CONSTRAINT\s+(\w+)\s+CHECK`).FindAllStringSubmatch(statement, -1) {
			checks = append(checks, match[1])
		}
		if named, all := strings.Count(statement, "CONSTRAINT "), len(regexp.MustCompile(`\bCHECK\s*\(`).FindAllString(statement, -1)); named != all {
			t.Errorf("%s has %d CHECKs and %d names", table, all, named)
		}
		if regexp.MustCompile(`\bUNIQUE\b`).MatchString(statement) {
			t.Errorf("%s has a UNIQUE of the table, which only a rebuild removes: make it an index", table)
		}
	}
	var unique []string
	for name, statement := range schemaObjects(t, store, "index") {
		if strings.HasPrefix(statement, "CREATE UNIQUE INDEX") {
			unique = append(unique, name)
		}
	}
	for _, compare := range []struct {
		what        string
		have, cases []string
	}{
		{"CHECK", checks, slices.Collect(maps.Keys(schemaRules))},
		{"trigger", slices.Collect(maps.Keys(schemaObjects(t, store, "trigger"))), slices.Concat(slices.Collect(maps.Keys(refusingTriggers)), slices.Collect(maps.Keys(writingTriggers)))},
		{"unique index", unique, append(slices.Collect(maps.Keys(uniqueIndexes)), foreignKeyIndex)},
	} {
		for _, name := range compare.have {
			if !slices.Contains(compare.cases, name) {
				t.Errorf("the %s %s has no case", compare.what, name)
			}
		}
		for _, name := range compare.cases {
			if !slices.Contains(compare.have, name) {
				t.Errorf("a case names %s, which is no %s of the schema", name, compare.what)
			}
		}
	}
}

// schemaObjects is the statement of each object of a kind that the baseline
// made, by its name.
func schemaObjects(t *testing.T, store *Store, kind string) map[string]string {
	t.Helper()
	rows, err := store.db.Query("SELECT name, sql FROM sqlite_schema WHERE type = ? AND sql IS NOT NULL AND name NOT LIKE 'sqlite_%'", kind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	objects := map[string]string{}
	for rows.Next() {
		var name, statement string
		if err := rows.Scan(&name, &statement); err != nil {
			t.Fatal(err)
		}
		objects[name] = statement
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return objects
}
