// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSettingsFollowFragments writes the settings file from the fragments,
// then finds it stale once a fragment's create schema gains a member.
func TestSettingsFollowFragments(t *testing.T) {
	dir, contract := fixture(t)
	repo := writeFixture(t, dir, contract)
	if err := os.MkdirAll(filepath.Join(repo, filepath.Dir(settingsPath)), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := runSettings(repo, false); err != nil {
		t.Fatal(err)
	}
	if err := runSettings(repo, true); err != nil {
		t.Fatalf("check after a write: %v", err)
	}
	if got := readText(t, filepath.Join(repo, settingsPath)); !strings.Contains(got, `{name: "bucket", required: true}, {name: "location"}`) {
		t.Fatalf("settings file lacks the GCS create members:\n%s", got)
	}

	path := filepath.Join(repo, providersPath, "gcs.yaml")
	fragment := readText(t, path)
	changed := strings.Replace(fragment, "          location_type:\n            $ref: 'settings-schemas.yaml#/GCSLocationType'\n          data_locations:\n            type: array\n            minItems: 2",
		"          location_type:\n            $ref: 'settings-schemas.yaml#/GCSLocationType'\n          extra:\n            type: string\n          data_locations:\n            type: array\n            minItems: 2", 1)
	if changed == fragment {
		t.Fatal("gcs.yaml does not hold the create members this test edits")
	}
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSettings(repo, true); err == nil || !strings.Contains(err.Error(), "is stale") {
		t.Fatalf("check of a stale settings file: %v", err)
	}
}
