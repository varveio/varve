// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

const unionPath = schemaDir + "StorageSettings.yaml"

func TestCheckRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*testing.T, fstest.MapFS, string) string
		want string
	}{
		{"stale", func(t *testing.T, dir fstest.MapFS, contract string) string {
			changeFragment(t, dir, "gcs.yaml", "bucket: example-results", "bucket: another-example")
			return contract
		}, "stale provider regions"},
		{"missing", func(_ *testing.T, dir fstest.MapFS, contract string) string {
			delete(dir, "gcs.yaml")
			return contract
		}, "stale provider regions"},
		{"unlisted", func(_ *testing.T, dir fstest.MapFS, contract string) string {
			dir["unlisted.yaml"] = dir["gcs.yaml"]
			return contract
		}, `unlisted.yaml: expected member "unlisted", got "gcs"`},
		{"duplicate_member", func(t *testing.T, dir fstest.MapFS, contract string) string {
			changeFragment(t, dir, "azure_blob.yaml", "member: azure_blob", "member: gcs")
			return contract
		}, `expected member "azure_blob", got "gcs"`},
		{"duplicate_scheme", func(t *testing.T, dir fstest.MapFS, contract string) string {
			changeFragment(t, dir, "gcs.yaml", "scheme: gs", "scheme: s3")
			return contract
		}, `duplicate scheme "s3"`},
		{"duplicate_order", func(t *testing.T, dir fstest.MapFS, contract string) string {
			changeFragment(t, dir, "gcs.yaml", "order: 2", "order: 1")
			return contract
		}, `duplicate order "1"`},
		{"duplicate_stored", func(t *testing.T, dir fstest.MapFS, contract string) string {
			changeFragment(t, dir, "gcs.yaml", "stored: gcs", "stored: s3")
			return contract
		}, `duplicate stored "s3"`},
		{"identity_not_required", func(t *testing.T, dir fstest.MapFS, contract string) string {
			changeFragment(t, dir, "gcs.yaml", "identity: [bucket]", "identity: [location]")
			return contract
		}, `identity member "location" is not a required member`},
		{"repeated_identity", func(t *testing.T, dir fstest.MapFS, contract string) string {
			changeFragment(t, dir, "gcs.yaml", "identity: [bucket]", "identity: [bucket, bucket]")
			return contract
		}, `gcs.yaml: identity member "bucket" is repeated`},
		{"identity_not_string", func(t *testing.T, dir fstest.MapFS, contract string) string {
			changeFragment(t, dir, "gcs.yaml", "          bucket:\n            type: string\n", "          bucket:\n            type: integer\n")
			return contract
		}, `gcs.yaml: identity member "bucket" of NewGCSBucket is not a non-nullable string`},
		{"duplicate_add_flag", func(t *testing.T, dir fstest.MapFS, contract string) string {
			changeFragment(t, dir, "gcs.yaml", "name: gcs-data-location", "name: s3-profile")
			return contract
		}, `s3.yaml: duplicate add flag "s3-profile" also declared in gcs.yaml`},
		{"unknown_slot", func(_ *testing.T, _ fstest.MapFS, contract string) string {
			return strings.Replace(contract, "# providers:begin read-any-of", "# providers:begin other", 1)
		}, `unknown provider slot "other"`},
		{"unmatched_end", func(_ *testing.T, _ fstest.MapFS, contract string) string {
			return strings.Replace(contract, "# providers:begin read-any-of\n", "", 1)
		}, `unmatched provider end marker for "read-any-of"`},
		{"unmatched_begin", func(_ *testing.T, _ fstest.MapFS, contract string) string {
			return strings.Replace(contract, "# providers:end read-any-of\n", "", 1)
		}, `unmatched provider begin marker for "read-any-of"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, contract := fixture(t)
			before := tc.edit(t, dir, contract)
			repo := writeFixture(t, dir, before)
			path := filepath.Join(repo, unionPath)

			err := run(repo, true)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
			if after := readText(t, path); after != before {
				t.Fatal("check rewrote the contract")
			}
		})
	}
}

// TestNewFragmentJoinsEnum adds a provider by its description alone: the
// Provider enum and every region gain it, in its order.
func TestNewFragmentJoinsEnum(t *testing.T) {
	dir, contract := fixture(t)
	dir["examplestore.yaml"] = &fstest.MapFile{Data: []byte(strings.NewReplacer(
		"member: gcs", "member: examplestore", "order: 2", "order: 4", "stored: gcs", "stored: examplestore",
		"scheme: gs", "scheme: ex", "GCS", "Example", "gcs-", "ex-").Replace(string(dir["gcs.yaml"].Data)))}
	repo := writeFixture(t, dir, contract)

	if err := run(repo, false); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		schemaDir + "StorageProtocol.yaml":    "enum: [s3, gcs, azure_blob, examplestore]",
		apiIndex:                              "components/schemas/settings-schemas.yaml#/ExampleSettings",
		schemaDir + "NewStorageSettings.yaml": "  - $ref: 'create-schemas.yaml#/NewExampleBucket'",
		schemaDir + "settings-schemas.yaml":   "ExampleSettings:",
		schemaDir + "create-schemas.yaml":     "NewExampleBucket:",
		schemaDir + "patch-schemas.yaml":      "ExamplePatch:",
		commandsDir + "storage-add.yaml":      "name: ex-data-location",
		commandsDir + "storage-edit.yaml":     "name: ex-data-location",
	} {
		if !strings.Contains(readText(t, filepath.Join(repo, path)), want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
	if err := run(repo, true); err != nil {
		t.Fatal(err)
	}
}

func TestRewriteInPlace(t *testing.T) {
	dir, contract := fixture(t)
	want := "# keep leading whitespace \t\r\n" + contract + "# keep last line without newline"
	begin := strings.Index(want, "# providers:begin read-any-of\n") + len("# providers:begin read-any-of\n")
	end := strings.Index(want, "# providers:end read-any-of\n")
	repo := writeFixture(t, dir, want[:begin]+"invalid YAML: [\n"+want[end:])
	path := filepath.Join(repo, unionPath)

	if err := run(repo, false); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != want {
		t.Fatal("rewrite failed to restore the region while preserving all other bytes")
	}
	if err := run(repo, true); err != nil {
		t.Fatal(err)
	}
}

func TestRunRefusesSymlinksOutsideRepository(t *testing.T) {
	for _, name := range []string{unionPath, providersPath} {
		t.Run(filepath.Base(name), func(t *testing.T) {
			dir, contract := fixture(t)
			changeFragment(t, dir, "gcs.yaml", "bucket: example-results", "bucket: another-example")
			repo := writeFixture(t, dir, contract)
			path := filepath.Join(repo, name)
			outside := filepath.Join(t.TempDir(), filepath.Base(name))
			if err := os.Rename(path, outside); err != nil {
				t.Fatal(err)
			}
			target, err := filepath.Rel(filepath.Dir(path), outside)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}

			err = run(repo, false)
			var pathErr *fs.PathError
			if !errors.As(err, &pathErr) {
				t.Errorf("expected a filesystem error for %s, got %v", name, err)
			}
			if name == unionPath && readText(t, outside) != contract {
				t.Error("generation rewrote the outside contract")
			}
		})
	}
}

func fixture(t *testing.T) (fstest.MapFS, string) {
	t.Helper()
	dir := fstest.MapFS{}
	for _, name := range []string{"s3.yaml", "gcs.yaml", "azure_blob.yaml"} {
		dir[name] = &fstest.MapFile{Data: []byte(readText(t, "../../../api/v1/providers/"+name))}
	}
	return dir, readText(t, "../../../"+unionPath)
}

func changeFragment(t *testing.T, dir fstest.MapFS, name, before, after string) {
	t.Helper()
	original := string(dir[name].Data)
	changed := strings.ReplaceAll(original, before, after)
	if changed == original {
		t.Fatalf("%s does not contain %q", name, before)
	}
	dir[name] = &fstest.MapFile{Data: []byte(changed)}
}

func writeFixture(t *testing.T, fragments fstest.MapFS, contract string) string {
	t.Helper()
	repo := t.TempDir()
	dir := filepath.Join(repo, providersPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, file := range fragments {
		if err := os.WriteFile(filepath.Join(dir, name), file.Data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths := make([]string, 0, len(slots)+3)
	for path := range slots {
		paths = append(paths, path)
	}
	for _, group := range slots[apiIndex] {
		paths = append(paths, schemaDir+group+".yaml")
	}
	for _, path := range paths {
		dest := filepath.Join(repo, path)
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, []byte(readText(t, "../../../"+path)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, unionPath), []byte(contract), 0o600); err != nil {
		t.Fatal(err)
	}
	return repo
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestGeneratedSchemaHeaders(t *testing.T) {
	dir, _ := fixture(t)
	providers, err := readFragments(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, outputs, err := render(providers)
	if err != nil {
		t.Fatal(err)
	}
	// Read the checkout's attributes even when testing a source archive.
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte(readText(t, "../../../.gitattributes")), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s (%v)", out, err)
	}
	for _, group := range []string{"settings-schemas", "create-schemas", "patch-schemas"} {
		path := schemaDir + group + ".yaml"
		if !strings.HasPrefix(string(outputs[path]), "# Generated by providergen from api/v1/providers/*.yaml. Edit those.\n") {
			t.Errorf("missing generated header in %s", path)
		}
		cmd := exec.CommandContext(t.Context(), "git", "check-attr", "linguist-generated", "--", path)
		cmd.Dir = repo
		if output, err := cmd.Output(); err != nil || string(output) != path+": linguist-generated: true\n" {
			t.Errorf("%s attribute: %s (%v)", path, output, err)
		}
	}
}
