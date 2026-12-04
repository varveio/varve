// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"errors"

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
