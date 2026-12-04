// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package fileuri

import (
	"net/url"
	"testing"
)

func TestDecodeUNCRejectsEmptyQuery(t *testing.T) {
	const locator = "file://server/share?"
	u, err := url.Parse(locator)
	if err != nil {
		t.Fatal(err)
	}

	if host, sharePath, ok := DecodeUNC(u); ok {
		t.Fatalf("DecodeUNC(%q) = (%q, %q, true), want refusal", locator, host, sharePath)
	}
}
