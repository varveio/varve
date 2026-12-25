// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

func TestStorageAddOperand(t *testing.T) {
	cases := []struct {
		word    string
		form    addForm
		bucket  string
		mistake string
	}{
		{word: "s3://example-archive", form: addS3, bucket: "example-archive"},
		{word: "s3://example-archive/", form: addS3, bucket: "example-archive"},
		{word: "s3://example-archive/atlas", form: addS3, mistake: "s3://example-archive/atlas names a key; a Bucket is added by s3://example-archive"},
		{word: "gs://example-results", form: addGCS, bucket: "example-results"},
		{word: "az://mediastore/images", form: addAzure, bucket: "mediastore/images"},
		{word: "az://mediastore/images/", form: addAzure, bucket: "mediastore/images"},
		{word: "az://mediastore/images/2026", form: addAzure, mistake: "az://mediastore/images/2026 names a key; a Bucket is added by az://mediastore/images"},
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

		parts := 1
		if form == addAzure {
			parts = 2
		}
		bucket, err := uriBucket(c.word, string(form), parts)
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
	storage.Settings = filesystemSettingsFixture(apiv1.FilesystemSettings{
		MachineID: fixtureMachineID,
		Path:      disk.Path,
		VolumeID:  &apiv1.FilesystemVolumeID{Kind: "fs_uuid", Value: uuid},
	})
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
			"settings":{"region":"eu-west-1","endpoint_url":"http://s3.example.test?sig=DEMO_TOKEN"},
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
			"Region:               eu-west-1\n" +
			"Endpoint:             http://s3.example.test[redacted]\n" +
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
		`,"settings":{"bucket":"` + bucket + `","region":"eu-west-1"}`
	if inUse {
		body += `,"inventory_id":"` + standInInventoryID + `"`
	}

	return body + "}"
}

// TestStorageAddSends checks the request storage add sends for a Bucket:
// --s3-path-style sends path_style true, --no-s3-path-style false, and
// neither no member (cli.yaml, storage add); an Azure URI's account and
// container are its two settings members, and a container left out is sent
// empty, for the operation to refuse.
func TestStorageAddSends(t *testing.T) {
	for _, c := range []struct {
		args []string
		sent string
	}{
		{[]string{"s3://archive", "--s3-region", "us-east-1"}, `POST /api/v1/storage {"kind":"bucket","protocol":"s3","settings":{"bucket":"archive","region":"us-east-1"}}`},
		{[]string{"s3://archive", "--s3-region", "us-east-1", "--s3-path-style"}, `POST /api/v1/storage {"kind":"bucket","protocol":"s3","settings":{"bucket":"archive","path_style":true,"region":"us-east-1"}}`},
		{[]string{"s3://archive", "--s3-region", "us-east-1", "--no-s3-path-style"}, `POST /api/v1/storage {"kind":"bucket","protocol":"s3","settings":{"bucket":"archive","path_style":false,"region":"us-east-1"}}`},
		{[]string{"az://mediastore/images"}, `POST /api/v1/storage {"kind":"bucket","protocol":"azure_blob","settings":{"container":"images","storage_account":"mediastore"}}`},
		{[]string{"az://mediastore/images", "--azure-region", "eastus", "--azure-account-kind", "StorageV2", "--azure-redundancy", "LRS"}, `POST /api/v1/storage {"kind":"bucket","protocol":"azure_blob","settings":{"account_kind":"StorageV2","container":"images","redundancy":"LRS","region":"eastus","storage_account":"mediastore"}}`},
		{[]string{"az://mediastore"}, `POST /api/v1/storage {"kind":"bucket","protocol":"azure_blob","settings":{"container":"","storage_account":"mediastore"}}`},
	} {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/storage": {refusal(400, "INVALID_REQUEST", `{}`)},
		})
		runAgainst(t, server, append([]string{"storage", "add"}, c.args...)...)
		sameWrites(t, stand, c.sent)
	}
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
			sent: `POST /api/v1/storage {"anonymous":true,"kind":"bucket","lookup_location":true,"protocol":"s3","settings":{"bucket":"archive","endpoint_url":"http://s3.lab.example","path_style":true,"region":"us-east-1"}}`,
			answer: `{"created":true,"marker":null,"registration_result":null,"storage":{"anonymous":true,"id":"bk_d6jc2u0fctc5g3p2m7hg","inventory_retention":"two","kind":"bucket","reader":"client","live_listing":true,` +
				`"pricing":{"currency":"USD","dimensions":{},"price_basis":"assumed","rates_as_of":"2026-11-24","region":"us-east-1","service":"aws-s3"},"protocol":"s3",` +
				`"settings":{"bucket":"archive","endpoint_url":"http://s3.lab.example","path_style":true,"profile":null,"region":"eu-west-1"},"slug":"archive","uri":"s3://archive",` + times + `}}`,
			stdout: "Added Bucket archive\n" +
				"Address:              archive:\n" +
				"Slug:                 archive\n" +
				"ID:                   bk_d6jc2u0fctc5g3p2m7hg\n" +
				"Kind:                 bucket\n" +
				"Protocol:             s3\n" +
				"URI:                  s3://archive\n" +
				"Live listing:         on\n" +
				"Inventory retention:  two\n" +
				"Inventory:            none\n" +
				"Cloud account:        none\n" +
				"Access:               anonymous\n" +
				"Reader:               client\n" +
				"Region:               eu-west-1\n" +
				"Endpoint:             http://s3.lab.example\n" +
				"Cost estimate:        at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ\n" +
				"Path style:           yes\n" + added,
		},
		{
			name: "GCS",
			args: []string{"gs://results", "--gcs-location", "eu", "--gcs-location-type", "multi-region", "--lookup-location"},
			sent: `POST /api/v1/storage {"kind":"bucket","lookup_location":true,"protocol":"gcs","settings":{"bucket":"results","location":"eu","location_type":"multi-region"}}`,
			answer: `{"created":true,"marker":null,"registration_result":null,"storage":{"anonymous":false,"id":"bk_d6jc2u0fctc5g3p2m7hg","inventory_retention":"two","kind":"bucket","reader":"client","live_listing":true,` +
				`"protocol":"gcs","settings":{"bucket":"results","data_locations":null,"location":"us","location_type":"multi-region"},"slug":"results","uri":"gs://results",` + times + `}}`,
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
			sent: `POST /api/v1/storage {"kind":"bucket","lookup_location":true,"protocol":"azure_blob","settings":{"container":"media","storage_account":"mediastore"}}`,
			answer: `{"created":true,"location_lookup_skipped":true,"marker":null,"registration_result":null,"storage":{"anonymous":false,"id":"bk_d6jc2u0fctc5g3p2m7hg","inventory_retention":"two","kind":"bucket","reader":"client","live_listing":true,` +
				`"protocol":"azure_blob","settings":{"account_kind":null,"container":"media","redundancy":null,"region":null,"storage_account":"mediastore"},"slug":"media","uri":"az://mediastore/media",` + times + `}}`,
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
			sent: `POST /api/v1/storage {"kind":"bucket","lookup_location":true,"protocol":"azure_blob","settings":{"account_kind":"StorageV2","container":"media","redundancy":"LRS","region":"eastus","storage_account":"mediastore"}}`,
			answer: `{"created":true,"location_lookup_skipped":true,"marker":null,"registration_result":null,"storage":{"anonymous":false,"id":"bk_d6jc2u0fctc5g3p2m7hg","inventory_retention":"two","kind":"bucket","reader":"client","live_listing":true,` +
				`"protocol":"azure_blob","settings":{"account_kind":"StorageV2","container":"media","redundancy":"LRS","region":"eastus","storage_account":"mediastore"},"slug":"media","uri":"az://mediastore/media",` + times + `}}`,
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

// TestStorageAddLookupSkippedForAzure checks the server's answer through
// the local client: an Azure container has no location the server looks
// up, so storage add --lookup-location says the lookup was skipped, and
// without the flag says nothing of it. The rule is internal/storage's
// (AddBucketWithReceipt), whose tests do not hold it yet.
func TestStorageAddLookupSkippedForAzure(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	for _, lookup := range []bool{false, true} {
		args := []string{"storage", "add", "az://mediastore/media"}
		if lookup {
			args = append(args, "--lookup-location")
		}
		stdout := newTestRecord(t).must(t, args...)
		if skipped := strings.HasSuffix(stdout, "\nLocation lookup skipped\n"); skipped != lookup {
			t.Errorf("%v: stdout %q; want the lookup skipped: %t", args, stdout, lookup)
		}
	}
}
