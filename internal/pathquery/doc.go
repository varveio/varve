// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package pathquery reads a filter written in Varve's search syntax and
// evaluates what the filter's other members cannot express.
//
// A query is a filter in Varve's search syntax, the text of the UI's
// search bar and of the CLI's --query:
//
//	env:prod @task.exit-code:137,143 -stage:tmp size:>10GiB sigma
//
// The rules are in api/v1/spec/api/schemas/PathFilter.md#query. A usage
// report's query takes the same syntax with a table of its own fields,
// those of a file (UsageQueryParam.md beside it): Parse reads a paths
// query and ParseFiles a usage report's, with one parser. lex.go
// and parse.go read the text into a tree; lower.go and bounds.go turn the
// tree into filter members, and lower_condition.go into a condition for
// what the members cannot express.
package pathquery
