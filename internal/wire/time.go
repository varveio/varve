// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"time"
)

const timeLayout = "2006-01-02T15:04:05.000000000Z"

// Time is an instant written as RFC 3339 in UTC with exactly nine
// fractional digits, for example 2026-11-25T16:48:41.000000000Z.
// time.Time alone writes RFC3339Nano, which drops trailing zeros and keeps
// the local offset.
//
// On decoding, Time accepts an RFC 3339 date-time with Z or a numeric
// offset, T and Z in either case, and up to nine fractional digits, and
// holds it in UTC. It refuses null, anything that is not a JSON string, a
// leap second, an instant whose UTC year is outside 0000 to 9999, and more
// than nine fractional digits, so that no instant is rounded on the way
// in. The JSON and text forms are the same. A caller that takes a looser
// spelling, as the CLI does, parses it itself.
type Time struct {
	time.Time
}

// rfc3339 is the complete spelling UnmarshalText accepts. time.Parse alone
// also takes a one-digit hour, a comma before the fraction, digits past
// nine (which it drops) and an offset such as +24:60.
var rfc3339 = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}[Tt][0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?([Zz]|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

// MarshalText writes the fixed-width UTC form. It refuses a year outside
// 0000 to 9999, which RFC 3339 cannot write.
func (t Time) MarshalText() ([]byte, error) {
	utc := t.UTC()
	if !writableYear(utc) {
		return nil, errors.New("timestamp year outside 0000 to 9999")
	}

	return []byte(utc.Format(timeLayout)), nil
}

// UnmarshalText reads an RFC 3339 date-time. It refuses any other
// spelling, and an instant MarshalText could not write back, with a
// *json.UnmarshalTypeError. The request decoder supplies the member path.
func (t *Time) UnmarshalText(text []byte) error {
	refused := &json.UnmarshalTypeError{Value: "string", Type: reflect.TypeFor[Time]()}
	if !rfc3339.Match(text) {
		return refused
	}

	// The spelling's only letters are T and Z; time.Parse wants them upper
	// case, and itself refuses an impossible date, hour or second.
	parsed, err := time.Parse(time.RFC3339, strings.ToUpper(string(text)))
	if err != nil || !writableYear(parsed.UTC()) {
		return refused
	}

	t.Time = parsed.UTC()
	return nil
}

// Bind reads a query or path parameter by the rules of UnmarshalText,
// which an empty value does not meet. The oapi-codegen runtime calls Bind
// before its own conversions, which would find Time convertible to its
// types.Date and read a bare date in place of an instant.
func (t *Time) Bind(src string) error {
	if err := t.UnmarshalText([]byte(src)); err != nil {
		return errors.New("not an RFC 3339 date-time")
	}

	return nil
}

// writableYear says the year of utc has the four digits RFC 3339 writes.
func writableYear(utc time.Time) bool {
	return utc.Year() >= 0 && utc.Year() <= 9999
}

// MarshalJSON writes the fixed-width UTC form as a JSON string.
func (t Time) MarshalJSON() ([]byte, error) {
	text, err := t.MarshalText()
	if err != nil {
		return nil, err
	}

	return json.Marshal(string(text))
}

// UnmarshalJSON reads a JSON string holding an RFC 3339 date-time.
func (t *Time) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return errors.New("timestamp is null")
	}

	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}

	return t.UnmarshalText([]byte(text))
}
