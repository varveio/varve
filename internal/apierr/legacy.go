// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apierr

// These codes support the old client and its domain callers until that surface
// is removed. The v1 server translates domain errors to contract codes.
const (
	CodeInvalidID                Code = "INVALID_ID"
	CodeFilesystemNotFound       Code = "FILESYSTEM_NOT_FOUND"
	CodeBucketNotFound           Code = "BUCKET_NOT_FOUND"
	CodeFilesystemConflict       Code = "FILESYSTEM_CONFLICT"
	CodeFilesystemNotReachable   Code = "FILESYSTEM_NOT_REACHABLE"
	CodeFilesystemOnOtherMachine Code = "FILESYSTEM_ON_OTHER_MACHINE"
	CodeNotAContainer            Code = "NOT_A_CONTAINER"
	CodeNoMeaningfulResult       Code = "NO_MEANINGFUL_RESULT"
	CodeCapabilityUnavailable    Code = "CAPABILITY_UNAVAILABLE"
)

// legacyStatus is the HTTP status of a domain code above, or 0 for any other
// code.
func legacyStatus(code Code) int {
	switch code {
	case CodeInvalidID:
		return 400
	case CodeFilesystemNotFound, CodeBucketNotFound:
		return 404
	case CodeFilesystemConflict, CodeFilesystemNotReachable, CodeFilesystemOnOtherMachine, CodeNotAContainer:
		return 409
	case CodeNoMeaningfulResult:
		return 422
	case CodeCapabilityUnavailable:
		return 501
	default:
		return 0
	}
}
