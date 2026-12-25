// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

// TestStorageEdit checks the patch storage edit sends and what it prints
// of the answer: --no-inventory sends inventory_id null and nothing else
// (updateStorage answers 501 for it on the server today, so only a
// stand-in answers), --no-live-listing sends live_listing false and
// nothing else, --s3-region of a Bucket at an endpoint takes a region
// of any shape, and --all-containers is a query parameter whose refusal is
// the server's.
func TestStorageEdit(t *testing.T) {
	const atEndpoint = `{"id": "bk_d6jc2s8fctc5g3p2m7h0", "slug": "archive", "kind": "bucket", "reader": "client", "protocol": "s3", "uri": "s3://archive", "options": {"region": "garage", "endpoint_url": "https://garage.example", "path_style": true}}`
	const gcsResults = `{"id": "bk_d6jc2s8fctc5g3p2m7j0", "slug": "results", "kind": "bucket", "reader": "client", "protocol": "gcs", "uri": "gs://results", "options": {}}`

	for _, c := range []struct {
		name   string
		args   []string
		routes map[string][]standInAnswer
		want   commandRun
		write  string
	}{
		{
			name: "--no-inventory",
			args: []string{"storage", "edit", "work", "--no-inventory"},
			routes: map[string][]standInAnswer{
				"GET /api/v1/storage/work":   {ok(standInWork)},
				"PATCH /api/v1/storage/work": {ok(standInWork)},
			},
			want:  commandRun{stdout: "Updated work\n"},
			write: `PATCH /api/v1/storage/work {"inventory_id":null}`,
		},
		{
			name: "--no-live-listing",
			args: []string{"storage", "edit", "work", "--no-live-listing"},
			routes: map[string][]standInAnswer{
				"GET /api/v1/storage/work":   {ok(standInWork)},
				"PATCH /api/v1/storage/work": {ok(standInWork)},
			},
			want:  commandRun{stdout: "Updated work\n"},
			write: `PATCH /api/v1/storage/work {"live_listing":false}`,
		},
		{
			name: "--s3-region of a Bucket at an endpoint",
			args: []string{"storage", "edit", "archive", "--s3-region", "garage-west"},
			routes: map[string][]standInAnswer{
				"GET /api/v1/storage/archive":   {ok(atEndpoint)},
				"PATCH /api/v1/storage/archive": {ok(atEndpoint)},
			},
			want:  commandRun{stdout: "Updated archive\n"},
			write: `PATCH /api/v1/storage/archive {"options":{"region":"garage-west"}}`,
		},
		{
			name: "options set, turned off and removed",
			args: []string{"storage", "edit", "archive", "--s3-requester-pays", "--no-s3-path-style", "--remove-s3-profile"},
			routes: map[string][]standInAnswer{
				"GET /api/v1/storage/archive":   {ok(atEndpoint)},
				"PATCH /api/v1/storage/archive": {ok(atEndpoint)},
			},
			want:  commandRun{stdout: "Updated archive\n"},
			write: `PATCH /api/v1/storage/archive {"options":{"path_style":false,"profile":null,"requester_pays":true}}`,
		},
		{
			name:   "--remove-gcs-location",
			args:   []string{"storage", "edit", "results", "--remove-gcs-location", "--remove-gcs-billing-project"},
			routes: map[string][]standInAnswer{"PATCH /api/v1/storage/results": {ok(gcsResults)}},
			want:   commandRun{stdout: "Updated results\n"},
			write:  `PATCH /api/v1/storage/results {"options":{"billing_project":null},"pricing_settings":{"data_locations":null,"location":null,"location_type":null}}`,
		},
		{
			name:   "--all-containers",
			args:   []string{"storage", "edit", "images", "--all-containers"},
			routes: map[string][]standInAnswer{"PATCH /api/v1/storage/images": {ok(parityBucket)}},
			want:   commandRun{stdout: "Updated images\nRegion, account kind and redundancy written to every container of mediastore\n"},
			write:  "PATCH /api/v1/storage/images?all_containers=true {}",
		},
		{
			name:   "--all-containers refused",
			args:   []string{"storage", "edit", "work", "--all-containers"},
			routes: map[string][]standInAnswer{"PATCH /api/v1/storage/work": {refusal(400, "INVALID_REQUEST", `{"field":"all_containers"}`)}},
			want:   commandRun{stderr: "error: the server's own words\n", exit: 1},
			write:  "PATCH /api/v1/storage/work?all_containers=true {}",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, c.routes)
			runAgainst(t, server, c.args...).check(t, c.want)
			sameWrites(t, stand, c.write)
		})
	}
}
