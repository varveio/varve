// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestStorageEditNoInventory checks that --no-inventory sends
// inventory_id null and nothing else. updateStorage answers 501 for
// inventory_id on the server today, so the test is against a stand-in.
func TestStorageEditNoInventory(t *testing.T) {
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/work":   {ok(standInWork)},
		"PATCH /api/v1/storage/work": {ok(standInWork)},
	})

	runAgainst(t, server, "storage", "edit", "work", "--no-inventory").check(t, commandRun{stdout: "Updated work\n"})
	sameWrites(t, stand, `PATCH /api/v1/storage/work {"inventory_id":null}`)
}

// TestEmptyPath checks that an empty PATH, a URI of a Bucket's scheme, and
// a file:// URI that names no absolute path, are refused before any
// request rather than read as the working directory.
func TestEmptyPath(t *testing.T) {
	cases := []struct {
		args    []string
		mistake string
	}{
		{[]string{"storage", "add", ""}, `"" is not a PATH`},
		{[]string{"storage", "add", "file://"}, `"file://" is not a PATH: a file:// URI names an absolute path, file:///…`},
		{[]string{"storage", "add", "file://work"}, `"file://work" is not a PATH: a file:// URI names an absolute path, file:///…`},
		{[]string{"storage", "edit", "work", "--path", ""}, `"" is not a PATH`},
		{[]string{"storage", "edit", "work", "--path", "s3://x"}, `"s3://x" is not a PATH`},
		{[]string{"storage", "edit", "work", "--path", "gs://x/y"}, `"gs://x/y" is not a PATH`},
		{[]string{"storage", "edit", "work", "--path", "az://u:SECRET@x"}, `"az://[redacted]@x" is not a PATH`},
		{[]string{"inventory", "import", "work", ""}, `"" is not a LOCATION`},
		{[]string{"inventory", "import", "work", "file://"}, `"file://" is not a LOCATION: a file:// URI names an absolute path, file:///…`},
	}

	for _, c := range cases {
		t.Run(c.args[1]+" "+c.args[len(c.args)-1], func(t *testing.T) {
			server, stand := serveRoutes(t, nil)
			runAgainst(t, server, c.args...).check(t, commandRun{
				stderr: "error: " + c.mistake + "\n  see: varve " + c.args[0] + " " + c.args[1] + " --help\n",
				exit:   2,
			})
			if len(stand.sent) != 0 {
				t.Errorf("sent %v, want no request", stand.sent)
			}
		})
	}
}

// TestStorageEditRegionShape checks that --s3-region for an S3 Bucket with no
// endpoint is refused, exit 2 and with nothing written, when it is not
// shaped like an AWS region, and that a Bucket at an endpoint takes any
// region.
func TestStorageEditRegionShape(t *testing.T) {
	const (
		atAWS      = `{"id": "bk_d6jc2s8fctc5g3p2m7h0", "slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "archive", "region": "us-east-1", "endpoint_url": null, "path_style": false, "profile": null}}`
		atEndpoint = `{"id": "bk_d6jc2s8fctc5g3p2m7h0", "slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "archive", "region": "garage", "endpoint_url": "https://garage.example", "path_style": true, "profile": null}}`
	)

	for _, region := range []string{"us-east1", "useast-1"} {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive": {ok(atAWS)},
		})
		runAgainst(t, server, "storage", "edit", "archive", "--s3-region", region).check(t, commandRun{
			stderr: "error: --s3-region needs an AWS region such as us-east-1, got \"" + region + "\"\n  see: varve storage edit --help\n",
			exit:   2,
		})
		sameWrites(t, stand)
	}

	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":   {ok(atEndpoint)},
		"PATCH /api/v1/storage/archive": {ok(atEndpoint)},
	})
	runAgainst(t, server, "storage", "edit", "archive", "--s3-region", "garage-west").check(t, commandRun{stdout: "Updated archive\n"})
	sameWrites(t, stand, `PATCH /api/v1/storage/archive {"kind":"bucket","protocol":"s3","settings":{"region":"garage-west"}}`)
}

// TestStorageEditRejectsMixedSettings checks that two selectors sharing the
// same settings key are rejected without a request.
func TestStorageEditRejectsMixedSettings(t *testing.T) {
	server, stand := serveRoutes(t, nil)
	got := runAgainst(t, server, "storage", "edit", "archive", "--s3-region", "us-east-1", "--azure-region", "eastus", "-o", "json")

	var failure apiv1.Error
	if err := json.Unmarshal([]byte(got.stderr), &failure); err != nil || failure.Error.Code != "INVALID_REQUEST" || got.exit != 1 || got.stdout != "" {
		t.Errorf("storage edit = %+v, want INVALID_REQUEST and exit 1", got)
	}
	if len(stand.sent) != 0 {
		t.Errorf("sent %v, want no request", stand.sent)
	}
}

// TestEditRefusesTextNotUTF8 checks that a --description or --tag that is
// not UTF-8, which JSON would change on the wire, is refused before any
// request by edit of a storage, a machine and a cloud account.
func TestEditRefusesTextNotUTF8(t *testing.T) {
	cases := []struct {
		args    []string
		mistake string
	}{
		{[]string{"storage", "edit", "work", "-d", "caf\xe9"}, `--description needs TEXT, got "caf\xe9"`},
		{[]string{"machine", "edit", "lab", "--tag", "k=\xff"}, `--tag needs KEY=VALUE, got "k=\xff"`},
		{[]string{"cloud-account", "edit", "prod", "-d", "\xff"}, `--description needs TEXT, got "\xff"`},
	}

	for _, c := range cases {
		t.Run(c.args[0], func(t *testing.T) {
			server, stand := serveRoutes(t, nil)
			runAgainst(t, server, c.args...).check(t, commandRun{
				stderr: "error: " + c.mistake + "\n  see: varve " + c.args[0] + " edit --help\n",
				exit:   2,
			})
			if len(stand.sent) != 0 {
				t.Errorf("sent %v, want no request", stand.sent)
			}
		})
	}
}

func TestStorageEditAllContainers(t *testing.T) {
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"PATCH /api/v1/storage/images": {ok(parityBucket)},
	})

	runAgainst(t, server, "storage", "edit", "images", "--all-containers").check(t, commandRun{
		stdout: "Updated images\nRegion, account kind and redundancy written to every container of mediastore\n",
	})
	sameWrites(t, stand, "PATCH /api/v1/storage/images?all_containers=true {}")
}

func TestStorageEditAllContainersRefusal(t *testing.T) {
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"PATCH /api/v1/storage/work": {refusal(400, "INVALID_REQUEST", `{"field":"all_containers"}`)},
	})

	runAgainst(t, server, "storage", "edit", "work", "--all-containers").check(t, commandRun{
		stderr: "error: the server's own words\n",
		exit:   1,
	})
	sameWrites(t, stand, "PATCH /api/v1/storage/work?all_containers=true {}")
}
