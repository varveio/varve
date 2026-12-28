// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

func TestHDFSNameNodesEnvKey(t *testing.T) {
	cases := []struct {
		nameservice string
		want        string
	}{
		{"analytics", "VARVE_HDFS_NAMENODES_ANALYTICS"},
		{"ns-prod.1:8020", "VARVE_HDFS_NAMENODES_NS_PROD_1_8020"},
		{"Cluster_01", "VARVE_HDFS_NAMENODES_CLUSTER_01"},
	}
	for _, tc := range cases {
		if got := HDFSNameNodesEnvKey(tc.nameservice); got != tc.want {
			t.Errorf("HDFSNameNodesEnvKey(%q) = %q, want %q", tc.nameservice, got, tc.want)
		}
	}
}

func TestResolveHDFSNameNodes(t *testing.T) {
	t.Run("prefers nameservice-specific variable", func(t *testing.T) {
		env := map[string]string{
			"VARVE_HDFS_NAMENODES":           "http://fallback:9870",
			"VARVE_HDFS_NAMENODES_ANALYTICS": " http://nn1:9870 , https://nn2:9871 ",
		}
		got, err := ResolveHDFSNameNodes("analytics", func(k string) (string, bool) { v, ok := env[k]; return v, ok })
		if err != nil {
			t.Fatalf("ResolveHDFSNameNodes: %v", err)
		}
		want := []string{"http://nn1:9870", "https://nn2:9871"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("falls back to generic variable", func(t *testing.T) {
		env := map[string]string{
			"VARVE_HDFS_NAMENODES": "http://fallback:9870",
		}
		got, err := ResolveHDFSNameNodes("analytics", func(k string) (string, bool) { v, ok := env[k]; return v, ok })
		if err != nil {
			t.Fatalf("ResolveHDFSNameNodes: %v", err)
		}
		want := []string{"http://fallback:9870"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("refuses cleanly when unset", func(t *testing.T) {
		_, err := ResolveHDFSNameNodes("analytics", func(string) (string, bool) { return "", false })
		if err == nil {
			t.Fatal("expected error when NameNode env vars are unset")
		}
		if !strings.Contains(err.Error(), "VARVE_HDFS_NAMENODES_ANALYTICS") || !strings.Contains(err.Error(), "VARVE_HDFS_NAMENODES") {
			t.Fatalf("error %q should name both env vars", err.Error())
		}
	})

	t.Run("refuses empty comma-separated element", func(t *testing.T) {
		env := map[string]string{"VARVE_HDFS_NAMENODES": "http://nn1:9870, "}
		if _, err := ResolveHDFSNameNodes("analytics", func(k string) (string, bool) { v, ok := env[k]; return v, ok }); err == nil {
			t.Fatal("expected error for empty NameNode URL element")
		}
	})
}

func TestRemoteFilesystemListing(t *testing.T) {
	t.Run("hdfs builds Swath connection options", func(t *testing.T) {
		env := map[string]string{
			"VARVE_HDFS_NAMENODES_ANALYTICS": "http://127.0.0.1:9870,http://127.0.0.1:9871",
		}
		doc, err := RemoteFilesystemListing(
			storage.RemoteFilesystemBinding{Protocol: "hdfs", URI: "hdfs://analytics", Reader: storage.ReaderServer},
			func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		)
		if err != nil {
			t.Fatalf("RemoteFilesystemListing(hdfs): %v", err)
		}
		if doc.Source != "hdfs://analytics" {
			t.Fatalf("Source = %q, want hdfs://analytics", doc.Source)
		}
		wantNodes := []string{"http://127.0.0.1:9870", "http://127.0.0.1:9871"}
		if doc.Connection == nil || !reflect.DeepEqual(doc.Connection.HDFS.NameNodes, wantNodes) {
			t.Fatalf("Connection.HDFS.NameNodes = %+v, want %v", doc.Connection, wantNodes)
		}
	})

	t.Run("hdfs rejects invalid NameNode URL", func(t *testing.T) {
		env := map[string]string{"VARVE_HDFS_NAMENODES": "ftp://bad:21"}
		if _, err := RemoteFilesystemListing(
			storage.RemoteFilesystemBinding{Protocol: "hdfs", URI: "hdfs://analytics", Reader: storage.ReaderServer},
			func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		); err == nil {
			t.Fatal("expected invalid NameNode URL to be rejected")
		}
	})

	t.Run("external is refused as not listable", func(t *testing.T) {
		if _, err := RemoteFilesystemListing(
			storage.RemoteFilesystemBinding{Protocol: "external", URI: "https://opendata.dwd.de/"},
			func(string) (string, bool) { return "", false },
		); err == nil {
			t.Fatal("expected external protocol to be refused as not listable")
		}
	})
}
