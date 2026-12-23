// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// TestOnlyAProviderRefusalFailsAResumableRun reads swath's reports of runs
// it marks resumable: the provider's refusal fails the listing, as the
// next attempt would meet it again, and any other fatal outcome, as an
// output that could not be written, leaves it interrupted.
func TestOnlyAProviderRefusalFailsAResumableRun(t *testing.T) {
	for _, test := range []struct {
		cause string
		want  storage.ListingOutcome
	}{
		{cause: "access_denied", want: storage.ListingOutcome{Failed: true, Reason: "access_denied"}},
		{cause: "auth", want: storage.ListingOutcome{Failed: true, Reason: "access_denied"}},
		{cause: "region_redirect", want: storage.ListingOutcome{Failed: true, Reason: "region_redirect"}},
		{cause: "not_found", want: storage.ListingOutcome{Failed: true, Reason: "not_found"}},
		{cause: "", want: storage.ListingOutcome{Interrupted: true, Reason: "unknown"}},
	} {
		t.Run(test.cause, func(t *testing.T) {
			home := t.TempDir()
			workspace, err := swathlist.OpenWorkspace(home, inventoriesFolder, "bk_test")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = workspace.Close() })
			files := workspace.Files("inv_test")

			report := `{"outcome": {"class": "fatal", "cause": "` + test.cause + `", "resumable": true, "error": "write part: input/output error"}}`
			if err := os.WriteFile(filepath.Join(home, inventoriesFolder, "bk_test", "inv_test.1.report.json"), []byte(report), 0o600); err != nil {
				t.Fatal(err)
			}

			got := workspaceEvidence{workspace: workspace, files: files}.Outcome(1)
			if got == nil || *got != test.want {
				t.Fatalf("Outcome = %+v, want %+v", got, test.want)
			}
		})
	}
}
