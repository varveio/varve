// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package fileuri

import (
	"net/url"
	"testing"
)

func TestWindowsFileURIRoundTrip(t *testing.T) {
	for path, want := range map[string]string{
		`C:\données partagées`:             "file:///C:/donn%C3%A9es%20partag%C3%A9es",
		`\\server\share\données partagées`: "file://server/share/donn%C3%A9es%20partag%C3%A9es",
		`\\server\share`:                   "file://server/share",
	} {
		got := FromPath(path)
		if got != want {
			t.Errorf("encode %q = %q, want %q", path, got, want)
		}
		parsed, err := url.Parse(got)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := NativePath(parsed); !ok || got != path {
			t.Errorf("decode %q = (%q, %v), want %q", want, got, ok, path)
		}
		if got, ok := LocatorPath(parsed); !ok || got != path {
			t.Errorf("locator %q = (%q, %v), want %q", want, got, ok, path)
		}
	}
}
