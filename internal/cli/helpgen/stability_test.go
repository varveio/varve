// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/buildinfo"
)

func TestStabilitySectionIsTheFileUnderThePageHeading(t *testing.T) {
	rules := "# Stability\n\nStable.\n\n## Scripts\n\n```sh\n# a comment\n```\n"

	got, err := stabilitySection(rules)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Stable.\n\n### Scripts\n\n```sh\n# a comment\n```\n"; got != want {
		t.Errorf("stabilitySection = %q, want %q", got, want)
	}

	linked := "# Stability\n\nSee [*Help*](help.md), [the file](../../cli.yaml), [the API](../api/README.md#stability),\n[here](#scripts) and [there](https://example.com/a).\n"
	got, err = stabilitySection(linked)
	if err != nil {
		t.Fatal(err)
	}
	if want := "See [*Help*](../../api/v1/spec/cli/help.md), [the file](../../api/v1/cli.yaml), [the API](../../api/v1/spec/api/README.md#stability),\n[here](#scripts) and [there](https://example.com/a).\n"; got != want {
		t.Errorf("stabilitySection = %q, want %q", got, want)
	}

	if _, err := stabilitySection("# Help\n\nPages.\n"); err == nil {
		t.Error("stabilitySection read a file that is not the Stability rules")
	}
}

func TestStabilityPageNamesTheReleaseTheBuildIs(t *testing.T) {
	edition, ok := strings.CutSuffix(buildinfo.DevelopmentVersion, "-dev")
	if !ok {
		t.Fatalf("development version %q has no -dev mark", buildinfo.DevelopmentVersion)
	}

	page, err := stabilityPage("# Stability\n\nStable.\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := "\nRelease edition: " + edition + ".\n"; !strings.Contains(page, want) {
		t.Errorf("the page does not hold %q:\n%s", want, page)
	}
}
