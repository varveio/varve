// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// requestDetails are the details of a request the generated decoder
// refused: the member or parameter at fault when the failure names one,
// otherwise none. An unknown member is named even when its name is empty.
func requestDetails(err error) map[string]any {
	var unknown *wire.UnknownMemberError
	if errors.As(err, &unknown) {
		return map[string]any{"field": unknown.Field}
	}
	if field := requestField(err); field != "" {
		return map[string]any{"field": field}
	}

	return nil
}

func requestField(err error) string {
	var null *apiv1.NullMemberError
	if errors.As(err, &null) {
		return null.Field
	}
	var missing *apiv1.MissingMemberError
	if errors.As(err, &missing) {
		return missing.Field
	}
	var wrongType *json.UnmarshalTypeError
	if errors.As(err, &wrongType) {
		return wrongType.Field
	}
	var required *apiv1.RequiredParamError
	if errors.As(err, &required) {
		return required.ParamName
	}
	var format *apiv1.InvalidParamFormatError
	if errors.As(err, &format) {
		return format.ParamName
	}
	var unmarshaling *apiv1.UnmarshalingParamError
	if errors.As(err, &unmarshaling) {
		return unmarshaling.ParamName
	}
	var tooMany *apiv1.TooManyValuesForParamError
	if errors.As(err, &tooMany) {
		return tooMany.ParamName
	}

	return ""
}

// requestMessage is the sentence for a request the generated decoder
// refused, in the terms of the request: the parameter or member and what
// is wrong with it. The decoder's own text names Go types and functions
// (strconv, json, the generated structs) and never reaches a client. Any
// other failure keeps its text, which is the server's own.
func requestMessage(err error) string {
	var unknown *wire.UnknownMemberError
	var wrongType *json.UnmarshalTypeError
	var syntax *json.SyntaxError
	var required *apiv1.RequiredParamError
	var format *apiv1.InvalidParamFormatError
	var unmarshaling *apiv1.UnmarshalingParamError
	var tooMany *apiv1.TooManyValuesForParamError
	switch {
	case errors.As(err, &unknown):
		return fmt.Sprintf("the body has a member the operation does not take: %q", unknown.Field)
	case errors.As(err, &wrongType):
		return fmt.Sprintf("member %q cannot be a %s", wrongType.Field, jsonKind(wrongType.Value))
	case errors.As(err, &syntax), errors.Is(err, io.ErrUnexpectedEOF):
		return "the body is not valid JSON"
	case errors.As(err, &required):
		return fmt.Sprintf("parameter %s is required", required.ParamName)
	case errors.As(err, &format):
		return fmt.Sprintf("parameter %s has a value of the wrong form", format.ParamName)
	case errors.As(err, &unmarshaling):
		return fmt.Sprintf("parameter %s has a value of the wrong form", unmarshaling.ParamName)
	case errors.As(err, &tooMany):
		return fmt.Sprintf("parameter %s is given more than once", tooMany.ParamName)
	}

	return err.Error()
}

// jsonKind is the kind of JSON value an UnmarshalTypeError describes:
// "number" for "number 5", as it gives a number's text after its kind.
func jsonKind(value string) string {
	kind, _, _ := strings.Cut(value, " ")
	return kind
}
