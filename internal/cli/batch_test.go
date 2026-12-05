// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestReadPathFileOneObject checks that anything after the one object,
// a closing delimiter included, is refused before a batch is sent.
func TestReadPathFileOneObject(t *testing.T) {
	for _, content := range []string{
		`{"items":[{"path":"child"}]}]`,
		`{"items":[{"path":"child"}]}}`,
		`{"items":[{"path":"child"}]} {"items":[]}`,
	} {
		if _, err := readPathFile("-", strings.NewReader(content)); err == nil {
			t.Errorf("%s was taken as one JSON object", content)
		}
	}

	file := filepath.Join(t.TempDir(), "paths.json")
	if err := os.WriteFile(file, []byte("{\"items\":[{\"path\":\"child\"}]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPathFile(file, nil); err != nil {
		t.Errorf("one object and a newline: %v", err)
	}
}

// TestPathFileBodyJoinsStringsOnly checks that only a path written as a
// JSON string is joined to the target's path; any other value is sent as
// written, for the operation to refuse.
func TestPathFileBodyJoinsStringsOnly(t *testing.T) {
	file, err := readPathFile("-", strings.NewReader(`{"items":[{"path":"child"},{"path":null,"description":"changed"},{"path":7},{"description":"no path"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	at := resolved{storage: apiv1.Storage{Kind: apiv1.StorageKindFilesystem}, path: "parent"}

	body, err := file.body(at, false, false, false)
	if err != nil {
		t.Fatal(err)
	}

	want := `{"items":[{"path":"parent/child"},{"path":null,"description":"changed"},{"path":7},{"description":"no path"}]}`
	if !sameJSON(t, string(body), want) {
		t.Errorf("body %s, want %s", body, want)
	}
}

// TestPathFilePreservesNullItems checks that FILE's items are sent as
// written when they are null or hold a null item, for the operation to
// refuse (cli.yaml, register -f).
func TestPathFilePreservesNullItems(t *testing.T) {
	for _, input := range []string{`{"items":null}`, `{"items":[null]}`} {
		file, err := readPathFile("-", strings.NewReader(input))
		if err != nil {
			t.Fatal(err)
		}
		body, err := file.body(resolved{}, false, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if !sameJSON(t, string(body), input) {
			t.Errorf("body %s, want %s", body, input)
		}
	}
}
