// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"fmt"
	"slices"
	"testing"
)

// TestMigrationEightSeparatesOptionsFromPricing gives each Bucket of a version
// 7 record its settings in the present form, which this binary reads whole,
// and leaves a Bucket of a provider it does not know as it is. Applied again,
// as after a process that stopped before the version row was written, the
// migration changes nothing.
func TestMigrationEightSeparatesOptionsFromPricing(t *testing.T) {
	rows := []struct{ provider, namespace, name, before, after string }{
		{
			"s3", "aws", "logs",
			`{"region":"us-east-1","use_path_style":false}`,
			`{"options":{"region":"us-east-1","path_style":"false"}}`,
		},
		{
			"s3", "https://minio.example.test", "scans",
			`{"region":"us-east-1","endpoint_url":"https://minio.example.test","use_path_style":true,"aws_profile":"lab"}`,
			`{"options":{"region":"us-east-1","endpoint_url":"https://minio.example.test","path_style":"true","profile":"lab"}}`,
		},
		{
			"s3", "aws", "open-data",
			`{"region":"eu-west-1","use_path_style":false,"anonymous":true}`,
			`{"anonymous":true,"options":{"region":"eu-west-1","path_style":"false"}}`,
		},
		{
			"gcs", "gcs", "media",
			`{"region":"us","location_type":"dual-region","dual_regions":["us-central1","us-east1"]}`,
			`{"pricing":{"location":"us","location_type":"dual-region","data_locations":["us-central1","us-east1"]}}`,
		},
		{"gcs", "gcs", "plain", `{}`, `{}`},
		{"gcs", "gcs", "public", `{"anonymous":true}`, `{"anonymous":true}`},
		{
			"azblob", "mediastore", "images",
			`{"region":"eastus","account_kind":"StorageV2","redundancy":"RA-GRS"}`,
			`{"pricing":{"region":"eastus","account_kind":"StorageV2","redundancy":"RA-GRS"}}`,
		},
		{"azblob", "mediastore", "videos", `{}`, `{}`},
		{
			"s3", "aws", "later",
			`{"region":"us-east-1","use_path_style":false,"future_setting":"keep"}`,
			`{"future_setting":"keep","options":{"region":"us-east-1","path_style":"false"}}`,
		},
		{
			"gcs", "gcs", "foreign",
			`{"region":"us","location_type":"multi-region","endpoint_url":"https://other.example"}`,
			`{"endpoint_url":"https://other.example","pricing":{"location":"us","location_type":"multi-region"}}`,
		},
		{"r2", "r2", "newer", `{"region":"auto"}`, `{"region":"auto"}`},
	}

	path, db := versionOneRecord(t)
	migrateTo(t, db, 7)
	want := make([]string, len(rows))
	for i, row := range rows {
		execAll(t, db,
			fmt.Sprintf("INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (%d, randomblob(12), '%s', 'bucket', '2026-12-01T12:00:00Z', '2026-12-01T12:00:00Z')", i+1, row.name),
			fmt.Sprintf("INSERT INTO bucket_bindings (storage_pk, provider, namespace, bucket_name, settings) VALUES (%d, '%s', '%s', '%s', '%s')", i+1, row.provider, row.namespace, row.name, row.before),
			fmt.Sprintf("INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (%d, '', '2026-12-01T12:00:00Z', '2026-12-01T12:00:00Z')", i+1),
		)
		want[i] = row.name + " " + row.after
	}

	for _, pass := range []string{"applied", "applied again"} {
		migrateTo(t, db, 8)
		if got := queryLines(t, db, "SELECT bucket_name || ' ' || settings FROM bucket_bindings ORDER BY storage_pk"); !slices.Equal(got, want) {
			t.Errorf("settings, %s =\n%q\nwant\n%q", pass, got, want)
		}
		execAll(t, db, "DELETE FROM goose_db_version WHERE version_id = 8")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	buckets, err := store.ListBuckets(t.Context())
	if err != nil || len(buckets) != len(rows) {
		t.Fatalf("ListBuckets() = %+v, %v; want %d Buckets", buckets, err, len(rows))
	}
	for _, bucket := range buckets {
		if want := bucket.Name == "later" || bucket.Name == "foreign"; bucket.UnreadSettings != want {
			t.Errorf("%s: UnreadSettings = %t, want %t", bucket.Name, bucket.UnreadSettings, want)
		}
	}
}
