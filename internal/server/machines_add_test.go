// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// addMachine adds the machine body describes and returns it.
func addMachine(t *testing.T, client *apiv1.ClientWithResponses, body string) apiv1.Machine {
	t.Helper()
	response, err := client.AddMachineWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusCreated || response.JSON201 == nil || !response.JSON201.Created {
		t.Fatalf("add machine = %d %s", response.StatusCode(), response.Body)
	}

	return response.JSON201.Machine
}

// TestAddMachine adds a machine through both clients, answers the same
// request again as a repeat, and checks the machine is not the record's
// own: the record still has none, and the first Filesystem added creates
// it under the host's name.
func TestAddMachine(t *testing.T) {
	for _, name := range []string{"local", "http"} {
		t.Run(name, func(t *testing.T) {
			record := newMachineRecord(t)
			client := clients(t, NewHandler(record.backend))[name]

			added := addMachine(t, client, `{"slug": "sandbox", "description": "The build sandbox", "tags": {"owner": " dana "}}`)
			if !strings.HasPrefix(added.ID, "mch_") || added.CreatedAt != added.UpdatedAt {
				t.Fatalf("added = %+v", added)
			}
			wantJSON(t, added, `{"id": "`+added.ID+`", "slug": "sandbox", "description": "The build sandbox", "tags": {"owner": "dana"},
				"filesystem_count": 0, "created_at": `+jsonText(t, added.CreatedAt)+`, "updated_at": `+jsonText(t, added.CreatedAt)+`}`)

			repeat, err := client.AddMachineWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(`{"slug": "sandbox", "tags": {"owner": "dana"}}`))
			if err != nil || repeat.StatusCode() != http.StatusOK || repeat.JSON200 == nil || repeat.JSON200.Created || !sameJSON(t, repeat.JSON200.Machine, added) {
				t.Fatalf("repeat = %v %s", err, repeat.Body)
			}

			shown, err := client.GetMachineWithResponse(t.Context(), "sandbox")
			if err != nil || shown.JSON200 == nil || !sameJSON(t, *shown.JSON200, added) {
				t.Fatalf("get = %v", err)
			}
			got, err := client.GetRecordWithResponse(t.Context(), nil)
			if err != nil || got.JSON200 == nil || got.JSON200.OwnMachine != nil {
				t.Fatalf("record = %v %s, want no machine of its own", err, got.Body)
			}

			id, _ := record.addFilesystem(t, "work")
			own, err := client.GetRecordWithResponse(t.Context(), nil)
			if err != nil || own.JSON200 == nil || own.JSON200.OwnMachine == nil || own.JSON200.OwnMachine.Slug != "lab-box" || own.JSON200.OwnMachine.ID == added.ID {
				t.Fatalf("record after adding %s = %v %s, want lab-box its own", id, err, own.Body)
			}
		})
	}
}

// TestAddMachineRepeatsAndRefusals sends requests that are repeats,
// conflicts or refused, and reads after each that the record holds the
// same machines.
func TestAddMachineRepeatsAndRefusals(t *testing.T) {
	record := newMachineRecord(t)
	client := localClient(t, record.backend)
	storageID, _ := record.addFilesystem(t, "work")
	sandbox := addMachine(t, client, `{"slug": "sandbox", "description": "The build sandbox", "tags": {"owner": "dana"}}`)
	before := recordState(t, client)
	conflict := func(field string) string {
		return `{"machine_id": "` + sandbox.ID + `", "field": "` + field + `"}`
	}

	for _, test := range []struct {
		name    string
		body    string
		code    apierr.Code
		details string
	}{
		{"a repeat by slug alone", `{"slug": "sandbox"}`, "", ""},
		{"a repeat with what is recorded", `{"slug": "sandbox", "description": "The build sandbox", "tags": {"owner": "dana"}}`, "", ""},
		{"another description", `{"slug": "sandbox", "description": "other"}`, apierr.CodeMachineConflict, conflict("description")},
		{"a tag it does not have, named first", `{"slug": "sandbox", "tags": {"team": "x", "area": "y", "owner": "dana"}}`, apierr.CodeMachineConflict, conflict("tags.area")},
		{"another tag value", `{"slug": "sandbox", "tags": {"owner": "ari"}}`, apierr.CodeMachineConflict, conflict("tags.owner")},
		{"a Filesystem's slug", `{"slug": "work"}`, apierr.CodeSlugInUse, `{"slug": "work", "resource": "filesystem", "id": "` + storageID + `"}`},
		{"a slug outside the form", `{"slug": "Sandbox"}`, apierr.CodeInvalidRequest, `{"field": "slug"}`},
		{"a slug with the shape of an ID", `{"slug": "fs_d6jc2s8fctc5g3p2m7g0"}`, apierr.CodeInvalidRequest, `{"field": "slug"}`},
		{"a reserved slug", `{"slug": "s3"}`, apierr.CodeInvalidRequest, `{"field": "slug"}`},
		{"no slug", `{"description": "x"}`, apierr.CodeInvalidRequest, `{"field": "slug"}`},
		{"a null slug", `{"slug": null}`, apierr.CodeInvalidRequest, `{"field": "slug"}`},
		{"a null description", `{"slug": "new", "description": null}`, apierr.CodeInvalidRequest, `{"field": "description"}`},
		{"an empty description", `{"slug": "new", "description": ""}`, apierr.CodeInvalidRequest, `{"field": "description"}`},
		{"an empty tag value", `{"slug": "new", "tags": {"team": " "}}`, apierr.CodeInvalidRequest, `{"field": "tags.team"}`},
		{"a tag value that is no string", `{"slug": "new", "tags": {"area": "x", "team": 5}}`, apierr.CodeInvalidRequest, `{"field": "tags.team"}`},
		{"a null tag value", `{"slug": "new", "tags": {"team": null}}`, apierr.CodeInvalidRequest, `{"field": "tags.team"}`},
		{"an uppercase tag key", `{"slug": "new", "tags": {"Team": "x"}}`, apierr.CodeInvalidKey, `{"key": "Team", "reason": "grammar"}`},
		{"a tag key of Varve's", `{"slug": "new", "tags": {"varve.team": "x"}}`, apierr.CodeInvalidKey, `{"key": "varve.team", "reason": "reserved"}`},
		{"an unknown member", `{"slug": "new", "path": "/workspace"}`, apierr.CodeInvalidRequest, `{"field": "path"}`},
		{"a member's name in another case", `{"Slug": "new"}`, apierr.CodeInvalidRequest, `{"field": "Slug"}`},
		{"a body that is no object", `[]`, apierr.CodeInvalidRequest, `{}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := client.AddMachineWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(test.body))
			if test.code == "" {
				if err != nil || response.StatusCode() != http.StatusOK || response.JSON200 == nil || response.JSON200.Created || !sameJSON(t, response.JSON200.Machine, sandbox) {
					t.Fatalf("repeat = %v %s", err, response.Body)
				}
			} else {
				wantDetails(t, err, test.code, apierr.StatusForCode(test.code), test.details)
			}

			if after := recordState(t, client); after != before {
				t.Fatalf("the record changed: %s", after)
			}
		})
	}
}

// TestAddMachineOfTheRecordsOwnSlugIsARepeat answers a request with the
// slug of the record's own machine as a repeat about it, and adds no
// machine.
func TestAddMachineOfTheRecordsOwnSlugIsARepeat(t *testing.T) {
	record := newMachineRecord(t)
	client := localClient(t, record.backend)
	record.addFilesystem(t, "work")
	before := recordState(t, client)

	response, err := client.AddMachineWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(`{"slug": "lab-box"}`))
	if err != nil || response.StatusCode() != http.StatusOK || response.JSON200 == nil || response.JSON200.Created || response.JSON200.Machine.Slug != "lab-box" {
		t.Fatalf("add lab-box = %v %s", err, response.Body)
	}
	if after := recordState(t, client); after != before {
		t.Fatalf("the record changed: %s", after)
	}
}

// TestAddedMachineTakesTheHostsSlug refuses, with SLUG_REQUIRED and the
// reason in_use, the first Filesystem of a record whose host name gives
// the slug a machine added with addMachine has: that machine is not the
// server's.
func TestAddedMachineTakesTheHostsSlug(t *testing.T) {
	record := newMachineRecord(t)
	client := localClient(t, record.backend)
	addMachine(t, client, `{"slug": "lab-box"}`)

	body := `{"kind": "filesystem", "settings": {"path": ` + jsonText(t, t.TempDir()) + `}}`
	_, err := client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	wantDetails(t, err, apierr.CodeSlugRequired, http.StatusBadRequest, `{"resource": "machine", "candidate": "lab-box", "reason": "in_use"}`)
}
