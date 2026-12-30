// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package apierr defines portable operation errors and their HTTP mapping.
package apierr

import "maps"

// Code is a stable machine-readable portable API error code.
type Code string

// Portable API error codes and client cancellation outcome.
const (
	CodeInvalidRequest        Code = "INVALID_REQUEST"
	CodeInvalidPath           Code = "INVALID_PATH"
	CodeInvalidKey            Code = "INVALID_KEY"
	CodeInvalidCursor         Code = "INVALID_CURSOR"
	CodeSlugRequired          Code = "SLUG_REQUIRED"
	CodeInvalidInventory      Code = "INVALID_INVENTORY"
	CodeUnauthorized          Code = "UNAUTHORIZED"
	CodeForbidden             Code = "FORBIDDEN"
	CodeReadOnly              Code = "READ_ONLY"
	CodeNotFound              Code = "NOT_FOUND"
	CodeStorageNotFound       Code = "STORAGE_NOT_FOUND"
	CodeMachineNotFound       Code = "MACHINE_NOT_FOUND"
	CodeCloudAccountNotFound  Code = "CLOUD_ACCOUNT_NOT_FOUND"
	CodePathNotRegistered     Code = "PATH_NOT_REGISTERED"
	CodeInventoryNotFound     Code = "INVENTORY_NOT_FOUND"
	CodePathHasMetadata       Code = "PATH_HAS_METADATA"
	CodePathAlreadyRegistered Code = "PATH_ALREADY_REGISTERED"
	CodePathIsRoot            Code = "PATH_IS_ROOT"
	CodeInventoryRequired     Code = "INVENTORY_REQUIRED"
	CodeSlugInUse             Code = "SLUG_IN_USE"
	CodeStorageConflict       Code = "STORAGE_CONFLICT"
	CodeFilesystemConflict    Code = "FILESYSTEM_CONFLICT"
	CodeStorageNotEmpty       Code = "STORAGE_NOT_EMPTY"
	CodeNotAMount             Code = "NOT_A_MOUNT"
	CodeMarkerConflict        Code = "MARKER_CONFLICT"
	CodeStorageUnreachable    Code = "STORAGE_UNREACHABLE"
	CodeOnOtherMachine        Code = "ON_OTHER_MACHINE"
	CodeMachineConflict       Code = "MACHINE_CONFLICT"
	CodeCloudAccountConflict  Code = "CLOUD_ACCOUNT_CONFLICT"
	CodeCloudAccountInUse     Code = "CLOUD_ACCOUNT_IN_USE"
	CodeInventoryActive       Code = "INVENTORY_ACTIVE"
	CodeInventoryInProgress   Code = "INVENTORY_IN_PROGRESS"
	CodeInventoryInUse        Code = "INVENTORY_IN_USE"
	CodeInventoryNotUsable    Code = "INVENTORY_NOT_USABLE"
	CodeInventoryNotResumable Code = "INVENTORY_NOT_RESUMABLE"
	CodeInventoryConflict     Code = "INVENTORY_CONFLICT"
	CodePathRefreshConflict   Code = "PATH_REFRESH_CONFLICT"
	CodeStorageNotListable    Code = "STORAGE_NOT_LISTABLE"
	CodeIncompleteCoverage    Code = "INCOMPLETE_COVERAGE"
	CodePathPatternsTimeLimit Code = "PATH_PATTERNS_TIME_LIMIT"
	CodePathPatternsReadLimit Code = "PATH_PATTERNS_READ_LIMIT"
	CodeUsageReadLimit        Code = "USAGE_READ_LIMIT"
	CodeSortReadLimit         Code = "SORT_READ_LIMIT"
	CodeRegistrationLimit     Code = "REGISTRATION_LIMIT"
	CodeListingFailed         Code = "LISTING_FAILED"
	CodeCanceled              Code = "CANCELED"
	CodeInternal              Code = "INTERNAL"
	CodeNotImplemented        Code = "NOT_IMPLEMENTED"
	CodeUnavailable           Code = "UNAVAILABLE"
)

// LISTING_FAILED is only carried inside a successful inventory response.
var statusByCode = map[Code]int{
	CodeInvalidRequest:        400,
	CodeInvalidPath:           400,
	CodeInvalidKey:            400,
	CodeInvalidCursor:         400,
	CodeSlugRequired:          400,
	CodeInvalidInventory:      400,
	CodeUnauthorized:          401,
	CodeForbidden:             403,
	CodeReadOnly:              403,
	CodeNotFound:              404,
	CodeStorageNotFound:       404,
	CodeMachineNotFound:       404,
	CodeCloudAccountNotFound:  404,
	CodePathNotRegistered:     404,
	CodeInventoryNotFound:     404,
	CodePathHasMetadata:       409,
	CodePathAlreadyRegistered: 409,
	CodePathIsRoot:            409,
	CodeInventoryRequired:     409,
	CodeSlugInUse:             409,
	CodeStorageConflict:       409,
	CodeFilesystemConflict:    409,
	CodeStorageNotEmpty:       409,
	CodeNotAMount:             409,
	CodeMarkerConflict:        409,
	CodeStorageUnreachable:    409,
	CodeOnOtherMachine:        409,
	CodeMachineConflict:       409,
	CodeCloudAccountConflict:  409,
	CodeCloudAccountInUse:     409,
	CodeInventoryActive:       409,
	CodeInventoryInProgress:   409,
	CodeInventoryInUse:        409,
	CodeInventoryNotUsable:    409,
	CodeInventoryNotResumable: 409,
	CodeInventoryConflict:     409,
	CodePathRefreshConflict:   409,
	CodeStorageNotListable:    409,
	CodeIncompleteCoverage:    422,
	CodePathPatternsTimeLimit: 422,
	CodePathPatternsReadLimit: 422,
	CodeUsageReadLimit:        422,
	CodeSortReadLimit:         422,
	CodeRegistrationLimit:     422,
	CodeListingFailed:         0,
	CodeCanceled:              499,
	CodeInternal:              500,
	CodeNotImplemented:        501,
	CodeUnavailable:           503,
}

// StatusForCode returns the HTTP status associated with a portable error code.
func StatusForCode(code Code) int {
	if status, ok := statusByCode[code]; ok && status != 0 {
		return status
	}
	if status := legacyStatus(code); status != 0 {
		return status
	}
	return 500
}

// IsKnownCode reports whether code belongs to the portable error registry.
func IsKnownCode(code Code) bool {
	_, known := statusByCode[code]

	return known || legacyStatus(code) != 0
}

// Error is a portable operation failure. Its safe details are copied.
type Error struct {
	code       Code
	message    string
	details    map[string]any
	requestID  *string
	httpStatus int
	cause      error
}

// New constructs a portable error without an implementation cause.
func New(code Code, message string, details map[string]any) *Error {
	return Wrap(code, message, details, nil)
}

// Wrap constructs a portable error retaining a non-wire implementation cause.
func Wrap(code Code, message string, details map[string]any, cause error) *Error {
	return &Error{code: code, message: message, details: clone(details), cause: cause}
}

// WithRequestID returns a transport-enriched copy.
func (err *Error) WithRequestID(requestID string) *Error {
	copy := *err
	copy.requestID = &requestID

	return &copy
}

// WithHTTPStatus returns a copy carrying the status received from the transport.
func (err *Error) WithHTTPStatus(status int) *Error {
	copy := *err
	copy.httpStatus = status

	return &copy
}

// Error returns the human-readable portable message.
func (err *Error) Error() string {
	if err == nil {
		return ""
	}
	if err.message != "" {
		return err.message
	}

	return string(err.code)
}

// Unwrap returns the private implementation or transport cause.
func (err *Error) Unwrap() error {
	if err == nil {
		return nil
	}
	return err.cause
}

// Code returns the machine-readable portable code.
func (err *Error) Code() Code {
	if err == nil {
		return ""
	}
	return err.code
}

// Message returns the human-readable portable message.
func (err *Error) Message() string {
	if err == nil {
		return ""
	}
	return err.message
}

// HTTPStatus returns the received HTTP status or the mapping for a local error.
func (err *Error) HTTPStatus() int {
	if err == nil {
		return 500
	}
	if err.httpStatus != 0 {
		return err.httpStatus
	}

	return StatusForCode(err.code)
}

// Details returns a non-nil copy of the wire-safe details.
func (err *Error) Details() map[string]any {
	if err == nil {
		return map[string]any{}
	}
	return clone(err.details)
}

// RequestID returns a copy of the optional transport request ID.
func (err *Error) RequestID() *string {
	if err == nil || err.requestID == nil {
		return nil
	}
	id := *err.requestID

	return &id
}

func clone(details map[string]any) map[string]any {
	result := make(map[string]any, len(details))
	maps.Copy(result, details)

	return result
}
