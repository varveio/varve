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
		"storage_ids", "under_path", "strictly_under", "machine", "machine_path", "include_varve", "include_automatic", "query",
		"include", "sort", "item_attributes", "direction", "limit", "cursor",
		"group_by", "group_sort", "group_limit", "group_unfiltered_keys", "group_attributes", "group_figures", "group_columns",
		"facets", "facet_limit",
	}
}

// QueryPathsGet answers queryPaths asked in the query string. The
// parameters are read into the body queryPaths reads (Body),
// so the two forms share every rule, refusal and answer.
func (ops *operations) QueryPathsGet(ctx context.Context, request apiv1.QueryPathsGetRequestObject) (apiv1.QueryPathsGetResponseObject, error) {
	body := request.Params.Body()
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
