// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"net/url"
	"slices"

	"github.com/varveio/varve/internal/apierr"
)

// parameterRouter checks the query before the generated handler binds its
// parameters or reads a body. Routes absent from the table take no query.
type parameterRouter struct {
	*http.ServeMux
}

var queryParameters = map[string][]string{
	"GET /api/v1/public-bucket/usage":         {"uri", "s3_region", "depth", "sort", "view", "max_duration_seconds"},
	"GET /api/v1/public-bucket/file-patterns": {"uri", "s3_region", "max_duration_seconds"},
	"GET /api/v1/public-bucket/entries":       {"uri", "s3_region", "max_duration_seconds", "sort", "direction", "limit", "cursor"},
	"GET /api/v1/record":                      {"view", "location", "include", "under", "tag"},
	"GET /api/v1/storage/{storage}/usage":     append(slices.Clone(usageQueryParameters), "source", "max_duration_seconds", "anonymous"),
	"GET /api/v1/machines/{machine}/usage":    usageQueryParameters,

	"DELETE /api/v1/storage/{storage}/path":       {"force", "path"},
	"GET /api/v1/storage/{storage}/path":          {"path"},
	"PATCH /api/v1/storage/{storage}/path":        {"refresh", "path", "anonymous"},
	"POST /api/v1/storage/{storage}/path/refresh": {"path"},
	"POST /api/v1/storage/{storage}/path/relink":  {"path"},
	"GET /api/v1/storage/{storage}/paths":         {"under_path", "nearest_descendants", "sort", "direction", "limit", "cursor"},
	"GET /api/v1/tag-keys":                        {"include_varve", "limit", "cursor"},
	"GET /api/v1/tag-keys/{tag_key}/values":       {"include_varve", "basis", "limit", "cursor"},
	"GET /api/v1/storage/{storage}/entries":       {"path", "source", "sort", "direction", "max_duration_seconds", "anonymous", "limit", "cursor"},
	"GET /api/v1/storage":                         {"kind", "limit", "cursor"},
	"DELETE /api/v1/storage/{storage}":            {"force"},
	"PATCH /api/v1/storage/{storage}":             {"all_containers"},
	"GET /api/v1/machines":                        {"limit", "cursor"},
	"GET /api/v1/machines/{machine}/mounts":       {"all"},
	"GET /api/v1/cloud-accounts":                  {"limit", "cursor"},
	"GET /api/v1/inventories":                     {"storage", "status", "limit", "cursor"},
}

// usageQueryParameters are the parameters getUsage and
// getMachineUsage share.
var usageQueryParameters = []string{
	"path", "depth", "sort", "view", "include",
	"tag", "size_band", "extension", "modified_at_gte", "modified_at_lt", "resolution",
}

// singleValueQueryParameters are the query parameters refused when given
// more than once. Each has a Bind method, which the oapi-codegen runtime
// calls with the first value, dropping the rest, where it refuses any other
// single value given more than once. A new TimestampInput query parameter
// must be added here.
var singleValueQueryParameters = []string{"modified_at_gte", "modified_at_lt"}

func (mux parameterRouter) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	allowed := queryParameters[pattern]
	mux.ServeMux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			params, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				invalidRequest(w, r, err)
				return
			}
			for name, values := range params {
				if !slices.Contains(allowed, name) {
					writeError(w, apierr.New(apierr.CodeInvalidRequest, "unknown query parameter", map[string]any{"field": name}))
					return
				}
				if len(values) > 1 && slices.Contains(singleValueQueryParameters, name) {
					writeError(w, apierr.New(apierr.CodeInvalidRequest, "query parameter given more than once", map[string]any{"field": name}))
					return
				}
			}
		}

		handler(w, r)
	})
}
