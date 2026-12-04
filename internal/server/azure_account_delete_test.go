// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

func TestDeleteCloudAccountReferencedOnlyByAzureContainer(t *testing.T) {
	record := newPatchRecord(t)
	client := testLocalClient(t, record.handler)
	account := addCloudAccount(t, client, `{"name": "Media", "slug": "media", "provider": "azure"}`)
	record.patch(t, "images", `{"cloud_account_id": "`+account.ID+`"}`)
	before := listCloudAccounts(t, client)

	_, err := client.RemoveCloudAccountWithResponse(t.Context(), account.ID)
	wantDetails(t, err, apierr.CodeCloudAccountInUse, http.StatusConflict,
		`{"cloud_account_id": "`+account.ID+`", "bucket_count": 1}`)
	wantJSON(t, listCloudAccounts(t, client), jsonText(t, before))

	record.patch(t, "images", `{"cloud_account_id": null}`)
	removed, err := client.RemoveCloudAccountWithResponse(t.Context(), account.ID)
	if err != nil || removed.JSON200 == nil || removed.JSON200.ID != account.ID {
		t.Fatalf("delete after unlink = (%v, %v)", removed, err)
	}
}
