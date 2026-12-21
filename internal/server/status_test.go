// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

func TestRecordStatusView(t *testing.T) {
	serve := openRefreshHandler(t)
	const (
		location = "location=%7B%22unplaced%22%3A%22unavailable%22%7D"
		under    = "under=%7B%22storage_id%22%3A%22fs_d6jc2s8fctc5g3p2m7g0%22%2C%22path%22%3A%22atlas%22%7D"
		// A machine the record does not have.
		elsewhere = "location=%7B%22id%22%3A%22mch_d6jc2s8fctc5g3p2m7g0%22%2C%22path%22%3A%22%2Fwork%22%7D"
	)

	for _, tc := range []struct {
		target string
		status int
		code   apiv1.ErrorCode
	}{
		{"/api/v1/record?" + location, http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record?include=conventions", http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record?" + under, http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record?tag=team%3Datlas", http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record?view=counts", http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record/status?include=conventions", http.StatusNotFound, apiv1.ErrorCodeNOTFOUND},
		{"/api/v1/record?view=status&" + elsewhere, http.StatusNotFound, apiv1.ErrorCodeMACHINENOTFOUND},
	} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.target, nil)
		response := httptest.NewRecorder()
		serve.ServeHTTP(response, request)

		var envelope apiv1.Error
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s = %d: %s", tc.target, response.Code, response.Body)
		}
		if response.Code != tc.status || envelope.Error.Code != tc.code {
			t.Errorf("%s = %d %s, want %d %s", tc.target, response.Code, response.Body, tc.status, tc.code)
		}
	}

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/record", nil)
	response := httptest.NewRecorder()
	serve.ServeHTTP(response, request)

	var record map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil || response.Code != http.StatusOK {
		t.Fatalf("the record without the view = %d %s: %v", response.Code, response.Body, err)
	}
	var server struct {
		Features []string `json:"features"`
	}
	if err := json.Unmarshal(record["server"], &server); err != nil {
		t.Fatalf("the record without the view = %s: server: %v", response.Body, err)
	}
	if _, has := record["status"]; has || record["home_path"] == nil || server.Features == nil {
		t.Errorf("the record without the view = %s, want its own members, the server's features and no status", response.Body)
	}
}

func TestRecordStatusEmptyView(t *testing.T) {
	serve := openRefreshHandler(t)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/record?view=status&include=conventions&location=%7B%22unplaced%22%3A%22unavailable%22%7D", nil)
	response := httptest.NewRecorder()
	serve.ServeHTTP(response, request)
	var record apiv1.Record
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil || response.Code != http.StatusOK || record.Status == nil {
		t.Fatalf("status = %d %s: %v", response.Code, response.Body, err)
	}
	status := record.Status
	if status.Counts.FilesystemCount != 0 || status.Counts.BucketCount != 0 || status.Counts.RegisteredPathCount != 0 ||
		status.Here.State != apiv1.RecordStatusHereStateUnavailable || status.Here.Nearest != nil || status.Here.Target != nil ||
		status.Conventions == nil || status.Conventions.Items == nil || len(status.Conventions.Items) != 0 || status.Conventions.More {
		t.Fatalf("empty status = %s", response.Body)
	}
}

func TestRecordStatusConventionsReadFailure(t *testing.T) {
	serve := openRefreshHandler(t)
	const target = "/api/v1/record?view=status"

	var plain apiv1.Record
	refreshRequestJSON(t, serve, http.MethodGet, target, "", http.StatusOK, &plain)

	// The scope has valid syntax, but its machine is absent from the record.
	under := url.QueryEscape(`{"id":"mch_d6jc2s8fctc5g3p2m7g0","path":"/work"}`)
	response := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target+"&include=conventions&under="+under, nil)
	serve.ServeHTTP(response, request)
	var record apiv1.Record
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil || response.Code != http.StatusOK || record.Status == nil {
		t.Fatalf("status with failed examples = %d %s: %v", response.Code, response.Body, err)
	}
	failure := record.Status.ConventionsError
	if failure == nil || failure.Code != apiv1.ErrorCodeMACHINENOTFOUND || failure.Message == "" {
		t.Fatalf("conventions error = %+v, want MACHINE_NOT_FOUND with a message", failure)
	}
	var wire struct {
		Status map[string]json.RawMessage
	}
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if _, present := wire.Status["conventions"]; present {
		t.Fatalf("failed response includes conventions: %s", response.Body)
	}

	record.Status.ConventionsError = nil
	if !reflect.DeepEqual(record, plain) {
		t.Fatalf("status with failed examples changed other members: %s", response.Body)
	}
}

func TestRecordStatusOwnLocationWithoutMachine(t *testing.T) {
	disk := testtemp.NewDisk(t)
	serve := openRefreshHandler(t)
	location := url.QueryEscape(`{"id":"-","path":` + strconv.Quote(disk.Address.Path+"/runs") + `}`)
	var record apiv1.Record
	refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/record?view=status&location="+location, "", http.StatusOK, &record)
	if record.OwnMachine != nil || record.Status == nil ||
		record.Status.Here.State != apiv1.RecordStatusHereStateOutsideRecordedFilesystem ||
		record.Status.Here.Target != nil || record.Status.Here.Nearest != nil {
		t.Fatalf("own location without a machine = %+v", record.Status)
	}
}
