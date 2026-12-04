// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package fragment names contract source files for the splitter and reference pages.
package fragment

import "strings"

// CLI returns the path under api/v1/cli for a section or one of its named entries.
func CLI(section, key string) string {
	switch section {
	case "commands", "errors", "topics":
		return section + "/" + strings.ReplaceAll(key, " ", "-") + ".yaml"
	default:
		return section + ".yaml"
	}
}

var routeName = strings.NewReplacer("/", "-", "{", "by-", "}", "", "_", "-")

// OpenAPIPath returns the path under api/v1/openapi for an HTTP route.
func OpenAPIPath(route string) string {
	name := routeName.Replace(strings.TrimPrefix(route, "/"))
	if name == "" {
		name = "root"
	}
	return "paths/" + name + ".yaml"
}
