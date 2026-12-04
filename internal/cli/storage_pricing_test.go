// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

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

	answer := strings.TrimSuffix(standInArchive, "}") + `,"protocol":"s3","settings":{"region":"auto","endpoint_url":null},"pricing":` + string(fixture.Pricing) + "}"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(answer)},
	})
	got := runAgainst(t, server, "storage", "show", "archive")
	want := "Cost estimate:        " + fixture.Note + "\n"
	if got.exit != 0 || !strings.Contains(got.stdout, want) {
		t.Fatalf("storage show = %+v, want %q", got, want)
	}
}
