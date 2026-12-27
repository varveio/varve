// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// Body is the queryPaths body that params ask, as queryPathsGet reads them:
// each member of the body is the parameter of its name, a member of filter
// without the prefix, and filter.machine is machine and machine_path. A
// list is its parameter given once per element, in order, and one empty
// value is the empty list. A body with no filter parameter has no filter.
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
	filter.IncludeAutomatic = params.IncludeAutomatic
	filter.Query = params.Query

	body := PathQuery{
		Sort:                params.Sort,
		Direction:           params.Direction,
		Limit:               params.Limit,
		Cursor:              params.Cursor,
		GroupLimit:          params.GroupLimit,
		GroupUnfilteredKeys: params.GroupUnfilteredKeys,
		GroupColumns:        params.GroupColumns,
		FacetLimit:          params.FacetLimit,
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
	if params.Facets != nil {
		body.Facets = new(listOf[Key](*params.Facets))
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
// such parameters when one of its lists is exactly [""], whose one empty
// value is read as the empty list: it is asked with queryPaths, which
// refuses it, as every list refuses an empty element.
//
// Build the parameters of the generated client's QueryPathsGet with it,
// never by hand: that client writes both [] and [""] as one empty value,
// which the server reads as [], so a hand-built [""] would be answered as
// [] instead of refused.
func QueryPathsGetParamsOf(body PathQuery) (params QueryPathsGetParams, ok bool) {
	params = QueryPathsGetParams{
		Sort:                body.Sort,
		Direction:           body.Direction,
		Limit:               body.Limit,
		Cursor:              body.Cursor,
		GroupLimit:          body.GroupLimit,
		GroupUnfilteredKeys: body.GroupUnfilteredKeys,
		GroupColumns:        body.GroupColumns,
		FacetLimit:          body.FacetLimit,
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
	params.Facets = list(valuesOf(body.Facets))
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
		params.IncludeAutomatic = filter.IncludeAutomatic
		params.Query = filter.Query
		if machine := filter.Machine; machine != nil {
			params.Machine = &machine.ID
			params.MachinePath = machine.Path
		}
	}

	return params, ok
}

// listOf is the values of a list parameter as the list of a body: one
// empty value is the empty list.
func listOf[T ~string, V ~string](values []V) []T {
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
// whether listOf reads them back as the list: the empty list is one empty
// value, and [""] has no values.
func valuesOf[T ~string](list *[]T) (*[]string, bool) {
	if list == nil {
		return nil, true
	}
	if len(*list) == 0 {
		return &[]string{""}, true
	}
	if len(*list) == 1 && (*list)[0] == "" {
		return nil, false
	}
	values := make([]string, len(*list))
	for i, value := range *list {
		values[i] = string(value)
	}
	return &values, true
}
