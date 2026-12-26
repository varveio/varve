// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"net"
	"os"
	"strings"

	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testtemp"
)

// Setup prepares the process of a test binary of the listing readers, from
// its TestMain before any test runs. Every host resolves but those of
// .invalid (FixtureHosts). AWS_CA_BUNDLE is unset, as a CA bundle from the
// machine's environment makes the SDK refuse the client of a fixture that
// serves S3 over plain HTTP. The temporary folder is resolved
// (testtemp.Resolve).
func Setup() {
	swathsource.UseHostLookup(FixtureHosts)
	os.Unsetenv("AWS_CA_BUNDLE")
	testtemp.Resolve()
}

// EveryFolderIsAMount locates directory as the top of its own mount.
func EveryFolderIsAMount(_ context.Context, directory string) (mounts.Location, error) {
	return mounts.Location{Point: directory}, nil
}

// FixtureHosts answers a host of the reserved domain .invalid as one that
// does not exist, and any other with an address, asking no resolver.
func FixtureHosts(_ context.Context, host string) ([]string, error) {
	if strings.HasSuffix(host, ".invalid") {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}

	return []string{"192.0.2.1"}, nil
}
