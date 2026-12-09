// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"

	"github.com/varveio/varve/internal/apiv1"
)

// Keep the route and its allowed query together.
func init() {
	queryParameters["GET /api/v1/paths"] = []string{
		"storage_ids", "under_path", "strictly_under", "machine", "machine_path", "include_varve", "query",
		"include", "sort", "item_attributes", "direction", "limit", "cursor",
		"group_by", "group_sort", "group_limit", "group_unfiltered_keys", "group_attributes", "group_figures", "group_columns",
	}
}

// QueryPathsGet answers queryPaths asked in the query string. The
// parameters are read into the body queryPaths reads (pathQueryOfParams),
// so the two forms share every rule, refusal and answer.
func (ops *operations) QueryPathsGet(ctx context.Context, request apiv1.QueryPathsGetRequestObject) (apiv1.QueryPathsGetResponseObject, error) {
	body := pathQueryOfParams(request.Params)
	response, err := ops.QueryPaths(ctx, apiv1.QueryPathsRequestObject{Body: &body})
	if err != nil {
		return nil, err
	}
	answer, ok := response.(apiv1.QueryPaths200JSONResponse)
	if !ok {
		return nil, fmt.Errorf("queryPaths answered %T", response)
	}

	return apiv1.QueryPathsGet200JSONResponse(answer), nil
}

// pathQueryOfParams is the queryPaths body that params ask: each member of
// the body is the parameter of its name, a member of filter without the
// prefix, and filter.machine is machine and machine_path. A list is
// comma-separated, and an empty value is an empty list. A body with no
// filter parameter has no filter.
func pathQueryOfParams(params apiv1.QueryPathsGetParams) apiv1.PathQuery {
	var filter apiv1.PathFilter
	given := false
	set := func(present bool) bool {
		given = given || present
		return present
	}
	if set(params.StorageIds != nil) {
		filter.StorageIds = new(listOf[apiv1.StorageID](*params.StorageIds))
	}
	if set(params.UnderPath != nil) {
		filter.UnderPath = params.UnderPath
	}
	if set(params.StrictlyUnder != nil) {
		filter.StrictlyUnder = params.StrictlyUnder
	}
	if set(params.Machine != nil || params.MachinePath != nil) {
		filter.Machine = &apiv1.MachineScope{Path: params.MachinePath}
		if params.Machine != nil {
			filter.Machine.ID = *params.Machine
		}
	}
	if set(params.IncludeVarve != nil) {
		filter.IncludeVarve = params.IncludeVarve
	}
	if set(params.Query != nil) {
		filter.Query = params.Query
	}

	body := apiv1.PathQuery{
		Sort:                params.Sort,
		Direction:           params.Direction,
		Limit:               params.Limit,
		Cursor:              params.Cursor,
		GroupLimit:          params.GroupLimit,
		GroupUnfilteredKeys: params.GroupUnfilteredKeys,
		GroupColumns:        params.GroupColumns,
	}
	if given {
		body.Filter = &filter
	}
	if params.Include != nil {
		body.Include = new(listOf[apiv1.PathQueryInclude](*params.Include))
	}
	if params.ItemAttributes != nil {
		body.ItemAttributes = new(listOf[apiv1.Key](*params.ItemAttributes))
	}
	if params.GroupBy != nil {
		body.GroupBy = new(listOf[apiv1.Key](*params.GroupBy))
	}
	if params.GroupAttributes != nil {
		body.GroupAttributes = new(listOf[apiv1.Key](*params.GroupAttributes))
	}
	if params.GroupSort != nil {
		body.GroupSort = new(apiv1.PathQueryGroupSort(*params.GroupSort))
	}
	if params.GroupFigures != nil {
		body.GroupFigures = new(apiv1.PathQueryGroupFigures(*params.GroupFigures))
	}

	return body
}

// listOf is a comma-separated parameter as the list of a body: one empty
// value, as an empty parameter is read, is an empty list.
func listOf[T ~string](values []string) []T {
	if len(values) == 1 && values[0] == "" {
		return []T{}
	}
	list := make([]T, len(values))
	for i, value := range values {
		list[i] = T(value)
	}
	return list
}
