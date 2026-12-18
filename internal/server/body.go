// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// maxBodyBytes is the most bytes a request body may have as it was sent.
const maxBodyBytes = 1 << 20

var errBodyTooLong = apierr.New(
	apierr.CodeInvalidRequest,
	fmt.Sprintf("the body is longer than %d bytes", maxBodyBytes),
	map[string]any{"limit_bytes": maxBodyBytes},
).WithHTTPStatus(http.StatusRequestEntityTooLarge)

// requestBodies holds, by route pattern, each operation that takes a body
// and a check that decodes a body as the operation's generated handler
// does. Every other operation takes no body.
var requestBodies = map[string]func([]byte) error{
	"POST /api/v1/cloud-accounts":                       decodesAs[apiv1.AddCloudAccountJSONRequestBody],
	"PATCH /api/v1/cloud-accounts/{cloud_account}":      decodesAs[apiv1.UpdateCloudAccountApplicationMergePatchPlusJSONRequestBody],
	"PATCH /api/v1/machines/{machine}":                  decodesAs[apiv1.UpdateMachineApplicationMergePatchPlusJSONRequestBody],
	"POST /api/v1/paths/query":                          decodesAs[apiv1.QueryPathsJSONRequestBody],
	"PATCH /api/v1/record/machine":                      decodesAs[apiv1.UpdateRecordMachineApplicationMergePatchPlusJSONRequestBody],
	"POST /api/v1/storage":                              decodesAs[apiv1.AddStorageJSONRequestBody],
	"PATCH /api/v1/storage/{storage}":                   decodesAs[apiv1.UpdateStorageApplicationMergePatchPlusJSONRequestBody],
	"POST /api/v1/storage/{storage}/analysis":           decodesAs[apiv1.AnalyzeInventoryJSONRequestBody],
	"POST /api/v1/storage/{storage}/inventories":        decodesAs[apiv1.CreateInventoryJSONRequestBody],
	"POST /api/v1/storage/{storage}/inventories/import": decodesAs[apiv1.ImportInventoryJSONRequestBody],
	"POST /api/v1/storage/{storage}/marker":             decodesAs[apiv1.WriteStorageMarkerJSONRequestBody],
	"PATCH /api/v1/storage/{storage}/path":              decodesAs[apiv1.UpdatePathApplicationMergePatchPlusJSONRequestBody],
	"POST /api/v1/storage/{storage}/path/refresh":       checkRefreshBody,
	"POST /api/v1/storage/{storage}/path/relink":        checkRelinkBody,
	"POST /api/v1/storage/{storage}/paths":              decodesAs[apiv1.RegisterPathJSONRequestBody],
	"POST /api/v1/storage/{storage}/paths/batch":        decodesAs[apiv1.ApplyPathBatchJSONRequestBody],
}

// optionalBodies holds each operation of requestBodies whose body may be
// absent. Zero bytes sent chunked are absent, as with Content-Length: 0.
var optionalBodies = map[string]bool{
	"POST /api/v1/storage/{storage}/analysis":     true,
	"POST /api/v1/storage/{storage}/inventories":  true,
	"POST /api/v1/storage/{storage}/marker":       true,
	"POST /api/v1/storage/{storage}/path/refresh": true,
}

// decodesAs reports the fault the generated handler would find decoding
// data as a body of type T, in the same words.
func decodesAs[T any](data []byte) error {
	_, err := decodeAs[T](data)
	return err
}

// decodeAs decodes data as a body of type T, refusing it as decodesAs does.
func decodeAs[T any](data []byte) (T, error) {
	var body T
	if err := json.Unmarshal(data, &body); err != nil {
		return body, fmt.Errorf("can't decode JSON body: %w", err)
	}

	return body, nil
}

// readBody replaces the body of r by its bytes, read up to the budget,
// checks their form for the operation matched by pattern, and reports
// whether r may go on. It runs at the entry of a matched operation, before
// any parameter is bound, so a body over the budget is refused with 413
// before any other fault of the request, and any other fault of the body
// before a fault of the query. A refusal is written to w; server is the
// server's own writer, which http.MaxBytesReader tells to close the
// connection after a body over the budget.
func readBody(w, server http.ResponseWriter, r *http.Request, pattern string) bool {
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}

	// Read the whole bounded body because the strict decoder stops after one value.
	data, err := io.ReadAll(http.MaxBytesReader(server, r.Body, maxBodyBytes))
	var tooLong *http.MaxBytesError
	if errors.As(err, &tooLong) {
		writeError(w, errBodyTooLong)
		return false
	}
	if err != nil {
		invalidRequest(w, r, err)
		return false
	}

	r.Body = io.NopCloser(bytes.NewReader(data))
	if err := checkBody(r, pattern, data); err != nil {
		invalidRequest(w, r, err)
		return false
	}

	return true
}

// checkBody refuses data, the body of r, in the order of the first checks
// of a body: when it is not JSON, when an object in it gives one member
// name twice, and then when the operation at pattern takes no body or its
// decoder refuses it. A body whose media type is not the operation's is
// refused first. An empty body of an operation that takes none, or whose
// body is optional, passes.
func checkBody(r *http.Request, pattern string, data []byte) error {
	decode, takesBody := requestBodies[pattern]
	if len(data) == 0 && (!takesBody || optionalBodies[pattern]) {
		return nil
	}

	if takesBody {
		want := "application/json"
		if r.Method == http.MethodPatch {
			want = "application/merge-patch+json"
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != want {
			return errors.New("expected Content-Type " + want)
		}
	}
	if !json.Valid(data) {
		return errors.New("invalid JSON body")
	}
	if err := apiv1.RepeatedMember(data, ""); err != nil {
		return err
	}

	if !takesBody {
		return unexpectedBody(data)
	}
	return decode(data)
}

// unexpectedBody refuses the JSON body of an operation that takes none,
// naming the body's first member as it was sent when it is an object that
// has one.
func unexpectedBody(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	open, _ := decoder.Token()
	member, _ := decoder.Token()
	name, isName := member.(string)

	var details map[string]any
	if open == json.Delim('{') && isName {
		details = map[string]any{"field": name}
	}
	return apierr.New(apierr.CodeInvalidRequest, "the operation takes no body", details)
}
