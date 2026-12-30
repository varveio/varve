// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// maxBodyBytes is the most bytes a request body may have as it was sent.
// The exceptions are the cursor of a continuation (maxContinuationCursor)
// and the operations of bodyBudgets.
const maxBodyBytes = 1 << 20

// maxContinuationCursor is the most bytes a continuation's body may have
// past maxBodyBytes, for its cursor alone, so that a request as long as
// the limit can be continued with the same members and its cursor. It is
// the longest cursor queryPaths issues for a bounded sort value: an
// inline path of maxCursorPath bytes, each escaped in six, or an anchor,
// which is shorter; an attribute's value, no longer than the path's
// attributes; and the other members. A tag's value is not bounded, so a
// cursor of a tag sort may be longer.
var maxContinuationCursor = base64.RawURLEncoding.EncodedLen(6*maxCursorPath + storage.MaxAttributesBytes + cursorMembersLength)

// cursorMemberSyntax is what a continuation's body spends on its cursor
// member besides the cursor itself, as a body without whitespace writes
// it after the members it repeats: `,"cursor":""`. Whitespace a client
// puts around the member is counted against the limit.
const cursorMemberSyntax = len(`,"cursor":""`)

// continuations holds the operations whose body may carry a cursor.
var continuations = map[string]bool{
	"POST /api/v1/paths/query": true,
}

// maxPublishBodyBytes is the body budget of completePathRefresh. Its body
// holds one result for each registered path at or under the path read, and
// so grows with them (api/v1/spec/api/request-checks.md, *The size of a
// body*).
const maxPublishBodyBytes = 32 << 20

// bodyBudgets holds, by route pattern, each operation whose body budget is
// not maxBodyBytes.
var bodyBudgets = map[string]int64{
	"POST /api/v1/storage/{storage}/path/refresh/complete": maxPublishBodyBytes,
}

func bodyBudget(pattern string) int64 {
	if budget, ok := bodyBudgets[pattern]; ok {
		return budget
	}
	return maxBodyBytes
}

func bodyTooLong(budget int64) *apierr.Error {
	return apierr.New(
		apierr.CodeInvalidRequest,
		fmt.Sprintf("the body is longer than %d bytes", budget),
		map[string]any{"limit_bytes": budget},
	).WithHTTPStatus(http.StatusRequestEntityTooLarge)
}

// requestBodies holds, by route pattern, each operation that takes a body
// and a check that decodes a body as the operation's generated handler
// does. Every other operation takes no body.
var requestBodies = map[string]func([]byte) error{
	"POST /api/v1/cloud-accounts":                          decodesAs[apiv1.AddCloudAccountJSONRequestBody],
	"PATCH /api/v1/cloud-accounts/{cloud_account}":         decodesAs[apiv1.UpdateCloudAccountApplicationMergePatchPlusJSONRequestBody],
	"POST /api/v1/machines":                                decodesAs[apiv1.AddMachineJSONRequestBody],
	"PATCH /api/v1/machines/{machine}":                     decodesAs[apiv1.UpdateMachineApplicationMergePatchPlusJSONRequestBody],
	"POST /api/v1/paths/query":                             decodesAs[apiv1.QueryPathsJSONRequestBody],
	"PATCH /api/v1/record/machine":                         decodesAs[apiv1.UpdateRecordMachineApplicationMergePatchPlusJSONRequestBody],
	"POST /api/v1/storage":                                 decodesAs[apiv1.AddStorageJSONRequestBody],
	"PATCH /api/v1/storage/{storage}":                      decodesAs[apiv1.UpdateStorageApplicationMergePatchPlusJSONRequestBody],
	"POST /api/v1/storage/check":                           decodesAs[apiv1.CheckNewStorageJSONRequestBody],
	"POST /api/v1/storage/{storage}/inventories/analyze":   decodesAs[apiv1.AnalyzeInventoryJSONRequestBody],
	"POST /api/v1/storage/{storage}/drop-offs":             decodesAs[apiv1.ReserveDropOffJSONRequestBody],
	"POST /api/v1/storage/{storage}/inventories":           decodesAs[apiv1.CreateInventoryJSONRequestBody],
	"POST /api/v1/storage/{storage}/inventories/commit":    decodesAs[apiv1.CommitInventoryJSONRequestBody],
	"POST /api/v1/storage/{storage}/marker":                decodesAs[apiv1.WriteStorageMarkerJSONRequestBody],
	"PATCH /api/v1/storage/{storage}/path":                 decodesAs[apiv1.UpdatePathApplicationMergePatchPlusJSONRequestBody],
	"POST /api/v1/storage/{storage}/path/refresh":          checkRefreshBody,
	"POST /api/v1/storage/{storage}/path/refresh/complete": decodesAs[apiv1.CompletePathRefreshJSONRequestBody],
	"POST /api/v1/storage/{storage}/path/relink":           checkRelinkBody,
	"POST /api/v1/storage/{storage}/paths":                 decodesAs[apiv1.RegisterPathJSONRequestBody],
	"POST /api/v1/storage/{storage}/paths/batch":           decodesAs[apiv1.ApplyPathBatchJSONRequestBody],
}

// optionalBodies holds each operation of requestBodies whose body may be
// absent. Zero bytes sent chunked are absent, as with Content-Length: 0.
var optionalBodies = map[string]bool{
	"POST /api/v1/storage/{storage}/inventories/analyze": true,
	"POST /api/v1/storage/{storage}/inventories":         true,
	"POST /api/v1/storage/{storage}/marker":              true,
	"POST /api/v1/storage/{storage}/path/refresh":        true,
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
	budget := bodyBudget(pattern)
	limit := budget
	if continuations[pattern] {
		limit += int64(maxContinuationCursor + cursorMemberSyntax)
	}
	data, err := io.ReadAll(http.MaxBytesReader(server, r.Body, limit))
	var tooLong *http.MaxBytesError
	if errors.As(err, &tooLong) || (err == nil && continuations[pattern] && !withinBodyLimit(data)) {
		writeError(w, bodyTooLong(budget))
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

// withinBodyLimit reports whether data, a body read within its operation's
// limit, is no longer than maxBodyBytes once its cursor member, a
// top-level "cursor" string with cursorMemberSyntax, is left out, so that
// a first page exactly as long as the limit can be continued. A body past
// maxBodyBytes that is not a JSON object is not.
func withinBodyLimit(data []byte) bool {
	if len(data) <= maxBodyBytes {
		return true
	}
	// The member as the body spells it: a decoder into a struct would
	// take "CURSOR" for it, and count a cursor of invalid UTF-8 longer
	// than it is.
	var members map[string]json.RawMessage
	if json.Unmarshal(data, &members) != nil {
		return false
	}
	cursor := members["cursor"]
	if len(cursor) < 2 || cursor[0] != '"' {
		return false
	}
	return len(data)-(len(cursor)-2)-cursorMemberSyntax <= maxBodyBytes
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
	if err := checkJSON(data); err != nil {
		return err
	}

	if !takesBody {
		return unexpectedBody(data)
	}
	return decode(data)
}

// checkJSON refuses data when it is not JSON, and when an object in it
// gives one member name twice.
func checkJSON(data []byte) error {
	if !json.Valid(data) {
		return errors.New("invalid JSON body")
	}
	return apiv1.RepeatedMember(data, "")
}

// decodeJSONBody decodes data, a JSON body not sent as the request's own,
// by the checks the request's own body passes (checkBody). A refusal is
// reported as the request's would be (requestError).
func decodeJSONBody[T any](data []byte) (T, error) {
	if err := checkJSON(data); err != nil {
		var zero T
		return zero, err
	}
	return decodeAs[T](data)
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
