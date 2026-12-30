// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	_ "github.com/varveio/swath/source/all"

	"github.com/varveio/varve/internal/apiv1"
)

func TestStorageAddRemoteAndExternalCLI(t *testing.T) {
	t.Run("hdfs URI builds URI request with optional reader", func(t *testing.T) {
		a := &app{host: host{}}
		cmd := a.newStorageAdd()
		if err := cmd.Flags().Set("slug", "analytics"); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Flags().Set("reader", "server"); err != nil {
			t.Fatal(err)
		}
		given := storageAddFlags{slug: "analytics", reader: "server"}
		prepared, err := storageAddRequest(a.host, cmd, "hdfs://analytics", given)
		if err != nil {
			t.Fatalf("storageAddRequest(hdfs): %v", err)
		}
		body, protocol := prepared.body, prepared.protocolName
		if protocol != "hdfs" || body.URI == nil || *body.URI != "hdfs://analytics" || body.Filesystem != nil {
			t.Fatalf("body = %+v, protocol = %q", body, protocol)
		}
		if body.Reader == nil || *body.Reader != apiv1.StorageReaderServer {
			t.Fatalf("reader = %v, want server", body.Reader)
		}
		if body.Slug == nil || *body.Slug != "analytics" {
			t.Fatalf("slug = %v, want analytics", body.Slug)
		}
	})

	t.Run("hdfs rejects URI with path before sending any HTTP request", func(t *testing.T) {
		served, stand := serveRoutes(t, map[string][]standInAnswer{})
		run := runAgainst(t, served, "storage", "add", "hdfs://analytics/subpath")
		if run.exit != 2 {
			t.Fatalf("storage add hdfs://analytics/subpath = %+v, want exit 2", run)
		}
		if len(stand.sent) != 0 {
			t.Fatalf("storage add hdfs://analytics/subpath sent HTTP requests %+v, want none", stand.sent)
		}
	})

	t.Run("hdfs rejects bucket-only flags", func(t *testing.T) {
		a := &app{host: host{}}
		cmd := a.newStorageAdd()
		if err := cmd.Flags().Set("anonymous", "true"); err != nil {
			t.Fatal(err)
		}
		if _, err := storageAddRequest(a.host, cmd, "hdfs://analytics", storageAddFlags{}); err == nil {
			t.Fatal("hdfs unexpectedly accepted --anonymous")
		}
	})

	t.Run("import-only builds filesystem.external_uri and ignores VARVE_MACHINE", func(t *testing.T) {
		a := &app{host: host{env: func(k string) string {
			if k == "VARVE_MACHINE" {
				return "laptop"
			}
			return ""
		}}}
		cmd := a.newStorageAdd()
		if err := cmd.Flags().Set("import-only", "true"); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Flags().Set("slug", "dwd"); err != nil {
			t.Fatal(err)
		}
		given := storageAddFlags{slug: "dwd"}
		prepared, err := storageAddRequest(a.host, cmd, "https://opendata.dwd.de/", given)
		if err != nil {
			t.Fatalf("storageAddRequest(--import-only): %v", err)
		}
		body, protocol := prepared.body, prepared.protocolName
		if protocol != "external" || body.URI != nil || body.Filesystem == nil || body.Filesystem.ExternalURI == nil || *body.Filesystem.ExternalURI != "https://opendata.dwd.de/" {
			t.Fatalf("body = %+v, protocol = %q", body, protocol)
		}
		if body.Filesystem.MachineID != nil || body.Filesystem.Path != "" {
			t.Fatalf("external filesystem unexpectedly set machine/path: %+v", body.Filesystem)
		}
		if body.Slug == nil || *body.Slug != "dwd" {
			t.Fatalf("slug = %v, want dwd", body.Slug)
		}
	})

	t.Run("import-only rejects disk and reader flags", func(t *testing.T) {
		for _, tc := range []struct {
			flag string
			val  string
		}{
			{"machine", "laptop"},
			{"mount-only", "true"},
			{"write-marker", "true"},
			{"no-refresh", "true"},
			{"reader", "server"},
			{"anonymous", "true"},
		} {
			a := &app{host: host{}}
			cmd := a.newStorageAdd()
			if err := cmd.Flags().Set("import-only", "true"); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Flags().Set(tc.flag, tc.val); err != nil {
				t.Fatal(err)
			}
			if _, err := storageAddRequest(a.host, cmd, "https://opendata.dwd.de/", storageAddFlags{reader: tc.val}); err == nil {
				t.Errorf("--import-only unexpectedly accepted --%s", tc.flag)
			}
		}
	})
}
