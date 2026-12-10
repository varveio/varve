// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import "strings"

// Body is the queryPaths body that params ask, as queryPathsGet reads them:
// each member of the body is the parameter of its name, a member of filter
// without the prefix, and filter.machine is machine and machine_path. A
// list is comma-separated, and an empty value is an empty list. A body
// with no filter parameter has no filter.
func (params QueryPathsGetParams) Body() PathQuery {
	var filter PathFilter
	if params.StorageIds != nil {
		filter.StorageIds = new(listOf[StorageID](*params.StorageIds))
	}
	filter.UnderPath = params.UnderPath
	filter.StrictlyUnder = params.StrictlyUnder
	if params.Machine != nil || params.MachinePath != nil {
		filter.Machine = &MachineScope{Path: params.MachinePath}
		if params.Machine != nil {
			filter.Machine.ID = *params.Machine
		}
	}
	filter.IncludeVarve = params.IncludeVarve
	filter.Query = params.Query

	body := PathQuery{
		Sort:                params.Sort,
		Direction:           params.Direction,
		Limit:               params.Limit,
		Cursor:              params.Cursor,
		GroupLimit:          params.GroupLimit,
		GroupUnfilteredKeys: params.GroupUnfilteredKeys,
		GroupColumns:        params.GroupColumns,
	}
	if filter != (PathFilter{}) {
		body.Filter = &filter
	}
	if params.Include != nil {
		body.Include = new(listOf[PathQueryInclude](*params.Include))
	}
	if params.ItemAttributes != nil {
		body.ItemAttributes = new(listOf[Key](*params.ItemAttributes))
	}
	if params.GroupBy != nil {
		body.GroupBy = new(listOf[Key](*params.GroupBy))
	}
	if params.GroupAttributes != nil {
		body.GroupAttributes = new(listOf[Key](*params.GroupAttributes))
	}
	if params.GroupSort != nil {
		body.GroupSort = new(PathQueryGroupSort(*params.GroupSort))
	}
	if params.GroupFigures != nil {
		body.GroupFigures = new(PathQueryGroupFigures(*params.GroupFigures))
	}

	return body
}

// QueryPathsGetParamsOf is the parameters of queryPathsGet that ask body,
// and whether they do: when ok, Body reads back the same query, an empty
// filter read back as none, which queryPaths reads alike. A body has no
// such parameters when an element of one of its lists is empty or holds a
// comma, which a comma-separated value cannot carry: it is asked with
// queryPaths.
func QueryPathsGetParamsOf(body PathQuery) (params QueryPathsGetParams, ok bool) {
	params = QueryPathsGetParams{
		Sort:                body.Sort,
		Direction:           body.Direction,
		Limit:               body.Limit,
		Cursor:              body.Cursor,
		GroupLimit:          body.GroupLimit,
		GroupUnfilteredKeys: body.GroupUnfilteredKeys,
		GroupColumns:        body.GroupColumns,
	}
	ok = true
	list := func(values *[]string, fits bool) *[]string {
		ok = ok && fits
		return values
	}
	params.Include = list(valuesOf(body.Include))
	params.ItemAttributes = list(valuesOf(body.ItemAttributes))
	params.GroupBy = list(valuesOf(body.GroupBy))
	params.GroupAttributes = list(valuesOf(body.GroupAttributes))
	if body.GroupSort != nil {
		params.GroupSort = new(QueryPathsGetParamsGroupSort(*body.GroupSort))
	}
	if body.GroupFigures != nil {
		params.GroupFigures = new(QueryPathsGetParamsGroupFigures(*body.GroupFigures))
	}
	if filter := body.Filter; filter != nil {
		params.StorageIds = list(valuesOf(filter.StorageIds))
		params.UnderPath = filter.UnderPath
		params.StrictlyUnder = filter.StrictlyUnder
		params.IncludeVarve = filter.IncludeVarve
		params.Query = filter.Query
		if machine := filter.Machine; machine != nil {
			params.Machine = &machine.ID
			params.MachinePath = machine.Path
		}
	}

	return params, ok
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

// valuesOf is the list of a body as the values of its parameter, and
// whether listOf reads them back as the list: an empty list is one empty
// value, and an element that is empty or holds a comma has no value.
func valuesOf[T ~string](list *[]T) (*[]string, bool) {
	if list == nil {
		return nil, true
	}
	if len(*list) == 0 {
		return &[]string{""}, true
	}
	values := make([]string, len(*list))
	for i, value := range *list {
		if value == "" || strings.Contains(string(value), ",") {
			return nil, false
		}
		values[i] = string(value)
	}
	return &values, true
}
