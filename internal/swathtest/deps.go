// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// RefuseDependencies fails t if pkg, outside its tests, depends on one of
// refused, a package path of this module, or on a package below one,
// directly or through another package, as go list -deps reports its
// dependencies, or if it does not depend on internal/storage. go list
// reports one build configuration at a time, so it asks for each the
// repository builds and vets: linux, windows and darwin, and linux with the
// pathsummarybench tag. A configuration it does not ask for is not
// covered.
func RefuseDependencies(t *testing.T, pkg string, refused ...string) {
	t.Helper()
	goCommand, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the go command, to list the dependencies: %v", err)
	}
	for _, configuration := range []struct {
		goos string
		tags string
	}{{"linux", ""}, {"windows", ""}, {"darwin", ""}, {"linux", "pathsummarybench"}} {
		command := exec.CommandContext(t.Context(), goCommand, "list", "-deps", "-tags="+configuration.tags, pkg)
		command.Env = append(os.Environ(), "GOOS="+configuration.goos)
		output, err := command.Output()
		if err != nil {
			t.Fatalf("go list -deps for %s %s: %v", configuration.goos, configuration.tags, err)
		}

		deps := strings.Fields(string(output))
		if !slices.Contains(deps, "github.com/varveio/varve/internal/storage") {
			t.Fatalf("go list -deps for %s %s listed %d packages without internal/storage: %q", configuration.goos, configuration.tags, len(deps), output)
		}
		for _, dep := range deps {
			for _, path := range refused {
				if dep == path || strings.HasPrefix(dep, path+"/") {
					t.Errorf("%s depends on %s for %s %s", pkg, dep, configuration.goos, configuration.tags)
				}
			}
		}
	}
}
