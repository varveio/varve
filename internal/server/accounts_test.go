// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// labAWS is the story's cloud account as a request adds it.
const labAWS = `{"name": "Lab AWS", "slug": "lab-aws", "provider": "aws", "provider_account_id": "123456789012",
	"description": "The lab's shared AWS account", "tags": {"billing": "grant-7"}, "aws": {"profile": "lab-readonly"}}`

// addCloudAccount adds the cloud account body describes and returns it.
func addCloudAccount(t *testing.T, client *apiv1.ClientWithResponses, body string) apiv1.CloudAccount {
	t.Helper()
	response, err := client.AddCloudAccountWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusCreated || response.JSON201 == nil || !response.JSON201.Created {
		t.Fatalf("create = %d %s", response.StatusCode(), response.Body)
	}

	return response.JSON201.CloudAccount
}

func patchCloudAccount(t *testing.T, client *apiv1.ClientWithResponses, param, body string) (*apiv1.UpdateCloudAccountResponse, error) {
	t.Helper()
	return client.UpdateCloudAccountWithBodyWithResponse(t.Context(), param, "application/merge-patch+json", strings.NewReader(body))
}

// listCloudAccounts is every cloud account the record holds, read in one
// page.
func listCloudAccounts(t *testing.T, client *apiv1.ClientWithResponses) []apiv1.CloudAccount {
	t.Helper()
	listed, err := client.ListCloudAccountsWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if listed.JSON200 == nil || listed.JSON200.NextCursor != nil || int(listed.JSON200.Total) != len(listed.JSON200.Items) {
		t.Fatalf("list = %d %s", listed.StatusCode(), listed.Body)
	}

	return listed.JSON200.Items
}

func TestCloudAccountLifecycle(t *testing.T) {
	for _, name := range []string{"local", "http"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			client := clients(t, NewHandler(newTestRecord(t).backend))[name]

			added := addCloudAccount(t, client, `{"name": "Lab AWS", "slug": "lab-aws", "provider": "aws", "provider_account_id": "123456789012"}`)
			if !strings.HasPrefix(added.ID, "ca_") || added.CreatedAt != added.UpdatedAt {
				t.Fatalf("added = %+v", added)
			}
			wantJSON(t, added, `{"id": "`+added.ID+`", "slug": "lab-aws", "name": "Lab AWS", "provider": "aws",
				"provider_account_id": "123456789012", "description": null, "tags": {}, "aws": {"profile": null},
				"bucket_count": 0, "created_at": `+jsonText(t, added.CreatedAt)+`, "updated_at": `+jsonText(t, added.CreatedAt)+`}`)

			repeat, err := client.AddCloudAccountWithBodyWithResponse(ctx, "application/json", strings.NewReader(`{"name": "Lab AWS", "provider": "aws", "provider_account_id": "123456789012"}`))
			if err != nil || repeat.StatusCode() != http.StatusOK || repeat.JSON200 == nil || repeat.JSON200.Created || !sameJSON(t, repeat.JSON200.CloudAccount, added) {
				t.Fatalf("repeat = %v %s", err, repeat.Body)
			}

			patched, err := patchCloudAccount(t, client, "lab-aws", `{"tags": {"billing": "grant-7"}, "aws": {"profile": "lab-readonly"}, "description": "The lab's shared AWS account"}`)
			if err != nil || patched.JSON200 == nil {
				t.Fatalf("patch = %v", err)
			}
			account := *patched.JSON200
			if account.UpdatedAt.Time.Before(added.UpdatedAt.Time) || account.CreatedAt != added.CreatedAt {
				t.Fatalf("patched times = %s", patched.Body)
			}
			wantJSON(t, account, `{"id": "`+added.ID+`", "slug": "lab-aws", "name": "Lab AWS", "provider": "aws",
				"provider_account_id": "123456789012", "description": "The lab's shared AWS account", "tags": {"billing": "grant-7"},
				"aws": {"profile": "lab-readonly"}, "bucket_count": 0,
				"created_at": `+jsonText(t, added.CreatedAt)+`, "updated_at": `+jsonText(t, account.UpdatedAt)+`}`)

			for _, param := range []string{"lab-aws", added.ID} {
				shown, err := client.GetCloudAccountWithResponse(ctx, param)
				if err != nil || shown.JSON200 == nil || !sameJSON(t, *shown.JSON200, account) {
					t.Fatalf("show %s = %v", param, err)
				}
			}
			if listed := listCloudAccounts(t, client); len(listed) != 1 || !sameJSON(t, listed[0], account) {
				t.Fatalf("listed = %+v", listed)
			}

			removed, err := client.RemoveCloudAccountWithResponse(ctx, "lab-aws")
			if err != nil || removed.JSON200 == nil || !sameJSON(t, *removed.JSON200, account) {
				t.Fatalf("delete = %v", err)
			}
			_, err = client.GetCloudAccountWithResponse(ctx, added.ID)
			wantDetails(t, err, apierr.CodeCloudAccountNotFound, http.StatusNotFound, `{"cloud_account": "`+added.ID+`"}`)
		})
	}
}

// TestCreateCloudAccountRepeatsAndRefusals adds the story's cloud account
// and one of Google Cloud, then sends requests that are repeats, conflicts
// or refused, and reads after them that the record holds the same two.
func TestCreateCloudAccountRepeatsAndRefusals(t *testing.T) {
	client := localClient(t, newTestRecord(t).backend)
	lab := addCloudAccount(t, client, labAWS)
	addCloudAccount(t, client, `{"name": "lab-gcp", "provider": "gcp"}`)
	before := listCloudAccounts(t, client)
	conflict := func(field string) string {
		return `{"cloud_account_id": "` + lab.ID + `", "field": "` + field + `"}`
	}

	for _, test := range []struct {
		name    string
		body    string
		code    apierr.Code
		details string
	}{
		{"a repeat by the provider's ID", `{"name": "Lab AWS", "provider": "aws", "provider_account_id": "123456789012", "tags": {"billing": "grant-7"}}`, "", ""},
		{"a repeat by slug", `{"name": "Lab AWS", "slug": "lab-aws", "provider": "aws", "aws": {}}`, "", ""},
		{"the provider's ID under another slug", `{"name": "Lab AWS", "slug": "lab-gcp", "provider": "aws", "provider_account_id": "123456789012"}`, apierr.CodeCloudAccountConflict, conflict("slug")},
		{"a slug of another provider", `{"name": "Other", "slug": "lab-aws", "provider": "gcp"}`, apierr.CodeCloudAccountConflict, conflict("provider")},
		{"another name", `{"name": "Lab", "slug": "lab-aws", "provider": "aws"}`, apierr.CodeCloudAccountConflict, conflict("name")},
		{"another description", `{"name": "Lab AWS", "slug": "lab-aws", "provider": "aws", "description": "other"}`, apierr.CodeCloudAccountConflict, conflict("description")},
		{"another profile", `{"name": "Lab AWS", "slug": "lab-aws", "provider": "aws", "aws": {"profile": "other"}}`, apierr.CodeCloudAccountConflict, conflict("aws.profile")},
		{"a tag it does not have, named first", `{"name": "Lab AWS", "slug": "lab-aws", "provider": "aws", "tags": {"team": "x", "area": "y", "billing": "grant-7"}}`, apierr.CodeCloudAccountConflict, conflict("tags.area")},
		{"a slug with the provider's ID unrecorded", `{"name": "Lab AWS", "slug": "lab-aws", "provider": "aws", "provider_account_id": "210987654321"}`, apierr.CodeCloudAccountConflict, conflict("provider_account_id")},
		{"a name that is no slug", `{"name": "Lab GCP", "provider": "gcp"}`, apierr.CodeSlugRequired, `{"resource": "cloud_account", "candidate": "Lab GCP", "reason": "invalid"}`},
		{"a name another cloud account has", `{"name": "lab-gcp", "provider": "azure"}`, apierr.CodeSlugRequired, `{"resource": "cloud_account", "candidate": "lab-gcp", "reason": "in_use"}`},
		{"a reserved name", `{"name": "s3", "provider": "aws"}`, apierr.CodeSlugRequired, `{"resource": "cloud_account", "candidate": "s3", "reason": "reserved"}`},
		{"a single letter", `{"name": "x", "provider": "aws"}`, apierr.CodeSlugRequired, `{"resource": "cloud_account", "candidate": "x", "reason": "reserved"}`},
		{"a slug outside the form", `{"name": "New", "slug": "New", "provider": "aws"}`, apierr.CodeInvalidRequest, `{"field": "slug"}`},
		{"a slug with the shape of an ID", `{"name": "New", "slug": "fs_d6jc2s8fctc5g3p2m7g0", "provider": "aws"}`, apierr.CodeInvalidRequest, `{"field": "slug"}`},
		{"aws for Google Cloud", `{"name": "new", "provider": "gcp", "aws": {}}`, apierr.CodeInvalidRequest, `{"field": "aws"}`},
		{"an AWS account ID that is not 12 digits", `{"name": "new", "provider": "aws", "provider_account_id": "1234"}`, apierr.CodeInvalidRequest, `{"field": "provider_account_id"}`},
		{"an empty description", `{"name": "new", "provider": "aws", "description": ""}`, apierr.CodeInvalidRequest, `{"field": "description"}`},
		{"an empty tag value", `{"name": "new", "provider": "aws", "tags": {"team": " "}}`, apierr.CodeInvalidRequest, `{"field": "tags.team"}`},
		{"a tag value that is no string", `{"name": "new", "provider": "aws", "tags": {"area": "x", "team": 5}}`, apierr.CodeInvalidRequest, `{"field": "tags.team"}`},
		{"a null tag value", `{"name": "new", "provider": "aws", "tags": {"team": null}}`, apierr.CodeInvalidRequest, `{"field": "tags.team"}`},
		{"an uppercase tag key", `{"name": "new", "provider": "aws", "tags": {"Team": "x"}}`, apierr.CodeInvalidKey, `{"key": "Team", "reason": "grammar"}`},
		{"a tag key of Varve's", `{"name": "new", "provider": "aws", "tags": {"varve.team": "x"}}`, apierr.CodeInvalidKey, `{"key": "varve.team", "reason": "reserved"}`},
		{"an unknown provider", `{"name": "new", "provider": "ibm"}`, apierr.CodeInvalidRequest, `{"field": "provider"}`},
		{"an unknown member", `{"name": "new", "provider": "aws", "region": "eu"}`, apierr.CodeInvalidRequest, `{"field": "region"}`},
		{"an unknown member of aws", `{"name": "new", "provider": "aws", "aws": {"role": "x"}}`, apierr.CodeInvalidRequest, `{"field": "aws.role"}`},
		{"a member's name in another case", `{"Name": "new", "provider": "aws"}`, apierr.CodeInvalidRequest, `{"field": "Name"}`},
		{"a member's name of aws in another case", `{"name": "new", "provider": "aws", "aws": {"Profile": "new"}}`, apierr.CodeInvalidRequest, `{"field": "aws.Profile"}`},
		{"no provider", `{"name": "new"}`, apierr.CodeInvalidRequest, `{"field": "provider"}`},
		{"a null slug", `{"name": "new", "slug": null, "provider": "aws"}`, apierr.CodeInvalidRequest, `{"field": "slug"}`},
		{"a null aws", `{"name": "new", "provider": "aws", "aws": null}`, apierr.CodeInvalidRequest, `{"field": "aws"}`},
		{"a null profile", `{"name": "new", "provider": "aws", "aws": {"profile": null}}`, apierr.CodeInvalidRequest, `{"field": "aws.profile"}`},
		{"a name that is no string", `{"name": 5, "provider": "aws"}`, apierr.CodeInvalidRequest, `{"field": "name"}`},
		{"a body that is no object", `[]`, apierr.CodeInvalidRequest, `{}`},
		{"a project ID of colons", `{"name": "new", "provider": "gcp", "provider_account_id": "ab:::cd"}`, apierr.CodeInvalidRequest, `{"field": "provider_account_id"}`},
		{"a project ID of 31 characters", `{"name": "new", "provider": "gcp", "provider_account_id": "abcdefghijklmnopqrstuvwxyz12345"}`, apierr.CodeInvalidRequest, `{"field": "provider_account_id"}`},
		{"a scoped project ID of 31 characters", `{"name": "new", "provider": "gcp", "provider_account_id": "example.com:abcdefghijklmnopqrstuvwxyz12345"}`, apierr.CodeInvalidRequest, `{"field": "provider_account_id"}`},
		{"a project ID of 5 characters", `{"name": "new", "provider": "gcp", "provider_account_id": "abcde"}`, apierr.CodeInvalidRequest, `{"field": "provider_account_id"}`},
		{"a profile with a no-break space", `{"name": "new", "provider": "aws", "aws": {"profile": "lab\u00a0x"}}`, apierr.CodeInvalidRequest, `{"field": "aws.profile"}`},
		{"a profile with a control character", `{"name": "new", "provider": "aws", "aws": {"profile": "lab\u007f"}}`, apierr.CodeInvalidRequest, `{"field": "aws.profile"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := client.AddCloudAccountWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(test.body))
			if test.code == "" {
				if err != nil || response.StatusCode() != http.StatusOK || response.JSON200 == nil || response.JSON200.Created || !sameJSON(t, response.JSON200.CloudAccount, lab) {
					t.Fatalf("repeat = %v %s", err, response.Body)
				}
			} else {
				wantDetails(t, err, test.code, apierr.StatusForCode(test.code), test.details)
			}

			if after := listCloudAccounts(t, client); !sameJSON(t, after, before) {
				t.Fatalf("the record changed: %+v", after)
			}
		})
	}
}

func TestUpdateCloudAccount(t *testing.T) {
	client := localClient(t, newTestRecord(t).backend)
	ctx := t.Context()
	lab := addCloudAccount(t, client, labAWS)
	other := addCloudAccount(t, client, `{"name": "Other AWS", "slug": "other-aws", "provider": "aws", "provider_account_id": "210987654321"}`)
	gcp := addCloudAccount(t, client, `{"name": "lab-gcp", "provider": "gcp"}`)

	t.Run("refusals change nothing", func(t *testing.T) {
		before := listCloudAccounts(t, client)
		for _, test := range []struct {
			param   string
			body    string
			code    apierr.Code
			status  int
			details string
		}{
			{"lab-aws", `{"slug": "other-aws"}`, apierr.CodeSlugInUse, http.StatusConflict, `{"slug": "other-aws", "resource": "cloud_account", "id": "` + other.ID + `"}`},
			{"lab-aws", `{"provider_account_id": "210987654321"}`, apierr.CodeCloudAccountConflict, http.StatusConflict, `{"cloud_account_id": "` + other.ID + `", "field": "provider_account_id"}`},
			{"lab-gcp", `{"aws": {"profile": "x"}}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "aws"}`},
			{"lab-aws", `{"slug": null}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "slug"}`},
			{"lab-aws", `{"name": null}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "name"}`},
			{"lab-aws", `{"aws": null}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "aws"}`},
			{"lab-aws", `{"provider": "gcp"}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "provider"}`},
			{"lab-aws", `{"Name": "x"}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "Name"}`},
			{"lab-aws", `{"aws": {"Profile": "new"}}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "aws.Profile"}`},
			{"lab-aws", `null`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{}`},
			{"lab-aws", `{"tags": {"team": 5}}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "tags.team"}`},
			{"lab-gcp", `{"provider_account_id": "abcdefghijklmnopqrstuvwxyz12345"}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "provider_account_id"}`},
			{"lab-aws", `{"aws": {"profile": "a b"}}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "aws.profile"}`},
			{"lab-gcp", `{"provider_account_id": "ab:::cd"}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "provider_account_id"}`},
			{"lab-aws", `{"tags": {"varve.team": null}}`, apierr.CodeInvalidKey, http.StatusBadRequest, `{"key": "varve.team", "reason": "reserved"}`},
			{"lab-aws", `{"description": "kept", "provider_account_id": "12"}`, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "provider_account_id"}`},
			{"nowhere", `{"name": "x"}`, apierr.CodeCloudAccountNotFound, http.StatusNotFound, `{"cloud_account": "nowhere"}`},
			{"bk_d6jc2s8fctc5g3p2m7g0", `{"name": "x"}`, apierr.CodeCloudAccountNotFound, http.StatusNotFound, `{"cloud_account": "bk_d6jc2s8fctc5g3p2m7g0"}`},
		} {
			_, err := patchCloudAccount(t, client, test.param, test.body)
			wantDetails(t, err, test.code, test.status, test.details)
		}
		if after := listCloudAccounts(t, client); !sameJSON(t, after, before) {
			t.Fatalf("the record changed: %+v", after)
		}
	})

	t.Run("an empty patch keeps the update time", func(t *testing.T) {
		response, err := patchCloudAccount(t, client, gcp.ID, `{}`)
		if err != nil || response.JSON200 == nil || !sameJSON(t, *response.JSON200, gcp) {
			t.Fatalf("patch = %v", err)
		}
	})

	t.Run("a patch sets, removes and renames", func(t *testing.T) {
		response, err := patchCloudAccount(t, client, "lab-aws", `{"slug": "lab", "name": "Lab", "provider_account_id": null,
			"description": null, "tags": {"billing": null, "team": " ops "}, "aws": {"profile": null}}`)
		if err != nil || response.JSON200 == nil {
			t.Fatalf("patch = %v", err)
		}
		wantJSON(t, *response.JSON200, `{"id": "`+lab.ID+`", "slug": "lab", "name": "Lab", "provider": "aws",
			"provider_account_id": null, "description": null, "tags": {"team": "ops"}, "aws": {"profile": null}, "bucket_count": 0,
			"created_at": `+jsonText(t, lab.CreatedAt)+`, "updated_at": `+jsonText(t, response.JSON200.UpdatedAt)+`}`)

		_, err = client.GetCloudAccountWithResponse(ctx, "lab-aws")
		wantFailure(t, err, apierr.CodeCloudAccountNotFound, http.StatusNotFound)
		shown, err := client.GetCloudAccountWithResponse(ctx, "lab")
		if err != nil || !sameJSON(t, *shown.JSON200, *response.JSON200) {
			t.Fatalf("show = %v", err)
		}

		// The provider's ID it gave up is free for another cloud account.
		if _, err := patchCloudAccount(t, client, "other-aws", `{"provider_account_id": "123456789012", "tags": null}`); err != nil {
			t.Fatal(err)
		}
	})
}

// TestCloudAccountConflictOfTheStoreIsAnswered409 adds a cloud account
// whose key another writer takes first: the store's refusal reaches the
// client as the contract's conflict, not as the server's failure, and the
// details the store does not give are null.
func TestCloudAccountConflictOfTheStoreIsAnswered409(t *testing.T) {
	handler, _ := failingRecord(t, func(string, string) error { return storage.ErrCloudAccountConflict })

	response := serve(t, handler, t.Context(), http.MethodPost, "/api/v1/cloud-accounts", `{"name": "lab", "provider": "aws"}`)
	var envelope apiv1.Error
	if response.Code != http.StatusConflict || json.Unmarshal(response.Body.Bytes(), &envelope) != nil || envelope.Error.Code != apiv1.ErrorCodeCLOUDACCOUNTCONFLICT {
		t.Fatalf("answer = %d %s, want 409 CLOUD_ACCOUNT_CONFLICT", response.Code, response.Body)
	}
	if want := map[string]any{"cloud_account_id": nil, "field": nil}; !reflect.DeepEqual(envelope.Error.Details, want) {
		t.Errorf("details = %v, want both members, null", envelope.Error.Details)
	}
}

// TestCloudAccountEditNamesTheFirstNullMember refuses a patch that
// removes slug, name and aws by naming slug, the first of them, on every
// call.
func TestCloudAccountEditNamesTheFirstNullMember(t *testing.T) {
	var patch apiv1.CloudAccountPatch
	patch.Slug.Set, patch.Slug.Null = true, true
	patch.Name.Set, patch.Name.Null = true, true
	patch.Aws.Set, patch.Aws.Null = true, true

	for range 100 {
		_, err := cloudAccountEdit(patch)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Details()["field"] != "slug" {
			t.Fatalf("refusal %v, want field slug", err)
		}
	}
}

// TestDeleteCloudAccount removes a cloud account only while no Bucket
// belongs to it, and then its row alone.
func TestDeleteCloudAccount(t *testing.T) {
	record := newStorageRecord(t)
	client := localClient(t, record.backend)
	ctx := t.Context()
	free := addCloudAccount(t, client, `{"name": "free", "provider": "gcp"}`)
	before := listCloudAccounts(t, client)

	_, err := client.RemoveCloudAccountWithResponse(ctx, "lab-aws")
	wantDetails(t, err, apierr.CodeCloudAccountInUse, http.StatusConflict, `{"cloud_account_id": "`+record.account+`", "bucket_count": 1}`)
	if after := listCloudAccounts(t, client); !sameJSON(t, after, before) {
		t.Fatalf("a refused removal changed the record: %+v", after)
	}
	archive, err := client.GetStorageWithResponse(ctx, "archive")
	if err != nil || archive.JSON200.CloudAccountID == nil || *archive.JSON200.CloudAccountID != record.account {
		t.Fatalf("archive = %v %s", err, archive.Body)
	}

	removed, err := client.RemoveCloudAccountWithResponse(ctx, free.ID)
	if err != nil || removed.JSON200 == nil || !sameJSON(t, *removed.JSON200, free) {
		t.Fatalf("delete = %v", err)
	}
	after := listCloudAccounts(t, client)
	if len(after) != 1 || !sameJSON(t, after[0], before[1]) || after[0].Slug != "lab-aws" || after[0].BucketCount != 1 {
		t.Fatalf("after the removal = %+v", after)
	}
	storageAfter, err := client.ListStorageWithResponse(ctx, nil)
	if err != nil || storageAfter.JSON200.Total != 4 {
		t.Fatalf("storage after the removal = %v %s", err, storageAfter.Body)
	}

	_, err = client.RemoveCloudAccountWithResponse(ctx, "free")
	wantDetails(t, err, apierr.CodeCloudAccountNotFound, http.StatusNotFound, `{"cloud_account": "free"}`)
}

func TestListCloudAccountsPages(t *testing.T) {
	record := newStorageRecord(t)
	client := localClient(t, record.backend)
	ctx := t.Context()
	for _, slug := range []string{"c-aws", "a-aws", "b-aws"} {
		addCloudAccount(t, client, `{"name": "`+slug+`", "provider": "aws"}`)
	}

	var slugs []string
	limit := 1
	params := &apiv1.ListCloudAccountsParams{Limit: &limit}
	var firstCursor *string
	for range 5 {
		listed, err := client.ListCloudAccountsWithResponse(ctx, params)
		if err != nil || listed.JSON200.Total != 4 || len(listed.JSON200.Items) == 0 {
			t.Fatalf("list = %v %s", err, listed.Body)
		}
		for _, item := range listed.JSON200.Items {
			slugs = append(slugs, item.Slug)
		}
		if listed.JSON200.NextCursor == nil {
			break
		}
		if firstCursor == nil {
			firstCursor = listed.JSON200.NextCursor
		}
		params.Cursor = listed.JSON200.NextCursor
	}
	if strings.Join(slugs, " ") != "a-aws b-aws c-aws lab-aws" || firstCursor == nil {
		t.Fatalf("pages = %v", slugs)
	}

	// A cursor is valid only with the request that issued it, limit included.
	otherLimit := 3
	_, err := client.ListCloudAccountsWithResponse(ctx, &apiv1.ListCloudAccountsParams{Limit: &otherLimit, Cursor: firstCursor})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
	_, err = client.ListCloudAccountsWithResponse(ctx, &apiv1.ListCloudAccountsParams{Cursor: firstCursor})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
	most, tooMany := 1000, 1001
	_, err = client.ListCloudAccountsWithResponse(ctx, &apiv1.ListCloudAccountsParams{Limit: &tooMany})
	wantDetails(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "limit"}`)
	if whole, err := client.ListCloudAccountsWithResponse(ctx, &apiv1.ListCloudAccountsParams{Limit: &most}); err != nil || whole.JSON200 == nil || len(whole.JSON200.Items) != 4 || whole.JSON200.NextCursor != nil {
		t.Fatalf("limit 1000 = %v, %v", whole, err)
	}

	response := httptest.NewRecorder()
	responsecheck.Handler(t, NewHandler(record.backend)).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/cloud-accounts?limit=abc", nil))
	var failure apiv1.Error
	if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil || response.Code != http.StatusBadRequest || failure.Error.Code != apiv1.ErrorCode(apierr.CodeInvalidRequest) {
		t.Fatalf("limit=abc = %d %s", response.Code, response.Body)
	}
	wantJSON(t, failure.Error.Details, `{"field": "limit"}`)
}

// TestCloudAccountListShowsItsSettings lists a cloud account of each
// provider: the AWS one carries its settings object.
func TestCloudAccountListShowsItsSettings(t *testing.T) {
	client := localClient(t, newTestRecord(t).backend)
	addCloudAccount(t, client, labAWS)
	addCloudAccount(t, client, `{"name": "lab-gcp", "provider": "gcp"}`)

	listed, err := client.ListCloudAccountsWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(listed.Body, &body); err != nil {
		t.Fatal(err)
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v", body["items"])
	}
	if settings, ok := items[0].(map[string]any)["aws"].(map[string]any); !ok || len(settings) == 0 {
		t.Fatalf("the AWS cloud account's settings = %v", items[0])
	}
}

// TestCloudAccountProviderForms adds cloud accounts whose provider's ID or
// AWS profile is at the edge of the contract's form.
func TestCloudAccountProviderForms(t *testing.T) {
	client := localClient(t, newTestRecord(t).backend)

	for _, body := range []string{
		`{"name": "plain", "provider": "gcp", "provider_account_id": "my-project-42"}`,
		`{"name": "scoped", "provider": "gcp", "provider_account_id": "example.com:my-project"}`,
		`{"name": "shortest", "provider": "gcp", "provider_account_id": "abcdef"}`,
		`{"name": "longest", "provider": "gcp", "provider_account_id": "abcdefghijklmnopqrstuvwxyz1234"}`,
		`{"name": "scoped-longest", "provider": "gcp", "provider_account_id": "example.com:abcdefghijklmnopqrstuvwxyz1234"}`,
		`{"name": "wide", "provider": "aws", "aws": {"profile": "lab\u0080\u00e9"}}`,
	} {
		addCloudAccount(t, client, body)
	}
	if _, err := patchCloudAccount(t, client, "wide", `{"aws": {"profile": "lab\u0085"}}`); err != nil {
		t.Fatal(err)
	}
}

// TestCloudAccountWriteResolvesItsSlugInItsTransaction renames a cloud
// account after a patch names it by its old slug and before the patch's
// transaction begins: the patch finds no cloud account by that slug and
// leaves the renamed one as it was.
func TestCloudAccountWriteResolvesItsSlugInItsTransaction(t *testing.T) {
	store := newTestRecord(t).store
	var between func()
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, func() time.Time {

		if pause := between; pause != nil {
			between = nil
			pause()
		}
		return time.Now()
	}, nil)

	client := localClient(t, Backend{Service: service, Explore: teststorage.NewExplore(store, explore.Readers{}, nil), Store: store})
	lab := addCloudAccount(t, client, labAWS)

	between = func() {
		if _, err := patchCloudAccount(t, client, lab.ID, `{"slug": "lab-new"}`); err != nil {
			t.Errorf("rename = %v", err)
		}
	}
	_, err := patchCloudAccount(t, client, "lab-aws", `{"name": "Renamed"}`)
	wantDetails(t, err, apierr.CodeCloudAccountNotFound, http.StatusNotFound, `{"cloud_account": "lab-aws"}`)
	if between != nil {
		t.Fatal("the patch never read the clock")
	}

	_, err = client.RemoveCloudAccountWithResponse(t.Context(), "lab-aws")
	wantDetails(t, err, apierr.CodeCloudAccountNotFound, http.StatusNotFound, `{"cloud_account": "lab-aws"}`)
	shown, err := client.GetCloudAccountWithResponse(t.Context(), "lab-new")
	if err != nil || shown.JSON200 == nil || shown.JSON200.ID != lab.ID || shown.JSON200.Name != "Lab AWS" {
		t.Fatalf("the renamed cloud account = %v", err)
	}
}
