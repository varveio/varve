// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"

	"github.com/varveio/varve/internal/apiv1"
)

// maxGetAddress is the longest request target, in bytes, base path, path
// and query string included, at which a query of paths is asked with GET
// (MAX_GET_ADDRESS in ui/src/api/v1/query.ts).
const maxGetAddress = 2000

// queryPaths asks one page of query and returns its answer and the bytes
// it came in. Through a server it asks queryPathsGet, whose answer a cache
// in front of the server can keep, when the request target, the path and
// the query string, is at most maxGetAddress bytes and the parameters
// carry the query, and queryPaths otherwise; the answer is the
// same, and a cursor of either reads the next page in both. On the record
// itself it asks queryPaths.
func (s *session) queryPaths(ctx context.Context, query apiv1.PathQuery) (*apiv1.PathQueryResult, []byte, error) {
	params, get, err := s.pathsGet(query)
	if err != nil {
		return nil, nil, err
	}
	if get {
		response, err := s.client.QueryPathsGetWithResponse(ctx, &params)
		if err != nil {
			return nil, nil, err
		}
		if response.JSON200 == nil {
			return nil, nil, unexpected(response.Status())
		}
		return response.JSON200, response.Body, nil
	}

	response, err := s.client.QueryPathsWithResponse(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	if response.JSON200 == nil {
		return nil, nil, unexpected(response.Status())
	}
	return response.JSON200, response.Body, nil
}

// pathsGet is query as the parameters of queryPathsGet, and whether the
// command asks it so: through a server, for a query those parameters carry
// (apiv1.QueryPathsGetParamsOf), with an address short enough. The
// address is measured on the request the generated client builds; the
// client then builds and sends it again, through its request editors
// (--verbose among them), which a request built here would bypass.
func (s *session) pathsGet(query apiv1.PathQuery) (apiv1.QueryPathsGetParams, bool, error) {
	if s.endpoint == "" {
		return apiv1.QueryPathsGetParams{}, false, nil
	}
	client, ok := s.client.ClientInterface.(*apiv1.Client)
	if !ok {
		return apiv1.QueryPathsGetParams{}, false, fmt.Errorf("the client of %s cannot measure an address", redactedEndpoint(s.endpoint))
	}
	params, ok := apiv1.QueryPathsGetParamsOf(query)
	if !ok {
		return apiv1.QueryPathsGetParams{}, false, nil
	}
	request, err := apiv1.NewQueryPathsGetRequest(client.Server, &params)
	if err != nil {
		return apiv1.QueryPathsGetParams{}, false, err
	}
	return params, len(request.URL.RequestURI()) <= maxGetAddress, nil
}
