// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"runtime"
	"strings"
)

// lookupVariable is the value of the variable name in environment, the
// last one when it is there more than once, as a child started in
// environment reads it, or "" when it is not there.
func lookupVariable(environment []string, name string) string {
	value := ""
	for _, variable := range environment {
		if found, rest, ok := strings.Cut(variable, "="); ok && sameVariable(found, name) {
			value = rest
		}
	}
	return value
}

// sameVariable reports whether two variable names name one variable:
// whatever their case on Windows, spelled the same elsewhere.
func sameVariable(one, two string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(one, two)
	}
	return one == two
}
