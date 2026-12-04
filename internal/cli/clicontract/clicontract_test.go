// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package clicontract

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// load is Load of a contract whose text is text.
func load(t *testing.T, text string) (*Contract, error) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "cli.yaml")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}

	return Load(path)
}

func TestTopicNamesFollowAnAlias(t *testing.T) {
	spec, err := load(t, "written: &topics\n  targets: a\n  output: b\ntopics: *topics\n")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := []string{"targets", "output"}; !slices.Equal(spec.TopicNames, want) {
		t.Errorf("TopicNames = %q, want %q", spec.TopicNames, want)
	}
}

func TestTopicNamesThatAreNotTheTopicsAreAnError(t *testing.T) {
	text := "written: &topics\n  targets: a\n  output: b\ntopics:\n  <<: *topics\n  output: c\n"
	if _, err := load(t, text); err == nil {
		t.Errorf("Load with topics merged from an anchor: accepted")
	}
}
