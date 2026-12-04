// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package fileuri

import (
	"net/url"
	"testing"
)

func TestPOSIXLocatorPathPreservesPathWithAuthority(t *testing.T) {
	locator := &url.URL{Scheme: "file", Host: "server", Path: "/work/data"}
	if path, ok := LocatorPath(locator); !ok || path != locator.Path {
		t.Errorf("locator path = (%q, %v), want %q", path, ok, locator.Path)
	}
}
