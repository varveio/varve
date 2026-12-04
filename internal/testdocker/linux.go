// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package testdocker checks Docker capabilities for integration tests.
package testdocker

import (
	"context"
	"testing"

	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
)

// RequireLinux skips the test if the Docker daemon cannot run Linux images.
// When required is true, an unavailable or incompatible daemon fails the test.
func RequireLinux(ctx context.Context, t *testing.T, required bool) {
	t.Helper()
	if !required {
		testcontainers.SkipIfProviderIsNotHealthy(t)
	}

	docker, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		t.Fatalf("connect to Docker: %v", err)
	}
	defer docker.Close()

	info, err := docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		t.Fatalf("read Docker daemon info: %v", err)
	}
	if info.Info.OSType != "linux" {
		if required {
			t.Fatalf("Docker daemon reports OSType %q; this test requires Linux containers", info.Info.OSType)
		}
		t.Skipf("Docker daemon reports OSType %q; this test requires Linux containers", info.Info.OSType)
	}
}
