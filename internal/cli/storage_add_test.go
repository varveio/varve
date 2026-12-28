// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestStorageAddOperand(t *testing.T) {
	cases := []struct {
		word    string
		form    addForm
		bucket  string
		mistake string
	}{
		{word: "s3://example-archive", form: "s3://", bucket: "example-archive"},
		{word: "s3://example-archive/", form: "s3://", bucket: "example-archive"},
		{word: "s3://example-archive/atlas", form: "s3://", mistake: "s3://example-archive/atlas names a key; the Bucket's URI is s3://example-archive"},
		{word: "gs://example-results", form: "gs://", bucket: "example-results"},
		{word: "az://mediastore/images", form: "az://", bucket: "mediastore/images"},
		{word: "az://mediastore/images/", form: "az://", bucket: "mediastore/images"},
		{word: "az://mediastore/images/2026", form: "az://", mistake: "az://mediastore/images/2026 names a key; the Bucket's URI is az://mediastore/images"},
		{word: "vercel://store_a1B2c3D4", form: "vercel://", bucket: "store_a1B2c3D4"},
		{word: "vercel://store_a1B2c3D4/2026", form: "vercel://", mistake: "vercel://store_a1B2c3D4/2026 names a key; the Bucket's URI is vercel://store_a1B2c3D4"},
		{word: "t3://example-tigris", form: "t3://", bucket: "example-tigris"},
		{word: "t3://example-tigris/atlas", form: "t3://", mistake: "t3://example-tigris/atlas names a key; the Bucket's URI is t3://example-tigris"},
		{word: "tigris://example-tigris", form: "tigris://", bucket: "example-tigris"},
		{word: "b2://example-b2", form: "b2://", bucket: "example-b2"},
		{word: "r2://example-r2", form: "r2://", bucket: "example-r2"},
		{word: "file:///mnt/work", form: addPath},
		{word: "lab", form: addPath},
	}

	for _, c := range cases {
		form := storageAddForm(c.word)
		if form != c.form {
			t.Errorf("storageAddForm(%q) = %q, want %q", c.word, form, c.form)
		}
		if form == addPath {
			continue
		}

		rawScheme := strings.TrimSuffix(string(form), "://")
		protocol, ok := storage.ProtocolOfScheme(rawScheme)
		if !ok {
			protocol, _, _ = storage.ProtocolOfAlias(rawScheme)
		}
		bucket, err := uriBucket(c.word, string(form), len(protocol.Address))
		switch {
		case c.mistake != "" && (err == nil || err.Error() != c.mistake):
			t.Errorf("uriBucket(%q) error = %v, want %q", c.word, err, c.mistake)
		case c.mistake == "" && (err != nil || bucket != c.bucket):
			t.Errorf("uriBucket(%q) = %q, %v, want %q", c.word, bucket, err, c.bucket)
		}
	}
}

func TestStorageAddMountAndRegistrationReceipts(t *testing.T) {
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()
	shown := disk.Path
	shownURI := locator
	child := "devbox:" + filepath.Join(disk.Path, "atlas")

	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	cases := []struct {
		name, mount, word, path, want, address, shownPath, uri string
		listFails                                              bool
	}{
		{"mount", disk.Path, locator + "/atlas", "atlas", "Added Filesystem devbox:" + shown + "\nRegistered " + child + "\n", "devbox:" + shown, shown, shownURI, false},
		{"space and tab", "/ work\tbench", "file:/// work\tbench/atlas", "atlas", "Added Filesystem devbox:/ work\\u{9}bench\nRegistered devbox:/\\u{20}work\\u{9}bench/atlas\n", "devbox:/ work\\u{9}bench", "/\\u{20}work\\u{9}bench", "file:///%20work%09bench", false},
		{"list failure", disk.Path, locator + "/atlas", "atlas", "Added Filesystem devbox:" + disk.Path + "\nRegistered " + id + ":atlas\n", "devbox:" + disk.Path, disk.Path, locator, true},
	}

	if nativeFixtureOnWindows() {
		const mount = `C:\work bench`
		const address = "devbox:" + mount
		cases[1].name = "space"
		cases[1].mount = mount
		cases[1].word = "file:///C:/work bench/atlas"
		cases[1].want = "Added Filesystem " + address + "\nRegistered " + address + `\atlas` + "\n"
		cases[1].address = address
		cases[1].shownPath = mount
		cases[1].uri = "file:///C:/work%20bench"
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			routes := unnamedRoutes(t, tc.mount)
			storage := routes["GET /api/v1/storage/"+id][0].body
			uri := tc.uri
			storage = strings.TrimSuffix(storage, "}") + ",\"uri\":" + strconv.Quote(uri) + "}"
			routes["POST /api/v1/storage"] = []standInAnswer{ok(`{"created":true,"storage":` + storage + `,"registration_result":{"created":true,"registration":{"path":` + strconv.Quote(tc.path) + `},"refresh":{"outcome":"skipped"}}}`)}
			if tc.listFails {
				routes["GET /api/v1/storage"] = []standInAnswer{refusal(http.StatusInternalServerError, "INTERNAL", `{}`)}
			}
			server, _ := serveRoutes(t, routes)

			got := runAgainst(t, server, "storage", "add", tc.word, "--no-refresh")
			headline, registration, _ := strings.Cut(tc.want, "\n")
			want := headline + "\n" + filesystemReceiptDetails(tc.address, "", tc.uri, "devbox (the server's machine)", tc.shownPath) + registration
			if got.exit != 0 || got.stdout != want || got.stderr != "" {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit 0, stdout %q, empty stderr", got.exit, got.stdout, got.stderr, want)
			}
		})
	}
}

// TestStorageAddReceiptIncludesVolumeID checks that the receipt of
// storage add is its first line, then the Filesystem's details as storage
// show prints them, its Volume ID line included.
func TestStorageAddReceiptIncludesVolumeID(t *testing.T) {
	disk := testtemp.NewDisk(t)
	slug := "work"
	storage := filesystemFixture(disk.Path, &slug)
	const uuid = "303fc42b-5361-4cd1-9fcc-0aaaf9d006ee"
	storage.Filesystem = &apiv1.FilesystemSettings{
		MachineID: fixtureMachineID,
		Path:      disk.Path,
		VolumeID:  &apiv1.FilesystemVolumeID{Kind: "fs_uuid", Value: uuid},
	}
	routes := filesystemRoutes(t, storage)
	routes["POST /api/v1/storage"] = []standInAnswer{
		fixtureAnswer(t, http.StatusCreated, apiv1.CreateStorageResult{Created: true, Storage: storage}),
	}
	server, _ := serveRoutes(t, routes)

	details := "Address:              work:\n" +
		"Slug:                 work\n" +
		"ID:                   fs_d6jc2s8fctc5g3p2m7g0\n" +
		"Kind:                 filesystem\n" +
		"URI:                  \n" +
		"Machine:              devbox (the server's machine)\n" +
		"Path:                 " + disk.Path + "\n" +
		"Volume ID:            fs_uuid " + uuid + "\n" +
		"Marker:               not required\n" +
		"Live listing:         off\n" +
		"Inventory retention:  two\n" +
		"Inventory:            none\n" +
		"Added:                0001-01-01 00:00 UTC\n" +
		"Updated:              0001-01-01 00:00 UTC\n"
	runAgainst(t, server, "storage", "add", disk.Address.String(), "--mount-only").check(t, commandRun{
		stdout: "Added Filesystem work\n" + details,
		stderr: "note: no paths registered yet\n  to take an inventory: varve inventory create work\n  to register a path: varve register <work:PATH>\n",
	})
	runAgainst(t, server, "storage", "show", storage.ID).check(t, commandRun{stdout: details})
}

func TestStorageAddSuppressesRegistrationStepsWhenMachineLookupFails(t *testing.T) {
	disk := testtemp.NewDisk(t)
	shown := disk.Path
	shownURI := ""

	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	mount := disk.Path
	routes := unnamedRoutes(t, mount)
	storage := routes["GET /api/v1/storage/"+id][0].body
	routes["POST /api/v1/storage"] = []standInAnswer{ok(`{"created":true,"storage":` + storage + `}`)}
	routes["GET /api/v1/machines/mch_d6jc2rofctc5g3p2m7f0"] = []standInAnswer{
		refusal(http.StatusInternalServerError, "INTERNAL", `{}`),
		ok(standInMachine),
	}
	server, _ := serveRoutes(t, routes)

	got := runAgainst(t, server, "storage", "add", disk.Address.String(), "--mount-only")
	if got.exit != 0 || got.stdout != "Added Filesystem "+id+"\n"+filesystemReceiptDetails("devbox:"+shown, "", shownURI, "devbox (the server's machine)", shown) {
		t.Fatalf("exit %d, stdout %q; want exit 0 and the Filesystem ID receipt", got.exit, got.stdout)
	}
	if want := "note: no paths registered yet\n"; got.stderr != want {
		t.Errorf("stderr = %q, want %q", got.stderr, want)
	}
}

func filesystemReceiptDetails(address, slug, uri, machine, path string) string {
	details := "Address:              " + address + "\n"
	if slug != "" {
		details += "Slug:                 " + slug + "\n"
	}
	return details +
		"ID:                   fs_d6jc2s8fctc5g3p2m7g0\n" +
		"Kind:                 filesystem\n" +
		"URI:                  " + uri + "\n" +
		"Machine:              " + machine + "\n" +
		"Path:                 " + path + "\n" +
		"Marker:               not required\n" +
		"Live listing:         off\n" +
		"Inventory retention:  two\n" +
		"Inventory:            none\n" +
		"Added:                0001-01-01 00:00 UTC\n" +
		"Updated:              0001-01-01 00:00 UTC\n"
}

func TestStorageAddBucketReceiptMasksEndpointAndEscapesDescription(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage": {ok(`{"created":true,"storage":{
			"id":"bk_d6jc2s8fctc5g3p2m7g0","slug":"archive","kind":"bucket","reader":"client","protocol":"s3","inventory_retention":"two",
			"uri":"s3://example-archive?sig=DEMO_TOKEN","description":"lab\u001b\t\u202e data",
			"options":{"region":"eu-west-1","endpoint_url":"http://s3.example.test?sig=DEMO_TOKEN"},
			"pricing":{"service":"aws-s3","price_basis":"assumed"}
		}}`)},
	})

	runAgainst(t, server, "storage", "add", "s3://example-archive", "--slug", "archive", "--s3-region", "eu-west-1").check(t, commandRun{
		stdout: "Added Bucket archive\n" +
			"Address:              archive:\n" +
			"Slug:                 archive\n" +
			"ID:                   bk_d6jc2s8fctc5g3p2m7g0\n" +
			"Kind:                 bucket\n" +
			"Protocol:             s3\n" +
			"URI:                  s3://example-archive?sig=DEMO_TOKEN\n" +
			"Description:          lab\\u{1B}\\u{9}\\u{202E} data\n" +
			"Live listing:         off\n" +
			"Inventory retention:  two\n" +
			"Inventory:            none\n" +
			"Cloud account:        none\n" +
			"Reader:               client\n" +
			"Endpoint URL:         http://s3.example.test[redacted]\n" +
			"Region:               eu-west-1\n" +
			"Cost estimate:        at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ\n" +
			"Added:                0001-01-01 00:00 UTC\n" +
			"Updated:              0001-01-01 00:00 UTC\n",
		stderr: "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n" +
			"  endpoint: http://s3.example.test[redacted]\n" +
			"note: no paths registered yet\n" +
			"  to take an inventory: varve inventory create archive\n" +
			"  to register a path: varve register <archive:PATH>\n",
	})
}

func TestStorageAddEmptyFolderStep(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	for _, tc := range []struct {
		name, bucket, firstStep string
		live, inUse             bool
	}{
		{"inventory", "example-archive", "  to see what is in it: varve ls archive:\n", true, true},
		{"live", "example-archive", "  to list this folder live: varve ls archive: --live\n", true, false},
		{"take inventory", "example-archive", "  to take an inventory: varve inventory create archive\n", false, false},
		{"directory bucket", "example-archive--zone--x-s3", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := folderNoteBucket(tc.bucket, tc.live, tc.inUse)
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"POST /api/v1/storage":                 {ok(`{"created":false,"storage":` + storage + `}`)},
				"GET /api/v1/storage/" + id + "/paths": {ok(noPaths)},
			})

			got := runAgainst(t, server, "storage", "add", "s3://"+tc.bucket, "--slug", "archive", "--s3-region", "eu-west-1")
			want := "note: no paths registered yet\n" + tc.firstStep + "  to register a path: varve register <archive:PATH>\n"
			if got.exit != 0 || got.stderr != want {
				t.Errorf("exit %d, stderr %q; want exit 0 and stderr %q", got.exit, got.stderr, want)
			}
		})
	}
}

func folderNoteBucket(bucket string, live, inUse bool) string {
	body := strings.TrimSuffix(standInArchive, "}") + `,"protocol":"s3","live_listing":` + strconv.FormatBool(live) +
		`,"uri":"s3://` + bucket + `","options":{"region":"eu-west-1"}`
	if inUse {
		body += `,"inventory_id":"` + standInInventoryID + `"`
	}

	return body + "}"
}

// TestStorageAddSends checks the request storage add sends for a Bucket:
// --s3-path-style sends path_style true, --no-s3-path-style false, and
// neither no member (cli.yaml, storage add); a URI is sent as typed, and
// one with no container is the operation's to refuse.
func TestStorageAddSends(t *testing.T) {
	for _, c := range []struct {
		args []string
		sent string
	}{
		{[]string{"s3://archive", "--s3-region", "us-east-1"}, `POST /api/v1/storage {"options":{"region":"us-east-1"},"uri":"s3://archive"}`},
		{[]string{"s3://archive", "--s3-region", "us-east-1", "--s3-path-style"}, `POST /api/v1/storage {"options":{"path_style":true,"region":"us-east-1"},"uri":"s3://archive"}`},
		{[]string{"s3://archive", "--s3-region", "us-east-1", "--no-s3-path-style"}, `POST /api/v1/storage {"options":{"path_style":false,"region":"us-east-1"},"uri":"s3://archive"}`},
		{[]string{"az://mediastore/images"}, `POST /api/v1/storage {"uri":"az://mediastore/images"}`},
		{[]string{"az://mediastore/images", "--azure-region", "eastus", "--azure-account-kind", "StorageV2", "--azure-redundancy", "LRS"}, `POST /api/v1/storage {"pricing_settings":{"account_kind":"StorageV2","redundancy":"LRS","region":"eastus"},"uri":"az://mediastore/images"}`},
		{[]string{"s3://archive", "--s3-region", "us-east-1", "--s3-requester-pays", "--s3-profile", "lab-read"}, `POST /api/v1/storage {"options":{"profile":"lab-read","region":"us-east-1","requester_pays":true},"uri":"s3://archive"}`},
		{[]string{"gs://results", "--gcs-billing-project", "lab-billing"}, `POST /api/v1/storage {"options":{"billing_project":"lab-billing"},"uri":"gs://results"}`},
		{[]string{"vercel://store_a1B2c3D4"}, `POST /api/v1/storage {"uri":"vercel://store_a1B2c3D4"}`},
		{[]string{"vercel://store_a1B2c3D4", "--vercel-token-env", "MEDIA_READ_WRITE_TOKEN"}, `POST /api/v1/storage {"options":{"token_env":"MEDIA_READ_WRITE_TOKEN"},"uri":"vercel://store_a1B2c3D4"}`},
		{[]string{"az://mediastore"}, `POST /api/v1/storage {"uri":"az://mediastore"}`},
	} {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/storage": {refusal(400, "INVALID_REQUEST", `{}`)},
		})
		runAgainst(t, server, append([]string{"storage", "add"}, c.args...)...)
		sameWrites(t, stand, c.sent)
	}
}

// TestStorageAddVercelBlob checks the CLI's request, show receipt, TSV list
// fields and refusal rendering for a Vercel Blob store against a stand-in
// server; the domain validation and persistence live in
// internal/storage/bucket_options_test.go (TestVercelBlobStoreIsAddedByItsDescription).
func TestStorageAddVercelBlob(t *testing.T) {
	const media = `{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"media","kind":"bucket","reader":"client","protocol":"vercel_blob","live_listing":true,"inventory_retention":"two","uri":"vercel://store_a1B2c3D4","options":{"token_env":"MEDIA_READ_WRITE_TOKEN"}}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage": {
			{http.StatusCreated, `{"created":true,"storage":` + media + `}`},
			{http.StatusBadRequest, `{"error":{"code":"INVALID_REQUEST","message":"\"vercel://bad\" must be vercel://STORE, and \"bad\" is not a valid store id","details":{"field":"uri"},"request_id":null}}`},
		},
		"GET /api/v1/storage/media": {ok(media)},
		"GET /api/v1/storage":       {ok(`{"items":[` + media + `],"total":1,"next_cursor":null}`)},
	})

	runAgainst(t, server, "storage", "add", "vercel://store_a1B2c3D4", "--slug", "media", "--vercel-token-env", "MEDIA_READ_WRITE_TOKEN").succeeds(t)

	shown := runAgainst(t, server, "storage", "show", "media").succeeds(t)
	for _, line := range []string{"Protocol: +vercel_blob", "URI: +vercel://store_a1B2c3D4", "Token variable: +MEDIA_READ_WRITE_TOKEN"} {
		if !regexp.MustCompile(`(?m)^` + line + `$`).MatchString(shown) {
			t.Errorf("storage show = %q, want a line %q", shown, line)
		}
	}
	const row = "vercel://store_a1B2c3D4\t{\"token_env\":\"MEDIA_READ_WRITE_TOKEN\"}\t\\N\n"
	if got := runAgainst(t, server, "storage", "list", "--fields", "uri,options,pricing_settings", "-o", "tsv", "--no-header").succeeds(t); got != row {
		t.Errorf("storage list = %q, want %q", got, row)
	}

	const refused = "error: \"vercel://bad\" must be vercel://STORE, and \"bad\" is not a valid store id\n"
	runAgainst(t, server, "storage", "add", "vercel://bad").check(t, commandRun{stderr: refused, exit: 1})
	sameWrites(t, stand,
		`POST /api/v1/storage {"options":{"token_env":"MEDIA_READ_WRITE_TOKEN"},"slug":"media","uri":"vercel://store_a1B2c3D4"}`,
		`POST /api/v1/storage {"uri":"vercel://bad"}`,
	)
}

// TestStorageAddLookupReceipts checks the request storage add sends with
// --lookup-location and its receipt, which prints the placement the server
// answers, looked up in place of the one typed, and "Location lookup
// skipped" when the answer says the lookup was skipped, under the
// placement typed. An anonymous
// Bucket at an http endpoint gets no note of the endpoint: no credentials
// are sent to it. Each Bucket is read on the client, so the note of its
// paths offers an inventory and no live read, which is refused.
func TestStorageAddLookupReceipts(t *testing.T) {
	const times = `"created_at":"2026-11-24T03:10:00.000000000Z","updated_at":"2026-11-24T03:12:00.000000000Z"`
	const added = "Added:                2026-11-24 03:10 UTC\nUpdated:              2026-11-24 03:12 UTC\n"
	noPaths := func(slug string) string {
		return "note: no paths registered yet\n  to take an inventory: varve inventory create " + slug + "\n  to register a path: varve register <" + slug + ":PATH>\n"
	}

	for _, c := range []struct {
		name   string
		args   []string
		sent   string
		answer string
		stdout string
	}{
		{
			name: "S3, anonymous",
			args: []string{"s3://archive", "--s3-region", "us-east-1", "--endpoint-url", "http://s3.lab.example", "--s3-path-style", "--anonymous", "--lookup-location"},
			sent: `POST /api/v1/storage {"anonymous":true,"lookup_location":true,"options":{"endpoint_url":"http://s3.lab.example","path_style":true,"region":"us-east-1"},"uri":"s3://archive"}`,
			answer: `{"created":true,"marker":null,"registration_result":null,"storage":{"anonymous":true,"id":"bk_d6jc2u0fctc5g3p2m7hg","inventory_retention":"two","kind":"bucket","reader":"client","live_listing":true,` +
				`"pricing":{"currency":"USD","dimensions":{},"price_basis":"assumed","rates_as_of":"2026-11-24","region":"us-east-1","service":"aws-s3"},"protocol":"s3",` +
				`"options":{"endpoint_url":"http://s3.lab.example","path_style":true,"region":"eu-west-1"},"slug":"archive","uri":"s3://archive",` + times + `}}`,
			stdout: "Added Bucket archive\n" +
				"Address:                archive:\n" +
				"Slug:                   archive\n" +
				"ID:                     bk_d6jc2u0fctc5g3p2m7hg\n" +
				"Kind:                   bucket\n" +
				"Protocol:               s3\n" +
				"URI:                    s3://archive\n" +
				"Live listing:           on\n" +
				"Inventory retention:    two\n" +
				"Inventory:              none\n" +
				"Cloud account:          none\n" +
				"Access:                 anonymous\n" +
				"Reader:                 client\n" +
				"Endpoint URL:           http://s3.lab.example\n" +
				"Path-style addressing:  yes\n" +
				"Region:                 eu-west-1\n" +
				"Cost estimate:          at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ\n" +
				strings.ReplaceAll(added, ":  ", ":    "),
		},
		{
			name: "GCS",
			args: []string{"gs://results", "--gcs-location", "eu", "--gcs-location-type", "multi-region", "--lookup-location"},
			sent: `POST /api/v1/storage {"lookup_location":true,"pricing_settings":{"location":"eu","location_type":"multi-region"},"uri":"gs://results"}`,
			answer: `{"created":true,"marker":null,"registration_result":null,"storage":{"anonymous":false,"id":"bk_d6jc2u0fctc5g3p2m7hg","inventory_retention":"two","kind":"bucket","reader":"client","live_listing":true,` +
				`"protocol":"gcs","options":{},"pricing_settings":{"location":"us","location_type":"multi-region"},"slug":"results","uri":"gs://results",` + times + `}}`,
			stdout: "Added Bucket results\n" +
				"Address:              results:\n" +
				"Slug:                 results\n" +
				"ID:                   bk_d6jc2u0fctc5g3p2m7hg\n" +
				"Kind:                 bucket\n" +
				"Protocol:             gcs\n" +
				"URI:                  gs://results\n" +
				"Live listing:         on\n" +
				"Inventory retention:  two\n" +
				"Inventory:            none\n" +
				"Cloud account:        none\n" +
				"Reader:               client\n" +
				"Location:             us (multi-region)\n" + added,
		},
		{
			name: "Azure, skipped",
			args: []string{"az://mediastore/media", "--lookup-location"},
			sent: `POST /api/v1/storage {"lookup_location":true,"uri":"az://mediastore/media"}`,
			answer: `{"created":true,"location_lookup_skipped":true,"marker":null,"registration_result":null,"storage":{"anonymous":false,"id":"bk_d6jc2u0fctc5g3p2m7hg","inventory_retention":"two","kind":"bucket","reader":"client","live_listing":true,` +
				`"protocol":"azure_blob","options":{},"slug":"media","uri":"az://mediastore/media",` + times + `}}`,
			stdout: "Added Bucket media\n" +
				"Address:              media:\n" +
				"Slug:                 media\n" +
				"ID:                   bk_d6jc2u0fctc5g3p2m7hg\n" +
				"Kind:                 bucket\n" +
				"Protocol:             azure_blob\n" +
				"URI:                  az://mediastore/media\n" +
				"Live listing:         on\n" +
				"Inventory retention:  two\n" +
				"Inventory:            none\n" +
				"Cloud account:        none\n" +
				"Reader:               client\n" + added +
				"Location lookup skipped\n",
		},
		{
			name: "Azure, skipped, with the placement typed",
			args: []string{"az://mediastore/media", "--azure-region", "eastus", "--azure-account-kind", "StorageV2", "--azure-redundancy", "LRS", "--lookup-location"},
			sent: `POST /api/v1/storage {"lookup_location":true,"pricing_settings":{"account_kind":"StorageV2","redundancy":"LRS","region":"eastus"},"uri":"az://mediastore/media"}`,
			answer: `{"created":true,"location_lookup_skipped":true,"marker":null,"registration_result":null,"storage":{"anonymous":false,"id":"bk_d6jc2u0fctc5g3p2m7hg","inventory_retention":"two","kind":"bucket","reader":"client","live_listing":true,` +
				`"protocol":"azure_blob","options":{},"pricing_settings":{"account_kind":"StorageV2","redundancy":"LRS","region":"eastus"},"slug":"media","uri":"az://mediastore/media",` + times + `}}`,
			stdout: "Added Bucket media\n" +
				"Address:              media:\n" +
				"Slug:                 media\n" +
				"ID:                   bk_d6jc2u0fctc5g3p2m7hg\n" +
				"Kind:                 bucket\n" +
				"Protocol:             azure_blob\n" +
				"URI:                  az://mediastore/media\n" +
				"Live listing:         on\n" +
				"Inventory retention:  two\n" +
				"Inventory:            none\n" +
				"Cloud account:        none\n" +
				"Reader:               client\n" +
				"Region:               eastus\n" +
				"Account kind:         StorageV2\n" +
				"Redundancy:           LRS\n" + added +
				"Location lookup skipped\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{"POST /api/v1/storage": {{http.StatusCreated, c.answer}}})
			got := runAgainst(t, server, append([]string{"storage", "add"}, c.args...)...)
			slug, _, _ := strings.Cut(strings.TrimPrefix(c.stdout, "Added Bucket "), "\n")
			got.check(t, commandRun{stdout: c.stdout, stderr: noPaths(slug)})
			sameWrites(t, stand, c.sent)
		})
	}
}

// TestStorageAddAliasExpansionAndDiscovery checks that storage add expands
// offline aliases (t3://, tigris://, b2:// with --s3-region) and resolves
// reader-side aliases (r2:// via CLOUDFLARE_ACCOUNT_ID or AWS profile, b2://
// via AWS profile) before sending canonical s3:// requests to the server.
func TestStorageAddAliasExpansionAndDiscovery(t *testing.T) {
	const accountID = "0123456789abcdef0123456789abcdef"
	const r2Endpoint = "https://" + accountID + ".r2.cloudflarestorage.com"
	const b2Endpoint = "https://s3.us-west-004.backblazeb2.com"
	const okAnswer = `{"created":true,"marker":null,"registration_result":null,"storage":{"anonymous":false,"id":"bk_d6jc2u0fctc5g3p2m7hg","inventory_retention":"two","kind":"bucket","reader":"server","live_listing":true,"protocol":"s3","options":{"endpoint_url":"https://t3.storage.dev","path_style":false,"region":"auto"},"slug":"logs","uri":"s3://logs","created_at":"0001-01-01T00:00:00Z","updated_at":"0001-01-01T00:00:00Z"}}`

	configFile := filepath.Join(t.TempDir(), "aws-config")
	configText := "[profile r2prof]\nendpoint_url = " + r2Endpoint + "\n[profile b2prof]\nendpoint_url = " + b2Endpoint + "\n"
	if err := os.WriteFile(configFile, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
		sent string
	}{
		{
			name: "t3 static defaults",
			args: []string{"t3://logs"},
			sent: `POST /api/v1/storage {"options":{"endpoint_url":"https://t3.storage.dev","path_style":false,"region":"auto"},"uri":"s3://logs"}`,
		},
		{
			name: "tigris static defaults",
			args: []string{"tigris://logs"},
			sent: `POST /api/v1/storage {"options":{"endpoint_url":"https://t3.storage.dev","path_style":false,"region":"auto"},"uri":"s3://logs"}`,
		},
		{
			name: "t3 preserves caller path-style override",
			args: []string{"t3://logs", "--s3-path-style"},
			sent: `POST /api/v1/storage {"options":{"endpoint_url":"https://t3.storage.dev","path_style":true,"region":"auto"},"uri":"s3://logs"}`,
		},
		{
			name: "b2 offline with --s3-region",
			args: []string{"b2://logs", "--s3-region", "us-east-005"},
			sent: `POST /api/v1/storage {"options":{"endpoint_url":"https://s3.us-east-005.backblazeb2.com","region":"us-east-005"},"uri":"s3://logs"}`,
		},
		{
			name: "r2 reader discovery via CLOUDFLARE_ACCOUNT_ID",
			env:  map[string]string{"CLOUDFLARE_ACCOUNT_ID": accountID},
			args: []string{"r2://logs"},
			sent: `POST /api/v1/storage {"options":{"endpoint_url":"` + r2Endpoint + `","region":"auto"},"uri":"s3://logs"}`,
		},
		{
			name: "r2 reader discovery via AWS profile",
			env:  map[string]string{"AWS_CONFIG_FILE": configFile},
			args: []string{"r2://logs", "--s3-profile", "r2prof"},
			sent: `POST /api/v1/storage {"options":{"endpoint_url":"` + r2Endpoint + `","profile":"r2prof","region":"auto"},"uri":"s3://logs"}`,
		},
		{
			name: "b2 reader discovery via AWS profile",
			env:  map[string]string{"AWS_CONFIG_FILE": configFile},
			args: []string{"b2://logs", "--s3-profile", "b2prof"},
			sent: `POST /api/v1/storage {"options":{"endpoint_url":"` + b2Endpoint + `","profile":"b2prof","region":"us-west-004"},"uri":"s3://logs"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
			t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "empty-config"))
			t.Setenv("AWS_ENDPOINT_URL", "")
			t.Setenv("AWS_ENDPOINT_URL_S3", "")
			t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "")
			t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			server, stand := serveRoutes(t, map[string][]standInAnswer{"POST /api/v1/storage": {{http.StatusCreated, okAnswer}}})
			got := runAgainst(t, server, append([]string{"storage", "add"}, tc.args...)...)
			if got.exit != 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
			}
			sameWrites(t, stand, tc.sent)
		})
	}

	// Refusals: conflicting options or wrong protocol flags fail before contacting the server.
	server, stand := serveRoutes(t, map[string][]standInAnswer{})
	for _, args := range [][]string{
		{"t3://logs", "--endpoint-url", "https://evil.example"},
		{"t3://logs", "--gcs-billing-project", "proj"},
		{"t3://logs", "--mount-only"},
		{"b2://logs", "--s3-region", "not-b2"},
	} {
		if got := runAgainst(t, server, append([]string{"storage", "add"}, args...)...); got.exit != exitUsage {
			t.Errorf("%v: exit %d, stderr %q; want exit %d", args, got.exit, got.stderr, exitUsage)
		}
	}
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "empty-config"))
	t.Setenv("AWS_ENDPOINT_URL", "")
	t.Setenv("AWS_ENDPOINT_URL_S3", "")
	t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	if got := runAgainst(t, server, "storage", "add", "r2://logs"); got.exit != exitFailure {
		t.Errorf("r2://logs without CLOUDFLARE_ACCOUNT_ID: exit %d, stderr %q; want exit %d", got.exit, got.stderr, exitFailure)
	}
	sameWrites(t, stand)
}
