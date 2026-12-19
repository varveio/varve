// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

const parityBucket = `{"slug":"images","inventory_retention":"two","kind":"bucket","protocol":"azure_blob","uri":"az://mediastore/images","settings":{"storage_account":"mediastore","region":"eastus","account_kind":"StorageV2","redundancy":"LRS"}}`

func TestCollectionFieldsReplaceDefaultsAndMatchTSV(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"items":[` + parityBucket + `],"total":1,"next_cursor":null}`)},
	})
	args := []string{"storage", "list", "--fields", "region,slug", "--add-field", "kind,region", "--add-field", "slug"}
	runAgainst(t, server, append(slices.Clone(args), "-o", "wide")...).check(t, commandRun{
		stdout: "REGION  ADDRESS  KIND\neastus  images:  bucket\n",
	})
	runAgainst(t, server, append(slices.Clone(args), "-o", "tsv")...).check(t, commandRun{
		stdout: "region\tslug\tkind\neastus\timages\tbucket\n",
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

func TestWideBucketListShowsPricingAndProviderSettings(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"items":[` + parityBucket + `],"total":1,"next_cursor":null}`)},
	})
	got := runAgainst(t, server, "storage", "list", "-o", "wide", "--kind", "bucket")
	header, row, _ := strings.Cut(got.stdout, "\n")
	cells := regexp.MustCompile(` {2,}`)
	wantHeader := "ADDRESS|KIND|URI|DESCRIPTION|ID|MACHINE|PROTOCOL|LIVE|INVENTORY|TAGS|REGION|ENDPOINT|PROFILE|CLOUD-ACCOUNT|MARKER|CREATED|UPDATED|STORAGE ACCOUNT|PATH STYLE|REDUNDANCY|ACCOUNT KIND|INVENTORY RETENTION"
	if gotHeader := strings.Join(cells.Split(header, -1), "|"); got.exit != 0 || got.stderr != "" || gotHeader != wantHeader {
		t.Errorf("default wide header = %q, want %q (exit %d, stderr %q)", gotHeader, wantHeader, got.exit, got.stderr)
	}
	const wantSuffix = "LRS         StorageV2     two"
	if !strings.HasSuffix(strings.TrimRight(row, " \n"), wantSuffix) {
		t.Errorf("priced row = %q, want suffix %q", row, wantSuffix)
	}

	got = runAgainst(t, server, "storage", "list", "-o", "wide", "--kind", "bucket", "--fields", "account_kind,storage_account,redundancy,region")
	header, row, _ = strings.Cut(got.stdout, "\n")
	if got.exit != 0 || got.stderr != "" || strings.Join(cells.Split(header, -1), "|") != "ACCOUNT KIND|STORAGE ACCOUNT|REDUNDANCY|REGION" ||
		strings.Join(cells.Split(strings.TrimSpace(row), -1), "|") != "StorageV2|mediastore|LRS|eastus" {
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

func TestMachineListAndFilesystemShowMarkTheServersMachine(t *testing.T) {
	const ownID = "mch_d6jc2rofctc5g3p2m7f0"
	const otherID = "mch_d6jc2rofctc5g3p2m7g0"
	const otherMachine = `{"id":"` + otherID + `","slug":"other"}`
	work := strings.Replace(standInWork, `"path":`, `"machine_id":"`+ownID+`","path":`, 1)
	remote := strings.ReplaceAll(strings.ReplaceAll(work, ownID, otherID), "work", "remote")
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":              {ok(`{"own_machine":` + standInMachine + `}`)},
		"GET /api/v1/machines":            {ok(`{"items":[` + standInMachine + "," + otherMachine + `],"total":2,"next_cursor":null}`)},
		"GET /api/v1/machines/" + ownID:   {ok(standInMachine)},
		"GET /api/v1/machines/" + otherID: {ok(otherMachine)},
		"GET /api/v1/storage/work":        {ok(work)},
		"GET /api/v1/storage/remote":      {ok(remote)},
	})
	got := runAgainst(t, server, "machine", "list")
	if got.exit != 0 || got.stderr != "" || !strings.Contains(got.stdout, "devbox (the server's machine)") ||
		!strings.Contains(got.stdout, "\nother ") || strings.Count(got.stdout, " (the server's machine)") != 1 {
		t.Errorf("machine list must mark only its own machine: %+v", got)
	}
	runAgainst(t, server, "machine", "list", "-o", "tsv").check(t, commandRun{
		stdout: "slug\tfilesystem_count\tdescription\tid\ttags\ndevbox\t0\t\\N\t" + ownID + "\t\\N\nother\t0\t\\N\t" + otherID + "\t\\N\n",
	})
	for _, test := range []struct{ storage, machine string }{
		{"work", "devbox (the server's machine)"},
		{"remote", "other"},
	} {
		got := runAgainst(t, server, "storage", "show", test.storage)
		want := regexp.MustCompile(`(?m)^Machine: +` + regexp.QuoteMeta(test.machine) + `$`)
		if got.exit != 0 || got.stderr != "" || !want.MatchString(got.stdout) {
			t.Errorf("storage show %s must print Machine: %s: %+v", test.storage, test.machine, got)
		}
	}
}
