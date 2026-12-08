// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"fmt"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
)

// Error is a query that cannot be read. Start and End are the byte
// offsets in the text of the part at fault, End exclusive; both are -1
// when the error has no position.
type Error struct {
	Start   int
	End     int
	Message string
}

func (e *Error) Error() string {
	return e.Message
}

// characters are Start and End counted in characters, Unicode code
// points, of text, the query the error is of, as the API states them;
// both are -1 when the error has no position.
func (e *Error) characters(text string) (start, end int) {
	if e.Start < 0 {
		return -1, -1
	}

	return utf8.RuneCountInString(text[:e.Start]), utf8.RuneCountInString(text[:e.End])
}

// Refused is the API's refusal of text, the value of member: INVALID_REQUEST
// naming member, with the error's position in characters as details and
// in the message. Each reader of a query refuses it so.
func (e *Error) Refused(member, text string) *apierr.Error {
	details := map[string]any{"field": member}
	message := member + ": " + e.Message
	if start, end := e.characters(text); start >= 0 {
		details["start"], details["end"] = start, end
		message += fmt.Sprintf(" (at character %d)", start+1)
	}

	return apierr.New(apierr.CodeInvalidRequest, message, details)
}

func queryError(start, end int, format string, arguments ...any) *Error {
	return &Error{Start: start, End: end, Message: fmt.Sprintf(format, arguments...)}
}

// noPosition is an error of the whole query, or of text that is not one.
func noPosition(format string, arguments ...any) *Error {
	return queryError(-1, -1, format, arguments...)
}
