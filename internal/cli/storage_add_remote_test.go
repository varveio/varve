// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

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
		body, protocol, _, err := storageAddRequest(a.host, cmd, "hdfs://analytics", given)
		if err != nil {
			t.Fatalf("storageAddRequest(hdfs): %v", err)
		}
		if protocol != "hdfs" || body.URI == nil || *body.URI != "hdfs://analytics" || body.Filesystem != nil {
			t.Fatalf("body = %+v, protocol = %q", body, protocol)
		}
		if body.Reader == nil || *body.Reader != apiv1.BucketReaderServer {
			t.Fatalf("reader = %v, want server", body.Reader)
		}
		if body.Slug == nil || *body.Slug != "analytics" {
			t.Fatalf("slug = %v, want analytics", body.Slug)
		}
	})

	t.Run("hdfs rejects bucket-only flags", func(t *testing.T) {
		for _, flag := range []string{"anonymous", "lookup-location", "mount-only", "write-marker"} {
			a := &app{host: host{}}
			cmd := a.newStorageAdd()
			if err := cmd.Flags().Set(flag, "true"); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := storageAddRequest(a.host, cmd, "hdfs://analytics", storageAddFlags{}); err == nil {
				t.Errorf("hdfs:// unexpectedly accepted --%s", flag)
			}
		}
	})

	t.Run("external builds filesystem.uri and ignores VARVE_MACHINE", func(t *testing.T) {
		a := &app{host: host{env: func(name string) string {
			if name == "VARVE_MACHINE" {
				return "otherbox"
			}
			return ""
		}}}
		cmd := a.newStorageAdd()
		if err := cmd.Flags().Set("external", "true"); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Flags().Set("slug", "dwd"); err != nil {
			t.Fatal(err)
		}
		given := storageAddFlags{slug: "dwd"}
		body, protocol, _, err := storageAddRequest(a.host, cmd, "https://opendata.dwd.de/", given)
		if err != nil {
			t.Fatalf("storageAddRequest(--external): %v", err)
		}
		if protocol != "external" || body.URI != nil || body.Filesystem == nil || body.Filesystem.URI == nil || *body.Filesystem.URI != "https://opendata.dwd.de/" {
			t.Fatalf("body = %+v, protocol = %q", body, protocol)
		}
		machine, err := a.diskMachine(cmd, body.Filesystem != nil && body.Filesystem.URI == nil, given.machine)
		if err != nil || machine != "" {
			t.Fatalf("diskMachine for --external = (%q, %v), want empty (VARVE_MACHINE ignored)", machine, err)
		}
	})

	t.Run("external rejects disk and reader flags", func(t *testing.T) {
		for _, tc := range []struct{ flag, val string }{
			{"mount-only", "true"},
			{"write-marker", "true"},
			{"no-refresh", "true"},
			{"reader", "server"},
			{"anonymous", "true"},
		} {
			a := &app{host: host{}}
			cmd := a.newStorageAdd()
			if err := cmd.Flags().Set("external", "true"); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Flags().Set(tc.flag, tc.val); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := storageAddRequest(a.host, cmd, "https://opendata.dwd.de/", storageAddFlags{reader: tc.val}); err == nil {
				t.Errorf("--external unexpectedly accepted --%s", tc.flag)
			}
		}
	})
}
