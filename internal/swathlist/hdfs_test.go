// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

func TestResolveHDFSNameNodes(t *testing.T) {
	lookup := func(env map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	}

	t.Run("comma-separated origins for single cluster", func(t *testing.T) {
		env := map[string]string{
			HDFSNameNodesVariable: " http://nn1:9870 , https://nn2:9871 ",
		}
		got, err := resolveHDFSNameNodes("analytics", lookup(env))
		if err != nil {
			t.Fatalf("resolveHDFSNameNodes: %v", err)
		}
		want := []string{"http://nn1:9870", "https://nn2:9871"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("JSON map distinguishes colliding nameservice punctuation", func(t *testing.T) {
		env := map[string]string{
			HDFSNameNodesVariable: `{"ns-prod":["http://nn1:9870","http://nn2:9870"],"ns.prod":"http://nn3:9870","ns_prod":["https://nn4:9871"]}`,
		}
		cases := []struct {
			ns   string
			want []string
		}{
			{"ns-prod", []string{"http://nn1:9870", "http://nn2:9870"}},
			{"ns.prod", []string{"http://nn3:9870"}},
			{"ns_prod", []string{"https://nn4:9871"}},
		}
		for _, tc := range cases {
			got, err := resolveHDFSNameNodes(tc.ns, lookup(env))
			if err != nil {
				t.Fatalf("resolveHDFSNameNodes(%q): %v", tc.ns, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("resolveHDFSNameNodes(%q) = %v, want %v", tc.ns, got, tc.want)
			}
		}
	})

	t.Run("JSON map refuses missing nameservice", func(t *testing.T) {
		env := map[string]string{
			HDFSNameNodesVariable: `{"ns-prod":["http://nn1:9870"]}`,
		}
		_, err := resolveHDFSNameNodes("ns.prod", lookup(env))
		if err == nil || !strings.Contains(err.Error(), "ns.prod") {
			t.Fatalf("resolveHDFSNameNodes(missing) = %v, want error naming ns.prod", err)
		}
	})

	t.Run("refuses cleanly when unset", func(t *testing.T) {
		_, err := resolveHDFSNameNodes("analytics", lookup(nil))
		if err == nil || !strings.Contains(err.Error(), HDFSNameNodesVariable) {
			t.Fatalf("resolveHDFSNameNodes(unset) = %v, want error naming %s", err, HDFSNameNodesVariable)
		}
	})

	t.Run("refuses malformed inputs", func(t *testing.T) {
		for _, bad := range []string{
			"http://nn1:9870, ",
			"{not json",
			`{"analytics": ""}`,
			`{"analytics": []}`,
			`{"analytics": ["http://nn1:9870", ""]}`,
			`{"analytics": 123}`,
		} {
			env := map[string]string{HDFSNameNodesVariable: bad}
			if _, err := resolveHDFSNameNodes("analytics", lookup(env)); err == nil {
				t.Errorf("resolveHDFSNameNodes(%q) unexpectedly succeeded", bad)
			}
		}
	})
}

func TestRemoteFilesystemListing(t *testing.T) {
	t.Run("hdfs builds Swath connection options", func(t *testing.T) {
		env := map[string]string{
			HDFSNameNodesVariable: `{"analytics":["http://127.0.0.1:9870","http://127.0.0.1:9871"]}`,
		}
		doc, err := RemoteFilesystemListing(
			storage.RemoteFilesystemBinding{
				Protocol: "hdfs",
				URI:      "hdfs://analytics",
				Reader:   storage.ReaderServer,
			},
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
			t.Fatalf("Connection.HDFS = %+v, want NameNodes=%v", doc.Connection, wantNodes)
		}
	})

	t.Run("forwards persisted binding options to Swath option decoder", func(t *testing.T) {
		env := map[string]string{
			HDFSNameNodesVariable: `{"analytics":"http://127.0.0.1:9870"}`,
		}
		_, err := RemoteFilesystemListing(
			storage.RemoteFilesystemBinding{
				Protocol: "hdfs",
				URI:      "hdfs://analytics",
				Options:  map[string]string{"unknown_persisted_option": "value"},
				Reader:   storage.ReaderServer,
			},
			func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		)
		if err == nil || !strings.Contains(err.Error(), "unknown_persisted_option") {
			t.Fatalf("expected persisted option to reach decoder and fail on unknown key, got %v", err)
		}
	})

	t.Run("hdfs rejects invalid NameNode URL", func(t *testing.T) {
		env := map[string]string{HDFSNameNodesVariable: "ftp://bad:21"}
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
