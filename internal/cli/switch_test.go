// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

// TestSwitchTurnedOff checks that a switch typed =false sends what leaving
// it out sends: no marker written, no inventory taken out of use, nothing
// removed.
func TestSwitchTurnedOff(t *testing.T) {
	t.Run("storage add", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/storage": {refusal(400, "INVALID_REQUEST", `{}`)},
		})
		runAgainst(t, server, "storage", "add", nativeFixturePath("/mnt/work"), "--write-marker=false", "--mount-only=false", "--no-refresh=false", "--no-live-listing=false")
		sameWrites(t, stand, `POST /api/v1/storage {"kind":"filesystem","settings":{"path":`+nativeFixtureQuote(nativeFixturePath("/mnt/work"))+`}}`)
	})

	t.Run("storage add of a Bucket", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/storage": {refusal(400, "INVALID_REQUEST", `{}`)},
		})
		runAgainst(t, server, "storage", "add", "s3://archive", "--s3-region", "us-east-1", "--s3-path-style=false", "--live-listing=false")
		sameWrites(t, stand, `POST /api/v1/storage {"kind":"bucket","protocol":"s3","settings":{"bucket":"archive","region":"us-east-1"}}`)
	})

	t.Run("storage edit", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work":   {ok(standInWork)},
			"PATCH /api/v1/storage/work": {ok(standInWork)},
		})
		runAgainst(t, server, "storage", "edit", "work", "--slug", "work2", "--no-inventory=false", "--remove-s3-profile=false",
			"--remove-cloud-account=false", "--remove-gcs-location=false", "--remove-azure-pricing=false", "--no-live-listing=false").check(t, commandRun{stdout: "Updated work\n"})
		sameWrites(t, stand, `PATCH /api/v1/storage/work {"slug":"work2"}`)
	})

	t.Run("cloud-account edit", func(t *testing.T) {
		const account = `{"id": "ca_d6jc2s8fctc5g3p2m7g0", "slug": "lab-aws", "provider": "aws"}`
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/cloud-accounts/lab-aws":   {ok(account)},
			"PATCH /api/v1/cloud-accounts/lab-aws": {ok(account)},
		})
		runAgainst(t, server, "cloud-account", "edit", "lab-aws", "--name", "Lab", "--remove-s3-profile=false", "--remove-account-id=false")
		sameWrites(t, stand, `PATCH /api/v1/cloud-accounts/lab-aws {"name":"Lab"}`)
	})
}
