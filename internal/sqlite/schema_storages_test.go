// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"strings"
	"testing"
)

// The storages every write of the tests below is made beside: one of each
// kind, with a cloud account and a second machine.
var storageRows = []string{
	"INSERT INTO machines (machine_pk, machine_id, slug, created_at, updated_at) VALUES (1, X'000000000000000000000101', 'host', 0, 0), (2, X'000000000000000000000102', 'rig', 0, 0)",
	"INSERT INTO record_machine (singleton, machine_pk) VALUES (1, 1)",
	"INSERT INTO cloud_accounts (cloud_account_pk, cloud_account_id, slug, display_name, cloud_provider, created_at, updated_at) VALUES (1, zeroblob(12), 'lab', 'lab', 'aws', 0, 0)",
	storageInsert("storage_pk = 1", "slug = 'work'", "kind = 'machine_filesystem'", "filesystem_uri = 'file:///work'", "machine_pk = 1", "marker_required = 1"),
	storageInsert("storage_pk = 2", "slug = 'lake'", "kind = 'remote_filesystem'", "filesystem_uri = 'hdfs://nn/lake'", "protocol = 'hdfs'", "options = '{}'", "reader = 'server'"),
	storageInsert("storage_pk = 3", "slug = 'logs'", "kind = 'bucket'", "protocol = 's3'", "options = '{}'", "reader = 'server'", "bucket_namespace = 'aws'", "bucket_name = 'logs'", "anonymous = 0"),
}

// storageInsert is an insert of a storage with the columns set, each
// "column = value", under a random ID and zero times.
func storageInsert(columns ...string) string {
	return insertStorageStatement("INSERT", columns)
}

func insertStorageStatement(verb string, columns []string) string {
	names, values := []string{"storage_id", "created_at", "updated_at"}, []string{"randomblob(12)", "0", "0"}
	for _, column := range columns {
		name, value, _ := strings.Cut(column, " = ")
		if at := slices.Index(names, name); at >= 0 {
			values[at] = value
			continue
		}
		names, values = append(names, name), append(values, value)
	}

	return verb + " INTO storages (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(values, ", ") + ")"
}

// TestTheSchemaRefusesAStorageThatIsNone writes, straight into the database,
// rows that are no storage and changes that would make a storage another one
// or remove it by a replacement, and finds each refused by the rule it
// breaks.
func TestTheSchemaRefusesAStorageThatIsNone(t *testing.T) {
	store := testStore(t)
	execAll(t, store.db, storageRows...)

	machine := []string{"kind = 'machine_filesystem'", "filesystem_uri = 'file:///other'", "machine_pk = 1", "marker_required = 0"}
	remote := []string{"slug = 'other'", "kind = 'remote_filesystem'", "filesystem_uri = 'hdfs://nn/other'", "protocol = 'hdfs'", "options = '{}'", "reader = 'client'"}
	external := []string{"slug = 'other'", "kind = 'remote_filesystem'", "filesystem_uri = 'gpfs://cluster/other'", "protocol = 'external'", "options = '{}'"}
	bucket := []string{"slug = 'other'", "kind = 'bucket'", "protocol = 's3'", "options = '{}'", "reader = 'server'", "bucket_namespace = 'aws'", "bucket_name = 'other'", "anonymous = 0"}
	for _, row := range [][]string{machine, remote, external, bucket} {
		if err := acceptedThenUndone(t.Context(), store, storageInsert(row...)); err != nil {
			t.Fatalf("%v = %v, want it written", row, err)
		}
	}
	// with is row with columns set or replaced, or left out where the value
	// is none.
	with := func(row []string, columns ...string) string {
		var result []string
		for _, column := range row {
			name, _, _ := strings.Cut(column, " = ")
			replaced := false
			for _, other := range columns {
				replaced = replaced || strings.HasPrefix(other, name+" = ")
			}
			if !replaced {
				result = append(result, column)
			}
		}
		for _, column := range columns {
			if !strings.HasSuffix(column, " = none") {
				result = append(result, column)
			}
		}
		return storageInsert(result...)
	}

	writes := []struct {
		name      string
		statement string
		rule      string
	}{
		{"an unknown kind", with(bucket, "kind = 'tape'"), "storages.resource_kind"},
		{"an empty slug", with(machine, "slug = ''"), "storages_slug_nonempty"},
		{"a Bucket without a slug", with(bucket, "slug = none"), "storages_slug_required"},
		{"a remote Filesystem without a slug", with(remote, "slug = none"), "storages_slug_required"},
		{"a Filesystem without a place", with(machine, "filesystem_uri = none"), "storages_fs_uri_iff_filesystem"},
		{"a Bucket with a place", with(bucket, "filesystem_uri = 'hdfs://nn/other'"), "storages_fs_uri_iff_filesystem"},
		{"a machine's Filesystem without a machine", with(machine, "machine_pk = none"), "storages_machine_iff_machine_fs"},
		{"a Bucket with a machine", with(bucket, "machine_pk = 1"), "storages_machine_iff_machine_fs"},
		{"a remote Filesystem with a marker", with(remote, "marker_required = 1"), "storages_marker_iff_machine_fs"},
		{"a remote Filesystem with a volume", with(remote, "registered_volume_id_kind = 'uuid'", "registered_volume_id_value = '1'"), "storages_machine_only_columns"},
		{"a remote Filesystem with a boot volume group", with(remote, `boot_volume_group = '{"root":"/","firmlinks":[]}'`), "storages_machine_only_columns"},
		{"an empty boot volume group", with(machine, "boot_volume_group = '{}'"), "storages_boot_group_shape"},
		{"a boot volume group of another root", with(machine, `boot_volume_group = '{"root":"/Data","firmlinks":[]}'`), "storages_boot_group_shape"},
		{"a boot volume group without firmlinks", with(machine, `boot_volume_group = '{"root":"/","firmlinks":null}'`), "storages_boot_group_shape"},
		{"a boot volume group with another member", with(machine, `boot_volume_group = '{"root":"/","firmlinks":[],"extra":1}'`), "storages_boot_group_shape"},
		{"a boot volume group with two roots", with(machine, `boot_volume_group = '{"root":"/","root":"/Data","firmlinks":[]}'`), "storages_boot_group_shape"},
		{"half a volume ID", with(machine, "registered_volume_id_kind = 'uuid'"), "storages_volume_id_pair"},
		{"a machine's Filesystem with a protocol", with(machine, "protocol = 'hdfs'", "options = '{}'", "reader = 'server'"), "storages_protocol_iff_not_machine_fs"},
		{"a Bucket without options", with(bucket, "options = none"), "storages_options_iff_protocol"},
		{"options that are no object", with(bucket, "options = '[]'"), "storages_options_object"},
		{"options that name a key twice", with(bucket, `options = '{"region":"a","region":"b"}'`), "storages_options_object"},
		{"options that name a key twice, once escaped", with(bucket, `options = '{"region":"a","\u0072egion":"b"}'`), "storages_options_object"},
		{"pricing settings that name a key twice", with(bucket, `pricing_settings = '{"region":"a","region":"b"}'`), "storages_pricing_object"},
		{"attributes that name a key twice", with(bucket, `attributes = '{"owner":"ana","owner":"bob"}'`), "storages_attributes_object"},
		{"a Bucket without a reader", with(bucket, "reader = none"), "storages_reader_rule"},
		{"an unknown reader", with(bucket, "reader = 'nobody'"), "storages_reader"},
		{"an import-only Filesystem with a reader", with(external, "reader = 'server'"), "storages_reader_rule"},
		{"an import-only Filesystem with options", with(external, `options = '{"a":"b"}'`), "storages_external_rule"},
		{"an import-only Bucket", with(bucket, "protocol = 'external'", "reader = none"), "storages_external_rule"},
		{"a Bucket without a name", with(bucket, "bucket_name = none"), "storages_bucket_identity_iff_bucket"},
		{"a remote Filesystem with a bucket name", with(remote, "bucket_name = 'other'"), "storages_bucket_identity_iff_bucket"},
		{"a remote Filesystem read anonymously", with(remote, "anonymous = 1"), "storages_anonymous_iff_bucket"},
		{"a remote Filesystem of a cloud account", with(remote, "cloud_account_pk = 1"), "storages_bucket_only_columns"},
		{"a remote Filesystem with pricing", with(remote, "pricing_settings = '{}'"), "storages_bucket_only_columns"},
		{"an anonymous Bucket of a cloud account", with(bucket, "anonymous = 1", "cloud_account_pk = 1"), "storages_anonymous_has_no_account"},
		{"a Bucket with an empty name", with(bucket, "bucket_name = ''"), "storages_texts_nonempty"},
		{"a Bucket with an empty protocol", with(bucket, "protocol = ''"), "storages_texts_nonempty"},
		{"a machine's Filesystem at a remote address", with(machine, "filesystem_uri = 'hdfs://nn/other'"), "storages_file_uri_iff_machine_fs"},
		{"an import-only Filesystem at a file address", with(external, "filesystem_uri = 'file:///other'"), "storages_file_uri_iff_machine_fs"},
		{"a remote Filesystem at a file address in capitals", with(remote, "filesystem_uri = 'FILE:///other'"), "storages_file_uri_iff_machine_fs"},
		{"a shown place that is the place", with(machine, "display_mount_uri = 'file:///other'"), "storages_display_uri_differs"},
		{"an endpoint that is not the namespace", with(bucket, `options = '{"endpoint_url":"https://store.example"}'`), "storages_endpoint_is_namespace"},
		{"a time that is text", with(bucket, "created_at = '2026-12-30T00:00:00Z'"), "cannot store TEXT value in INTEGER column"},

		{"a second Filesystem at a place", with(machine, "filesystem_uri = 'file:///work'"), "storage already present"},
		{"a second Filesystem at a remote place", with(external, "filesystem_uri = 'hdfs://nn/lake'"), "storage already present"},
		{"a second Bucket of a name", with(bucket, "bucket_name = 'logs'"), "storage already present"},
		{"a slug of another storage", with(bucket, "slug = 'work'"), "storage already present"},
		{"a slug of a machine", with(bucket, "slug = 'rig'"), "already in use by a machine"},
		{"a replacing insert", insertStorageStatement("INSERT OR REPLACE", append([]string{"storage_pk = 1"}, machine...)), "storage already present"},
		{"a replacing insert of a slug", insertStorageStatement("REPLACE", append([]string{"slug = 'work'"}, machine...)), "storage already present"},

		{"a changed kind", "UPDATE storages SET kind = 'remote_filesystem', filesystem_uri = 'hdfs://nn/work', machine_pk = NULL, marker_required = NULL, protocol = 'hdfs', options = '{}', reader = 'server' WHERE storage_pk = 1", "never changes its id, kind or identity"},
		{"a changed ID", "UPDATE storages SET storage_id = randomblob(12) WHERE storage_pk = 1", "never changes its id, kind or identity"},
		{"a changed key", "UPDATE storages SET storage_pk = 9 WHERE storage_pk = 1", "never changes its id, kind or identity"},
		{"a changed protocol", "UPDATE storages SET protocol = 'gcs' WHERE storage_pk = 3", "never changes its id, kind or identity"},
		{"a changed bucket name", "UPDATE storages SET bucket_name = 'other' WHERE storage_pk = 3", "never changes its id, kind or identity"},
		{"a changed remote place", "UPDATE storages SET filesystem_uri = 'hdfs://nn/other' WHERE storage_pk = 2", "never changes its id, kind or identity"},
		{"a slug taken away", "UPDATE storages SET slug = NULL WHERE storage_pk = 1", "never changes its id, kind or identity"},
		{"a required marker taken away", "UPDATE storages SET marker_required = 0 WHERE storage_pk = 1", "never changes its id, kind or identity"},
		{"a replacing slug", "UPDATE OR REPLACE storages SET slug = 'lake' WHERE storage_pk = 1", "another storage has this slug or place"},
		{"a machine's slug", "UPDATE storages SET slug = 'rig' WHERE storage_pk = 1", "already in use by a machine"},
		{"a storage's slug for a machine", "UPDATE machines SET slug = 'lake' WHERE machine_pk = 1", "already in use by a storage"},

		{"a cloud account without a name", "UPDATE cloud_accounts SET display_name = ''", "cloud_accounts_display_name_nonempty"},
		{"a cloud account without a provider", "UPDATE cloud_accounts SET cloud_provider = ''", "cloud_accounts_provider_nonempty"},
		{"a cloud account with an empty provider ID", "UPDATE cloud_accounts SET provider_account_id = ''", "cloud_accounts_provider_account_id_nonempty"},
		{"a cloud account with an empty description", "UPDATE cloud_accounts SET description = ''", "cloud_accounts_description_nonempty"},
		{"account settings that name a key twice", `UPDATE cloud_accounts SET account_settings = '{"aws_profile":"a","aws_profile":"b"}'`, "cloud_accounts_settings_object"},
		{"account tags that name a key twice", `UPDATE cloud_accounts SET tags = '{"team":"a","team":"b"}'`, "cloud_accounts_tags_object"},
		{"machine tags that name a key twice", `UPDATE machines SET tags = '{"team":"a","team":"b"}'`, "machines_tags_object"},

		{"another record machine", "UPDATE record_machine SET machine_pk = 2", "the record machine cannot change"},
		{"no record machine", "DELETE FROM record_machine", "the record machine cannot be cleared"},
		{"a second record machine", "INSERT INTO record_machine (singleton, machine_pk) VALUES (2, 2)", "record_machine_one_row"},
		{"a machine removed with its Filesystem", "DELETE FROM machines WHERE machine_pk = 1", "FOREIGN KEY constraint failed"},
	}
	for _, write := range writes {
		t.Run(write.name, func(t *testing.T) {
			err := acceptedThenUndone(t.Context(), store, write.statement)
			if err == nil || !strings.Contains(err.Error(), write.rule) {
				t.Fatalf("%s = %v, want it refused by %q", write.statement, err, write.rule)
			}
		})
	}

	t.Run("two roots of a machine", func(t *testing.T) {
		execAll(t, store.db, with(machine, "filesystem_uri = 'file:///'"))
		err := acceptedThenUndone(t.Context(), store, with(machine, "filesystem_uri = 'file:///Data'", `boot_volume_group = '{"root":"/","firmlinks":[]}'`))
		if err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed: storages.machine_pk") {
			t.Fatalf("a second root = %v, want it refused", err)
		}
	})
}
