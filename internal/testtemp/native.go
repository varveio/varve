// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testtemp

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// RequireNative names the environment variable that lists, separated by
// commas, the systems (runtime.GOOS) on which SkipUnlessNative fails.
const RequireNative = "VARVE_REQUIRE_NATIVE"

// SkipUnlessNative skips the test for a fixture this host cannot make. It
// fails the test instead where RequireNative names this system, so a job
// that sets it proves the test ran.
func SkipUnlessNative(t testing.TB, format string, args ...any) {
	t.Helper()

	for _, system := range strings.Split(os.Getenv(RequireNative), ",") {
		if strings.TrimSpace(system) == runtime.GOOS {
			t.Fatalf(RequireNative+" names "+runtime.GOOS+", and the test cannot run: "+format, args...)
		}
	}
	t.Skipf(format, args...)
}
