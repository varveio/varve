// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestImportInventoryEchoesNoQueryOfTheLocation refuses, over HTTP, a
// location URI that carries a query, a fragment or a credential as
// INVALID_REQUEST of the field location, before anything is opened: no
// part of the secret is in the answer, and nothing is recorded.
func TestImportInventoryEchoesNoQueryOfTheLocation(t *testing.T) {
	record := newWiredRecord(t)
	record.AddGCSBucket(t, "fixture-gcs")

	for _, location := range []string{
		"az://account/container/listing?sig=sentinel",
		"az://account/container/listing#sentinel",
		"s3://inventories/listing?X-Amz-Signature=sentinel",
		"gs://user:sentinel@inventories/listing/",
	} {
		body, err := json.Marshal(map[string]any{"location": location, "use": false})
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/storage/fixture-gcs/inventories/import", strings.NewReader(string(body)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		record.Handler.ServeHTTP(response, request)

		if strings.Contains(response.Body.String(), "sentinel") {
			t.Errorf("%s: the answer echoes the secret: %s", location, response.Body)
		}
		var answer map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatalf("%s: %d %q: %v", location, response.Code, response.Body, err)
		}
		swathtest.WantError(t, location, response.Code, answer, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"})
	}

	if page := record.Inventories(t, ""); page["total"] != float64(0) {
		t.Fatalf("listInventories = %v", page)
	}
}
