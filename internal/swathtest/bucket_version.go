// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathtest

import "github.com/varveio/varve/internal/testobjectstore"

// LakeObjects are the objects every Bucket test starts from: keys at, in,
// beside and above a/b/, in three storage classes.
func LakeObjects() map[string]testobjectstore.Object {
	return map[string]testobjectstore.Object{
		"a":        {Size: 1, Class: "STANDARD"},
		"a/b":      {Size: 3, Class: "STANDARD"},
		"a/b/":     {Size: 0, Class: "STANDARD"},
		"a/b/keep": {Size: 5, Class: "STANDARD"},
		"a/b/old":  {Size: 7, Class: "GLACIER"},
		"a/b.txt":  {Size: 13, Class: "STANDARD"},
		"a/b0":     {Size: 2, Class: "STANDARD"},
		"a/c/x":    {Size: 17, Class: "GLACIER"},
		"e/f/only": {Size: 29, Class: "STANDARD_IA"},
		"z":        {Size: 19, Class: "STANDARD_IA"},
	}
}
