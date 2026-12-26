// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

// TestStorageListWide checks the wide headings, provider
// and Filesystem details, and redaction of endpoint secrets.
func TestStorageListWide(t *testing.T) {
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()

	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"total":4,"next_cursor":null,"items":[
			{"id":"fs_d6jc2s8fctc5g3p2m7g0","slug":"work","kind":"filesystem","uri":` + strconv.Quote(locator) + `,"filesystem":{"marker_required":true},"created_at":"2026-08-18T10:00:00Z","updated_at":"2026-08-19T10:00:00Z"},
			{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","reader":"client","inventory_retention":"two","protocol":"s3","uri":"s3://archive","options":{"region":"us-east-1","endpoint_url":"https://user:SECRET@example.invalid/bucket?sig=SECRET","profile":"archive\u202eread"}},
			{"id":"bk_01000000000000000000","slug":"backup-images","kind":"bucket","reader":"client","inventory_retention":"two","protocol":"azure_blob","uri":"az://backupstore/images","options":{"assume_flat":true}},
			{"id":"bk_03000000000000000000","slug":"images","kind":"bucket","reader":"client","inventory_retention":"two","protocol":"azure_blob","uri":"az://mediastore/images","options":{},"pricing_settings":{"region":"eastus","account_kind":"StorageV2","redundancy":"LRS"}}
		]}`)},
	})
	got := runAgainst(t, server, "storage", "list", "-o", "wide", "--no-truncate")
	if got.exit != 0 {
		t.Fatalf("storage list = %+v", got)
	}
	lines := strings.Split(got.stdout, "\n")
	if len(lines) != 6 {
		t.Fatalf("storage list = %q", got.stdout)
	}

	wantHeadings := []string{
		"ADDRESS", "KIND", "URI", "DESCRIPTION", "ID", "MACHINE", "PROTOCOL", "LIVE", "INVENTORY", "TAGS",
		"OPTIONS", "PRICING SETTINGS", "CLOUD-ACCOUNT", "MARKER", "CREATED", "UPDATED",
		"INVENTORY RETENTION", "READER",
	}
	headings := regexp.MustCompile(` {2,}`).Split(strings.TrimSpace(lines[0]), -1)
	if !slices.Equal(headings, wantHeadings) {
		t.Fatalf("storage list wide headings = %q, want %q", headings, wantHeadings)
	}

	for row, values := range [][]string{
		{"work", locator, "expected", "2026-08-18 10:00 UTC", "2026-08-19 10:00 UTC"},
		{"archive", `endpoint_url=https://[redacted]@example.invalid/bucket[redacted] profile=archive\u{202E}read region=us-east-1`},
		{"backup-images", "az://backupstore/images", "assume_flat=true"},
		{"images", "az://mediastore/images", "region=eastus account_kind=StorageV2 redundancy=LRS"},
	} {
		for _, value := range values {
			if !strings.Contains(lines[row+1], value) {
				t.Errorf("row = %q, missing %q", lines[row+1], value)
			}
		}
	}

	if strings.Contains(got.stdout+got.stderr, "SECRET") {
		t.Errorf("storage list disclosed the endpoint secret: %+v", got)
	}
}

// TestStorageListTSV checks the exact columns and rows. They include an Azure
// container's pricing settings, an S3 Bucket's options with its endpoint
// redacted, and each Bucket's reader.
func TestStorageListTSV(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"total":4,"next_cursor":null,"items":[
			{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","reader":"client","inventory_retention":"two","protocol":"s3","uri":"s3://archive","options":{"region":"us-east-1","endpoint_url":"https://user:SECRET@example.invalid/bucket?sig=SECRET#SECRET","profile":"archive-read"},"created_at":"2026-08-18T10:00:01.000000000Z","updated_at":"2026-08-19T10:00:02.000000000Z"},
			{"id":"bk_03000000000000000000","slug":"images","kind":"bucket","reader":"client","inventory_retention":"two","protocol":"azure_blob","uri":"az://mediastore/images","options":{},"pricing_settings":{"region":"eastus","account_kind":"StorageV2","redundancy":"LRS"},"created_at":"2026-08-18T10:00:03.000000000Z","updated_at":"2026-08-19T10:00:04.000000000Z"},
			{"id":"bk_04000000000000000000","slug":"styled","kind":"bucket","reader":"server","inventory_retention":"two","protocol":"s3","uri":"s3://example-styled","options":{"region":"us-east-1","path_style":true},"created_at":"2026-08-18T10:00:05.000000000Z","updated_at":"2026-08-19T10:00:06.000000000Z"},
			{"id":"bk_05000000000000000000","slug":"results","kind":"bucket","reader":"client","inventory_retention":"two","protocol":"gcs","uri":"gs://example-results","options":{},"created_at":"2026-08-18T10:00:07.000000000Z","updated_at":"2026-08-19T10:00:08.000000000Z"}
		]}`)},
	})
	runAgainst(t, server, "storage", "list", "-o", "tsv").check(t, commandRun{
		stdout: "slug\tkind\turi\tdescription\tid\tfilesystem.machine_id\tprotocol\tlive_listing\tinventory_id\ttags\toptions\tpricing_settings\tcloud_account_id\tfilesystem.marker_required\tcreated_at\tupdated_at\tinventory_retention\tinventory_use.manifest_digest\tinventory_use.published_at\tinventory_use.put_in_use_at\treader\n" +
			"archive\tbucket\ts3://archive\t\\N\tbk_d6jc2u0fctc5g3p2m7hg\t\\N\ts3\tfalse\t\\N\t\\N\t{\"endpoint_url\":\"https://[redacted]@example.invalid/bucket[redacted]\",\"profile\":\"archive-read\",\"region\":\"us-east-1\"}\t\\N\t\\N\t\\N\t2026-08-18T10:00:01.000000000Z\t2026-08-19T10:00:02.000000000Z\ttwo\t\\N\t\\N\t\\N\tclient\n" +
			"images\tbucket\taz://mediastore/images\t\\N\tbk_03000000000000000000\t\\N\tazure_blob\tfalse\t\\N\t\\N\t{}\t{\"account_kind\":\"StorageV2\",\"redundancy\":\"LRS\",\"region\":\"eastus\"}\t\\N\t\\N\t2026-08-18T10:00:03.000000000Z\t2026-08-19T10:00:04.000000000Z\ttwo\t\\N\t\\N\t\\N\tclient\n" +
			"styled\tbucket\ts3://example-styled\t\\N\tbk_04000000000000000000\t\\N\ts3\tfalse\t\\N\t\\N\t{\"path_style\":true,\"region\":\"us-east-1\"}\t\\N\t\\N\t\\N\t2026-08-18T10:00:05.000000000Z\t2026-08-19T10:00:06.000000000Z\ttwo\t\\N\t\\N\t\\N\tserver\n" +
			"results\tbucket\tgs://example-results\t\\N\tbk_05000000000000000000\t\\N\tgcs\tfalse\t\\N\t\\N\t{}\t\\N\t\\N\t\\N\t2026-08-18T10:00:07.000000000Z\t2026-08-19T10:00:08.000000000Z\ttwo\t\\N\t\\N\t\\N\tclient\n",
	})
}

// TestEmptyListNotes checks storage list, machine list and cloud-account
// list of an empty page: the table and -o wide print nothing and a note
// with its steps, a note for storage that follows --kind, -o tsv the
// header row alone or nothing with --no-header, and -o json the page.
func TestEmptyListNotes(t *testing.T) {
	const filesystemStep = "  to add a folder of this machine: varve storage add PATH\n"
	const bucketStep = "  to add a Bucket: varve storage add s3://BUCKET\n"
	const storageHeader = "slug\tkind\turi\tdescription\tid\tfilesystem.machine_id\tprotocol\tlive_listing\tinventory_id\ttags\toptions\tpricing_settings\tcloud_account_id\tfilesystem.marker_required\tcreated_at\tupdated_at\tinventory_retention\tinventory_use.manifest_digest\tinventory_use.published_at\tinventory_use.put_in_use_at\treader\n"
	const empty = `{"items":[],"next_cursor":null,"total":0}`
	const emptyJSON = "{\n  \"items\": [],\n  \"next_cursor\": null,\n  \"total\": 0\n}\n"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage":        {ok(empty)},
		"GET /api/v1/machines":       {ok(empty)},
		"GET /api/v1/cloud-accounts": {ok(empty)},
	})

	for _, c := range []struct {
		list   []string
		note   string
		header string
	}{
		{[]string{"storage", "list"}, "note: no storage added yet\n" + filesystemStep + bucketStep, storageHeader},
		{[]string{"storage", "list", "--kind", "filesystem"}, "note: no Filesystems added yet\n" + filesystemStep, storageHeader},
		{[]string{"storage", "list", "--kind", "bucket"}, "note: no Buckets added yet\n" + bucketStep, storageHeader},
		{
			[]string{"machine", "list"},
			"note: no machines yet; the first Filesystem added creates this one\n  to name it first: varve machine edit --slug SLUG\n",
			"slug\tfilesystem_count\tdescription\tid\ttags\n",
		},
		{
			[]string{"cloud-account", "list"},
			"note: no cloud accounts\n  to add one: varve cloud-account add NAME --provider PROVIDER\n",
			"slug\tname\tprovider\tprovider_account_id\tbucket_count\tid\taws.profile\tdescription\ttags\n",
		},
	} {
		for _, format := range []struct {
			flags []string
			want  commandRun
		}{
			{[]string{"-o", "table"}, commandRun{stderr: c.note}},
			{[]string{"-o", "wide"}, commandRun{stderr: c.note}},
			{[]string{"-o", "tsv"}, commandRun{stdout: c.header}},
			{[]string{"-o", "tsv", "--no-header"}, commandRun{}},
			{[]string{"-o", "json"}, commandRun{stdout: emptyJSON}},
		} {
			args := append(slices.Clone(c.list), format.flags...)
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				runAgainst(t, server, args...).check(t, format.want)
			})
		}
	}
}

func TestStorageShowNamesPriceList(t *testing.T) {
	data, err := os.ReadFile("../objprice/testdata/storage-pricing.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Pricing json.RawMessage
		Note    string
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}

	answer := strings.TrimSuffix(standInArchive, "}") + `,"protocol":"s3","uri":"s3://archive","options":{"region":"auto"},"pricing":` + string(fixture.Pricing) + "}"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(answer)},
	})
	got := runAgainst(t, server, "storage", "show", "archive")
	want := "Cost estimate:        " + fixture.Note + "\n"
	if got.exit != 0 || !strings.Contains(got.stdout, want) {
		t.Fatalf("storage show = %+v, want %q", got, want)
	}
}

const parityBucket = `{"slug":"images","inventory_retention":"two","kind":"bucket","reader":"client","protocol":"azure_blob","uri":"az://mediastore/images","options":{},"pricing_settings":{"region":"eastus","account_kind":"StorageV2","redundancy":"LRS"}}`

// TestStorageListFields checks that --fields replaces the default columns
// and --add-field adds to them, in -o wide and -o tsv alike, and the
// mistakes of the two flags.
func TestStorageListFields(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"items":[` + parityBucket + `],"total":1,"next_cursor":null}`)},
	})
	args := []string{"storage", "list", "--fields", "pricing_settings,slug", "--add-field", "kind,pricing_settings", "--add-field", "slug"}
	runAgainst(t, server, append(slices.Clone(args), "-o", "wide")...).check(t, commandRun{
		stdout: "PRICING SETTINGS                                     ADDRESS  KIND\nregion=eastus account_kind=StorageV2 redundancy=LRS  images:  bucket\n",
	})
	runAgainst(t, server, append(slices.Clone(args), "-o", "tsv")...).check(t, commandRun{
		stdout: "pricing_settings\tslug\tkind\n{\"account_kind\":\"StorageV2\",\"redundancy\":\"LRS\",\"region\":\"eastus\"}\timages\tbucket\n",
	})
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--fields", "slug,slug"}, `duplicate field "slug"`},
		{[]string{"--fields", "slug,"}, "fields must not be blank"},
		{[]string{"--fields", "fs_id"}, `unknown field "fs_id"`},
		{[]string{"--add-field", "slug", "-o", "json"}, "--add-field cannot be used with -o json"},
	} {
		got := runAgainst(t, server, append([]string{"storage", "list"}, test.args...)...)
		if got.exit != 2 || got.stdout != "" || !strings.Contains(got.stderr, test.want) {
			t.Errorf("storage list %v = %+v, want %q", test.args, got, test.want)
		}
	}
}

// TestStorageListWideBucket checks -o wide of Buckets alone: the default
// headings, an Azure container's pricing settings and retention,
// and its settings by --fields.
func TestStorageListWideBucket(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"items":[` + parityBucket + `],"total":1,"next_cursor":null}`)},
	})
	got := runAgainst(t, server, "storage", "list", "-o", "wide", "--kind", "bucket")
	header, row, _ := strings.Cut(got.stdout, "\n")
	cells := regexp.MustCompile(` {2,}`)
	wantHeader := "ADDRESS|KIND|URI|DESCRIPTION|ID|MACHINE|PROTOCOL|LIVE|INVENTORY|TAGS|OPTIONS|PRICING SETTINGS|CLOUD-ACCOUNT|MARKER|CREATED|UPDATED|INVENTORY RETENTION|READER"
	if gotHeader := strings.Join(cells.Split(header, -1), "|"); got.exit != 0 || got.stderr != "" || gotHeader != wantHeader {
		t.Errorf("default wide header = %q, want %q (exit %d, stderr %q)", gotHeader, wantHeader, got.exit, got.stderr)
	}
	const wantSuffix = "two                  client"
	if !strings.HasSuffix(strings.TrimRight(row, " \n"), wantSuffix) {
		t.Errorf("priced row = %q, want suffix %q", row, wantSuffix)
	}
	const wantPricing = "region=eastus account_kind=StorageV2 redundancy=LRS"
	if !strings.Contains(row, wantPricing) {
		t.Errorf("priced row = %q, want %q", row, wantPricing)
	}

	got = runAgainst(t, server, "storage", "list", "-o", "wide", "--kind", "bucket", "--fields", "pricing_settings,uri,options")
	header, row, _ = strings.Cut(got.stdout, "\n")
	if got.exit != 0 || got.stderr != "" || strings.Join(cells.Split(header, -1), "|") != "PRICING SETTINGS|URI|OPTIONS" ||
		strings.Join(cells.Split(strings.TrimSpace(row), -1), "|") != "region=eastus account_kind=StorageV2 redundancy=LRS|az://mediastore/images|—" {
		t.Errorf("custom priced columns = %+v", got)
	}
}

const storageReceiptDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const storageReceiptFields = "Inventory location:   /record/listings/work\n" +
	"Inventory digest:     " + storageReceiptDigest + "\n" +
	"Inventory published:  2026-11-25 12:23 UTC\n" +
	"In use since:         2026-11-26 08:15 UTC\n"

const storageReceiptWithSpace = storageReceiptFields + "Volume space:         1.0 KiB available of 4.0 KiB\n"

const storageReceiptSpaceJSON = `{"total_bytes":4096,"free_bytes":2048,"available_bytes":1024,"measured_at":"2026-11-25T12:00:00Z"}`

var storageWithInventoryReceipt = strings.TrimSuffix(standInWork, "}") + `,"inventory_id":"` + standInInventoryID + `","inventory_use":{
	"location":"/record/listings/work","manifest_digest":"` + storageReceiptDigest + `",
	"published_at":"2026-11-25T12:23:40Z","put_in_use_at":"2026-11-26T08:15:01Z",
	"space":` + storageReceiptSpaceJSON + `}}`

func TestStorageShowInventoryUseReceipt(t *testing.T) {
	withoutSpace := strings.Replace(storageWithInventoryReceipt, storageReceiptSpaceJSON, "null", 1)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/work": {ok(storageWithInventoryReceipt), ok(withoutSpace), ok(storageWithInventoryReceipt)},
	})

	got := runAgainst(t, server, "storage", "show", "work")
	if got.exit != 0 || got.stderr != "" || !strings.Contains(got.stdout, storageReceiptWithSpace) {
		t.Errorf("storage show did not print the ordered inventory receipt with saved space: %+v", got)
	}
	got = runAgainst(t, server, "storage", "show", "work")
	if got.exit != 0 || got.stderr != "" || !strings.Contains(got.stdout, storageReceiptFields) || strings.Contains(got.stdout, "Volume space:") {
		t.Errorf("storage show did not omit absent inventory space: %+v", got)
	}

	got = runAgainst(t, server, "storage", "show", "work", "-o", "json")
	var wire apiv1.Storage
	if err := json.Unmarshal([]byte(got.stdout), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.InventoryUse == nil || wire.InventoryUse.Space == nil ||
		wire.InventoryUse.Space.TotalBytes != 4096 || wire.InventoryUse.Space.AvailableBytes != 1024 {
		t.Errorf("storage show JSON lost saved inventory space: %s", got.stdout)
	}
}

// TestPlainHTTPEndpointNote checks the note storage add and storage show
// write for a Bucket whose endpoint has the scheme http, with the endpoint
// on the line below, and that they write none for https or with -o json.
// The receipt of an add is its first line, then the details show prints.
func TestPlainHTTPEndpointNote(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const archive = `{"id":"` + id + `","slug":"archive","kind":"bucket","reader":"client","protocol":"s3","live_listing":false,"inventory_retention":"two","inventory_id":null,` +
		`"pricing":{"currency":"USD","dimensions":{},"price_basis":"assumed","rates_as_of":"2026-11-24","region":"us-east-1","service":"aws-s3"},` +
		`"uri":"s3://example-archive","options":{"region":"us-east-1","endpoint_url":"http://minio.lab.example:9000","path_style":true},` +
		`"created_at":"2026-11-24T03:10:00.000000000Z","updated_at":"2026-11-24T03:12:00.000000000Z"}`
	const details = "Address:                archive:\n" +
		"Slug:                   archive\n" +
		"ID:                     " + id + "\n" +
		"Kind:                   bucket\n" +
		"Protocol:               s3\n" +
		"URI:                    s3://example-archive\n" +
		"Live listing:           off\n" +
		"Inventory retention:    two\n" +
		"Inventory:              none\n" +
		"Cloud account:          none\n" +
		"Reader:                 client\n" +
		"Endpoint URL:           http://minio.lab.example:9000\n" +
		"Path-style addressing:  yes\n" +
		"Region:                 us-east-1\n" +
		"Cost estimate:          at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ\n" +
		"Added:                  2026-11-24 03:10 UTC\n" +
		"Updated:                2026-11-24 03:12 UTC\n"
	const note = "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n" +
		"  endpoint: http://minio.lab.example:9000\n"
	const noPaths = "note: no paths registered yet\n" +
		"  to take an inventory: varve inventory create archive\n" +
		"  to register a path: varve register <archive:PATH>\n"
	https := func(text string) string { return strings.ReplaceAll(text, "http://minio", "https://minio") }
	add := []string{"storage", "add", "s3://example-archive", "--slug", "archive", "--s3-region", "us-east-1", "--endpoint-url", "http://minio.lab.example:9000", "--s3-path-style", "--no-live-listing"}
	added := func(created bool, storage string) map[string][]standInAnswer {
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		return map[string][]standInAnswer{
			"POST /api/v1/storage": {{status, `{"created":` + strconv.FormatBool(created) + `,"marker":null,"registration_result":null,"storage":` + storage + `}`}},
			// The Bucket's root is registered: an add again has no note of paths.
			"GET /api/v1/storage/" + id + "/paths": {ok(`{"items":[{"storage_id":"` + id + `","path":"","registered_at":"2026-11-24T03:10:00.000000000Z"}],"next_cursor":null,"total":1}`)},
		}
	}
	shown := func(storage string) map[string][]standInAnswer {
		return map[string][]standInAnswer{"GET /api/v1/storage/archive": {ok(storage)}}
	}

	for _, c := range []struct {
		name   string
		args   []string
		routes map[string][]standInAnswer
		want   commandRun
	}{
		{"add", add, added(true, archive), commandRun{stdout: "Added Bucket archive\n" + details, stderr: note + noPaths}},
		{"add again", add, added(false, archive), commandRun{stdout: "Bucket archive is already added\n" + details, stderr: note}},
		{"show", []string{"storage", "show", "archive"}, shown(archive), commandRun{stdout: details, stderr: note}},
		{"add, https", strings.Split(https(strings.Join(add, " ")), " "), added(true, https(archive)), commandRun{stdout: "Added Bucket archive\n" + https(details), stderr: noPaths}},
		{"show, https", []string{"storage", "show", "archive"}, shown(https(archive)), commandRun{stdout: https(details)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, _ := serveRoutes(t, c.routes)
			runAgainst(t, server, c.args...).check(t, c.want)

			if json := runAgainst(t, server, append(c.args, "-o", "json")...); json.exit != 0 || json.stderr != "" {
				t.Errorf("-o json: exit %d, stderr %q; want exit 0 and nothing", json.exit, json.stderr)
			}
		})
	}
}

// TestPlainHTTPEndpointNoteOnCredentialedUse checks that a command that
// sent, or tried to send, a request carrying the credentials of a Bucket
// at an http endpoint writes the note of the endpoint, as its answer
// shows: a live read that answered or failed, a refresh or a first reading
// the server tried, a listing it started. It writes none when it asked the
// Bucket nothing, with --anonymous, which it sends, or with -o json; and
// once in a run of varve, where -o json does not count.
func TestPlainHTTPEndpointNoteOnCredentialedUse(t *testing.T) {
	const (
		id        = "bk_d6jc2u0fctc5g3p2m7hg"
		inventory = "inv_d6jf8q0fctc5g3p2m7k0"
		note      = "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n" +
			"  endpoint: http://minio.lab.example:9000\n"
		archive = `{"id":"` + id + `","slug":"archive","kind":"bucket","reader":"server","protocol":"s3","anonymous":false,"live_listing":true,"inventory_retention":"two","inventory_id":null,` +
			`"uri":"s3://example-archive","options":{"region":"us-east-1","endpoint_url":"http://minio.lab.example:9000","path_style":true}}`
		unreachable = `{"code":"STORAGE_UNREACHABLE","details":{"reason":"access_denied","storage_id":"` + id + `"},"message":"the Bucket cannot be reached","request_id":null}`
		listing     = `{"id":"` + inventory + `","storage_id":"` + id + `","origin":"server","files_kept":"in_record","refreshable":false,"anonymous":false,"in_use":false,"progress":null,"result":null,"use_error":null,`
		pending     = listing + `"status":"pending","error":null}`
		failed      = listing + `"status":"failed","error":{"code":"LISTING_FAILED","details":{"reason":"access_denied"},"message":"access was denied or credentials were unavailable","request_id":null}}`
		paths       = "POST /api/v1/storage/" + id + "/paths"
		refresh     = "POST /api/v1/storage/" + id + "/path/refresh"
		entries     = "GET /api/v1/storage/" + id + "/entries"
	)
	written := func(path, refresh string) standInAnswer {
		return standInAnswer{http.StatusCreated, `{"changed":true,"created":true,"refresh":` + refresh + `,"registration":{"storage_id":"` + id + `","path":"` + path + `","registered_at":"2026-11-24T03:10:00.000000000Z"}}`}
	}
	readFailed := `{"error":` + unreachable + `,"outcome":"failed","source":null}`
	routes := func(changes map[string][]standInAnswer) map[string][]standInAnswer {
		routes := map[string][]standInAnswer{
			"GET /api/v1/storage/archive":              {ok(archive)},
			"GET /api/v1/storage/" + id:                {ok(archive)},
			"GET /api/v1/storage/" + id + "/usage":     {{http.StatusConflict, `{"error":` + unreachable + `}`}},
			entries:                                    {{http.StatusConflict, `{"error":` + unreachable + `}`}},
			"GET /api/v1/storage/" + id + "/paths":     {ok(`{"items":[],"next_cursor":null,"total":0}`)},
			"POST /api/v1/paths/query":                 {ok(`{"groups":{},"items":[{"storage_id":"` + id + `","path":"","registered_at":"2026-11-24T03:10:00.000000000Z"}],"next_cursor":null,"total":1}`)},
			"POST /api/v1/storage/archive/inventories": {{http.StatusCreated, `{"created":true,"inventory":` + pending + `}`}},
			"GET /api/v1/inventories/" + inventory:     {ok(failed)},
			paths:                                      {written("other/", readFailed)},
			"PATCH /api/v1/storage/" + id + "/path":    {ok(written("third/", readFailed).body)},
			refresh:                                    {{http.StatusConflict, `{"error":` + unreachable + `}`}},
		}
		for route, answers := range changes {
			routes[route] = answers
		}
		return routes
	}
	providerFailed := map[string][]standInAnswer{
		entries: {refusal(http.StatusServiceUnavailable, "UNAVAILABLE", `{}`)},
		refresh: {refusal(http.StatusServiceUnavailable, "UNAVAILABLE", `{"operation":"list"}`)},
	}

	for _, c := range []struct {
		name    string
		args    []string
		changes map[string][]standInAnswer
		note    bool
		sent    string // one request the command sends, as "ROUTE?QUERY BODY"
	}{
		{name: "du, a live read refused", args: []string{"du", "archive:"}, note: true},
		{name: "paths", args: []string{"paths", "archive:"}},
		{name: "paths --nearest", args: []string{"paths", "--nearest", "archive:"}},
		{name: "ls --live", args: []string{"ls", "--live", "archive:atlas/"}, note: true},
		{name: "ls --live -o json", args: []string{"ls", "--live", "archive:atlas/", "-o", "json"}},
		{name: "ls --live, a provider request failed", args: []string{"ls", "--live", "archive:atlas/"}, changes: providerFailed, note: true},
		{name: "ls --live --anonymous", args: []string{"ls", "--live", "--anonymous", "archive:atlas/"}, sent: entries + "?path=atlas%2F&source=live&anonymous=true"},
		{name: "inventory create", args: []string{"inventory", "create", "archive"}, note: true},
		{
			name:    "inventory create --anonymous",
			args:    []string{"inventory", "create", "archive", "--anonymous"},
			changes: map[string][]standInAnswer{"GET /api/v1/inventories/" + inventory: {ok(strings.Replace(failed, `"anonymous":false`, `"anonymous":true`, 1))}},
			sent:    `POST /api/v1/storage/archive/inventories {"anonymous":true}`,
		},
		{
			name:    "register --no-refresh",
			args:    []string{"register", "archive:atlas/", "--no-refresh"},
			changes: map[string][]standInAnswer{paths: {written("atlas/", `{"error":null,"outcome":"skipped","source":null}`)}},
			sent:    paths + ` {"path":"atlas/","refresh":false}`,
		},
		{name: "register, a first reading failed", args: []string{"register", "archive:other/"}, note: true, sent: paths + ` {"path":"other/"}`},
		{name: "tag, a first reading failed", args: []string{"tag", "archive:third/", "team=atlas"}, note: true},
		{name: "refresh of a folder refused", args: []string{"refresh", "archive:atlas/"}, note: true},
		{name: "refresh, a provider request failed", args: []string{"refresh", "archive:atlas/"}, changes: providerFailed, note: true},
		{
			name:    "refresh of the root, a listing failed",
			args:    []string{"refresh", "archive:"},
			changes: map[string][]standInAnswer{"POST /api/v1/storage/" + id + "/inventories": {{http.StatusCreated, `{"created":true,"inventory":` + pending + `}`}}},
			note:    true,
		},
		{name: "refresh --anonymous", args: []string{"refresh", "archive:atlas/", "--anonymous"}, sent: refresh + `?path=atlas%2F {"anonymous":true}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, routes(c.changes))
			got := runAgainst(t, server, c.args...)
			if notes := strings.Count(got.stderr, note); c.note && notes != 1 || !c.note && strings.Contains(got.stderr, "unencrypted") {
				t.Errorf("stderr %q; want the note: %t", got.stderr, c.note)
			}
			if c.sent == "" {
				return
			}
			var sent []string
			for _, request := range stand.sent {
				line := request.route
				if request.query != "" {
					line += "?" + request.query
				}
				if request.body != "" {
					line += " " + request.body
				}
				sent = append(sent, line)
			}
			if !slices.Contains(sent, c.sent) {
				t.Errorf("sent %q, want %s among them", sent, c.sent)
			}
		})
	}

	t.Run("once in a run", func(t *testing.T) {
		server, _ := serveRoutes(t, routes(nil))
		run := standInSession(t, server)
		for _, c := range []struct {
			args []string
			note bool
		}{
			{[]string{"ls", "--live", "archive:atlas/", "-o", "json"}, false},
			{[]string{"du", "archive:", "-o", "table"}, true},
			{[]string{"ls", "--live", "archive:atlas/"}, false},
			{[]string{"refresh", "archive:atlas/"}, false},
		} {
			if got := run(c.args...); strings.Contains(got.stderr, "unencrypted") != c.note {
				t.Errorf("%v: stderr %q; want the note: %t", c.args, got.stderr, c.note)
			}
		}
	})
}

// TestRefusedBeforeAnyRequest checks the mistakes of the command line that
// the storage, machine and cloud-account commands refuse before they send
// what the mistake would change, and the one read some of them send first.
// An empty PATH, a URI of a Bucket's scheme, or a file:// URI that names no
// absolute path is not read as the working directory; text that is not
// UTF-8, which JSON would change on the wire, is refused; "." and ".." are
// no STORAGE, MACHINE or CLOUD_ACCOUNT, since in a route they would name
// another resource, and a cloud account is then looked for by its name;
// "-" typed as MACHINE is refused, not read as the record's own machine,
// which only a MACHINE left out names; --s3-region of a Bucket with no
// endpoint must be shaped like an AWS region; and settings flags of two
// kinds or protocols, or the two path-style switches, cannot be combined.
func TestRefusedBeforeAnyRequest(t *testing.T) {
	const atAWS = `{"id": "bk_d6jc2s8fctc5g3p2m7h0", "slug": "archive", "kind": "bucket", "reader": "client", "protocol": "s3", "uri": "s3://archive", "options": {"region": "us-east-1"}}`
	readArchive := map[string][]standInAnswer{"GET /api/v1/storage/archive": {ok(atAWS)}}
	noAccounts := map[string][]standInAnswer{"GET /api/v1/cloud-accounts": {ok(`{"items": [], "total": 0, "next_cursor": null}`)}}
	see := func(command string) string { return "\n  see: varve " + command + " --help\n" }

	for _, c := range []struct {
		args   []string
		routes map[string][]standInAnswer
		stderr string
		exit   int
		sent   []string
	}{
		{args: []string{"storage", "add", ""}, stderr: `error: "" is not a PATH` + see("storage add")},
		{args: []string{"storage", "add", "file://"}, stderr: `error: "file://" is not a PATH: a file:// URI names an absolute path, file:///…` + see("storage add")},
		{args: []string{"storage", "add", "file://work"}, stderr: `error: "file://work" is not a PATH: a file:// URI names an absolute path, file:///…` + see("storage add")},
		{args: []string{"storage", "edit", "work", "--path", ""}, stderr: `error: "" is not a PATH` + see("storage edit")},
		{args: []string{"storage", "edit", "work", "--path", "s3://x"}, stderr: `error: "s3://x" is not a PATH` + see("storage edit")},
		{args: []string{"storage", "edit", "work", "--path", "gs://x/y"}, stderr: `error: "gs://x/y" is not a PATH` + see("storage edit")},
		{args: []string{"storage", "edit", "work", "--path", "az://u:SECRET@x"}, stderr: `error: "az://[redacted]@x" is not a PATH` + see("storage edit")},
		{args: []string{"inventory", "import", "work", ""}, stderr: `error: "" is not a LOCATION` + see("inventory import")},
		{args: []string{"inventory", "import", "work", "file://"}, stderr: `error: "file://" is not a LOCATION: a file:// URI names an absolute path, file:///…` + see("inventory import")},
		{args: []string{"storage", "edit", "work", "-d", "caf\xe9"}, stderr: `error: --description needs TEXT, got "caf\xe9"` + see("storage edit")},
		{args: []string{"machine", "edit", "lab", "--tag", "k=\xff"}, stderr: `error: --tag needs KEY=VALUE, got "k=\xff"` + see("machine edit")},
		{args: []string{"cloud-account", "edit", "prod", "-d", "\xff"}, stderr: `error: --description needs TEXT, got "\xff"` + see("cloud-account edit")},
		{args: []string{"storage", "remove", "..", "--force"}, stderr: `error: ".." is not a STORAGE` + see("storage remove")},
		{args: []string{"storage", "remove", ".", "--force"}, stderr: `error: "." is not a STORAGE` + see("storage remove")},
		{args: []string{"storage", "remove", "..:", "--force"}, stderr: `error: "..:" is not a STORAGE` + see("storage remove")},
		{args: []string{"storage", "show", ".."}, stderr: `error: ".." is not a STORAGE` + see("storage show")},
		{args: []string{"machine", "show", ".."}, stderr: `error: ".." is not a MACHINE` + see("machine show")},
		{
			args:   []string{"cloud-account", "remove", ".."},
			routes: noAccounts,
			stderr: "error: no cloud account is called \"..\"\n  to see what is recorded: varve cloud-account list\n",
			exit:   1,
			sent:   []string{"GET /api/v1/cloud-accounts"},
		},
		{args: []string{"machine", "edit", "--slug", "renamed", "--", "-"}, stderr: `error: "-" is not a MACHINE` + see("machine edit")},
		{args: []string{"machine", "show", "-"}, stderr: `error: "-" is not a MACHINE` + see("machine show")},
		{args: []string{"machine", "check", "-"}, stderr: `error: "-" is not a MACHINE` + see("machine check")},
		{args: []string{"machine", "refresh", "-"}, stderr: `error: "-" is not a MACHINE` + see("machine refresh")},
		{args: []string{"machine", "mounts", "-"}, stderr: `error: "-" is not a MACHINE` + see("machine mounts")},
		{
			args:   []string{"storage", "edit", "archive", "--s3-region", "us-east1"},
			routes: readArchive,
			stderr: `error: --s3-region needs an AWS region such as us-east-1, got "us-east1"` + see("storage edit"),
			sent:   []string{"GET /api/v1/storage/archive"},
		},
		{
			args:   []string{"storage", "edit", "archive", "--s3-region", "useast-1"},
			routes: readArchive,
			stderr: `error: --s3-region needs an AWS region such as us-east-1, got "useast-1"` + see("storage edit"),
			sent:   []string{"GET /api/v1/storage/archive"},
		},
		{
			args:   []string{"storage", "edit", "archive", "--s3-region", "us-east-1", "--all-containers"},
			stderr: "error: settings flags for different storage kinds or protocols cannot be combined\n",
			exit:   1,
		},
		{
			args:   []string{"storage", "edit", "archive", "--s3-region", "us-east-1", "--azure-region", "eastus", "-o", "json"},
			stderr: "{\n  \"error\": {\n    \"code\": \"INVALID_REQUEST\",\n    \"details\": {},\n    \"message\": \"settings flags for different storage kinds or protocols cannot be combined\",\n    \"request_id\": null\n  }\n}\n",
			exit:   1,
		},
		{args: []string{"storage", "add", "s3://archive", "--s3-region", "us-east-1", "--s3-path-style", "--no-s3-path-style"}, stderr: "error: --s3-path-style and --no-s3-path-style cannot be used together" + see("storage add")},
		{args: []string{"storage", "add", "gs://results", "--s3-requester-pays"}, stderr: "error: --s3-requester-pays cannot be used with gs://" + see("storage add")},
		{args: []string{"storage", "add", "vercel://store_a1B2c3D4", "--s3-region", "us-east-1"}, stderr: "error: --s3-region cannot be used with vercel://" + see("storage add")},
		{args: []string{"storage", "add", "s3://archive", "--s3-region", "us-east-1", "--vercel-token-env", "MEDIA_READ_WRITE_TOKEN"}, stderr: "error: --vercel-token-env cannot be used with s3://" + see("storage add")},
		{args: []string{"storage", "add", "s3://archive"}, stderr: "error: s3://archive needs --s3-region" + see("storage add")},
		{args: []string{"storage", "edit", "archive", "--s3-fips", "--no-s3-fips"}, stderr: "error: --s3-fips and --no-s3-fips cannot be used together" + see("storage edit")},
		{args: []string{"storage", "edit", "archive", "--s3-profile", "lab", "--remove-s3-profile"}, stderr: "error: --s3-profile and --remove-s3-profile cannot be used together" + see("storage edit")},
		{args: []string{"storage", "add", "/mnt/work", "--no-s3-path-style"}, stderr: "error: --no-s3-path-style cannot be used with a path" + see("storage add")},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			exit := c.exit
			if exit == 0 {
				exit = 2 // a mistake of the command line
			}
			server, stand := serveRoutes(t, c.routes)
			runAgainst(t, server, c.args...).check(t, commandRun{stderr: c.stderr, exit: exit})

			var sent []string
			for _, request := range stand.sent {
				if request.query != "" || request.body != "" {
					t.Errorf("sent %s?%s %s, want no query and no body", request.route, request.query, request.body)
				}
				sent = append(sent, request.route)
			}
			if !slices.Equal(sent, c.sent) {
				t.Errorf("sent %q, want %q", sent, c.sent)
			}
		})
	}
}

// TestShownOptionRedactsWhatAURLHolds keeps a path with an @ in it, and
// redacts a user, a query and a fragment.
func TestShownOptionRedactsWhatAURLHolds(t *testing.T) {
	for value, want := range map[string]string{
		"https://store.example/archive@west":   "https://store.example/archive@west",
		"https://dana:hunter2@store.example/a": "https://[redacted]@store.example/a",
		"https://store.example/a?sig=hunter2":  "https://store.example/a[redacted]",
		"us-east-1":                            "us-east-1",
	} {
		if got := shownOption(value); got != want {
			t.Errorf("shownOption(%q) = %q, want %q", value, got, want)
		}
	}
}
