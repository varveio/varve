// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func splitFixture(t *testing.T, data string) files {
	t.Helper()
	_, tree, err := splitContract(data)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// TestCommittedBundles checks the authoring trees before any generator runs.
func TestCommittedBundles(t *testing.T) {
	parent := filepath.Join("..", "..", "api", "v1")
	for _, kind := range []string{"cli", "openapi"} {
		t.Run(kind, func(t *testing.T) {
			tree, err := loadTree(parent, kind)
			if err != nil {
				t.Fatal(err)
			}
			body, err := bundleContract(kind, tree)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(parent, kind+".yaml")
			current, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if body != string(current) {
				t.Fatalf("%s differs from its authoring tree; run make generate", path)
			}
		})
	}
}

func TestRealContracts(t *testing.T) {
	dir := t.TempDir()
	for _, kind := range []string{"cli", "openapi"} {
		t.Run(kind, func(t *testing.T) {
			file := filepath.Join("..", "..", "api", "v1", kind+".yaml")
			original, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := run(t.Context(), []string{"split", "--out", dir, file}, io.Discard); err != nil {
				t.Fatal(err)
			}
			tree, err := loadTree(dir, kind)
			if err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(tree, splitFixture(t, string(original))) {
				t.Fatal("split changed fragment paths or contents")
			}
			for name, data := range tree {
				if _, err := parse(data); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				// Both ends of every provider slot must reach the same authoring file.
				var active string
				for line := range strings.Lines(data) {
					switch {
					case strings.HasPrefix(line, "# providers:begin "):
						if active != "" {
							t.Fatalf("%s: nested %s", name, line)
						}
						active = strings.TrimPrefix(line, "# providers:begin ")
					case strings.HasPrefix(line, "# providers:end "):
						if active != strings.TrimPrefix(line, "# providers:end ") {
							t.Fatalf("%s: unmatched %s", name, line)
						}
						active = ""
					}
				}
				if active != "" {
					t.Fatalf("%s: missing end of %s", name, active)
				}
			}
			if kind == "openapi" {
				for _, parent := range []string{dir, filepath.Dir(file)} {
					index := filepath.Join(parent, kind, apiIndex)
					loader := openapi3.NewLoader()
					loader.IsExternalRefsAllowed = true
					doc, err := loader.LoadFromFile(index)
					if err != nil {
						t.Fatalf("%s: %v", index, err)
					}
					if err := doc.Validate(t.Context()); err != nil {
						t.Fatalf("%s: %v", index, err)
					}
				}
			}
			out := t.TempDir()
			if err := run(t.Context(), []string{"bundle", "--tree", dir, "--out", out, kind}, io.Discard); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(out, kind+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(original, got) {
				t.Fatal("bundle differs from working-tree contract")
			}
		})
	}
}

const smallCLI = `cli: test
flags:
  force: &force
    name: force
    help: Force it
commands:
  - name: show
    summary: Show one
    flags:
      - *force
      - <<: *force
        help: Force once
  - name: list
    summary: List all
topics:
  output: |
    Print a result.
`

const smallAPI = `openapi: 3.0.3
info: {title: Trial, version: "1"}
paths:
  /pets:
    get:
      parameters:
        - $ref: '#/components/parameters/Filter'
      responses:
        '200': {$ref: '#/components/responses/Names'}
components:
  parameters:
    Filter:
      name: filter
      in: query
      schema: {type: array, items: {type: string}}
      examples:
        last: {$ref: '#/components/examples/Last'}
  responses:
    Names:
      description: Names of pets
      content:
        application/json:
          examples:
            names: {$ref: '#/components/examples/First'}
            more: {$ref: '#/components/examples/More'}
  schemas:
    Pet:
      type: object
      properties:
        name: {type: string}
    Name: {$ref: "#/components/schemas/Pet/properties/name"}
  examples:
    First:
      value: &names [cat, dog]
    Other: {value: {$ref: literal-data}}
    Last:
      value: *names
    More: {value: [rabbit]}
`

func TestEditedSources(t *testing.T) {
	tree := splitFixture(t, smallCLI)
	if !strings.Contains(tree["commands/show.yaml"], "      - {use_flag: force}\n      - use_flag: force\n        help: Force once") {
		t.Fatal(tree["commands/show.yaml"])
	}
	tree["cli.yaml"] = "cli: test # edited" // an editor omitted the fragment's final newline
	tree["flags.yaml"] = strings.ReplaceAll(tree["flags.yaml"], "Force it", "Force now")
	got, err := bundleContract("cli", tree)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer("cli: test", "cli: test # edited", "Force it", "Force now").Replace(smallCLI)
	if got != bundleHeader("cli")+want {
		t.Fatalf("edited CLI:\n%s", got)
	}

	tree = splitFixture(t, smallAPI)
	if got := tree["components/schemas/Name.yaml"]; got != "{$ref: \"Pet.yaml#/properties/name\"}\n" {
		t.Fatalf("relative ref: %s", got)
	}
	for _, ref := range []string{
		"parameters.yaml#/Filter", "responses.yaml#/Names",
		"examples/Names.yaml#/First", "examples/Names.yaml#/Last", "examples/Names.yaml#/More",
		"examples/unreferenced.yaml#/Other",
	} {
		if !strings.Contains(tree[apiIndex], ref) {
			t.Errorf("root is missing %s", ref)
		}
	}
	tree["components/parameters.yaml"] = strings.ReplaceAll(tree["components/parameters.yaml"], "name: filter", "name: search")
	tree["components/examples/Names.yaml"] = strings.ReplaceAll(tree["components/examples/Names.yaml"], "[rabbit]", "[ferret]")
	tree["components/schemas/Pet.yaml"] = strings.ReplaceAll(tree["components/schemas/Pet.yaml"], "type: string", "type: integer")
	api, err := bundleSource("openapi", tree)
	if err != nil {
		t.Fatal(err)
	}
	got = api.block(0, len(api.lines))
	want = strings.NewReplacer("name: filter", "name: search", "[rabbit]", "[ferret]", "name: {type: string}", "name: {type: integer}").Replace(smallAPI)
	if got != bundleHeader("openapi")+want {
		t.Fatalf("edited API:\n%s", got)
	}
	if err := validate(t.Context(), api); err != nil {
		t.Fatal(err)
	}
}

func TestBundleHeader(t *testing.T) {
	for kind, fixture := range map[string]string{"cli": smallCLI, "openapi": smallAPI} {
		t.Run(kind, func(t *testing.T) {
			legacy := "# authored comment\n" + fixture
			oldHeader := "# Generated by make generate from api/v1/" + kind + "/. Do not edit: change those files and run make generate.\n"
			headed := "# Generated bundle for tools. Do not edit or read by hand: the sources are the files under api/v1/" + kind + "/ (run make generate).\n" + legacy
			tree := splitFixture(t, headed)
			if !maps.Equal(tree, splitFixture(t, legacy)) || !maps.Equal(tree, splitFixture(t, oldHeader+legacy)) {
				t.Fatal("the generated header changed the authoring tree")
			}
			got, err := bundleContract(kind, tree)
			if err != nil {
				t.Fatal(err)
			}
			if got != headed {
				t.Fatal("the headed bundle did not round-trip byte for byte")
			}
			for _, base := range []string{legacy, oldHeader + legacy} {
				var report strings.Builder
				if err := compare(&report, kind, base, got); err != nil || !strings.Contains(report.String(), "only the generated header differs") {
					t.Fatalf("compare: %v: %s", err, &report)
				}
			}
		})
	}
}

func TestRejectTree(t *testing.T) {
	testCases := []struct {
		name, kind, want string
		change           func(files)
	}{
		{"missing index", "cli", "missing index", func(f files) { delete(f, cliIndex) }},
		{"missing fragment", "cli", "missing indexed", func(f files) { delete(f, "commands/show.yaml") }},
		{"duplicate reference", "cli", "duplicate indexed", func(f files) {
			f[cliIndex] = strings.ReplaceAll(f[cliIndex], "commands/list.yaml", "commands/show.yaml")
		}},
		{"duplicate command", "cli", "duplicate command", func(f files) { f["commands/list.yaml"] = f["commands/show.yaml"] }},
		{"duplicate yaml key", "cli", "duplicate key", func(f files) { f["cli.yaml"] += "cli: repeated\n" }},
		{"unindexed", "cli", "unindexed file", func(f files) { f["forgotten.txt"] = "unused" }},
		{"parent escape", "cli", "escaping", func(f files) { f[cliIndex] = strings.ReplaceAll(f[cliIndex], "commands/list.yaml", "../list.yaml") }},
		{"absolute path", "cli", "escaping", func(f files) { f[cliIndex] = strings.ReplaceAll(f[cliIndex], "commands/list.yaml", "/tmp/list.yaml") }},
		{"flow index", "cli", "block mapping", func(f files) { f[cliIndex] = "{cli: {$ref: cli.yaml}, flags: {$ref: flags.yaml}}" }},
		{"unknown alias", "cli", "unknown anchor", func(f files) {
			f["commands/show.yaml"] = strings.ReplaceAll(f["commands/show.yaml"], "use_flag: force", "use_flag: absent")
		}},
		{"extra document", "cli", "one YAML document", func(f files) { f["cli.yaml"] += "---\ncli: second\n" }},
		{"wrong topic indentation", "cli", "topics", func(f files) { f["topics/output.yaml"] = "output: text\n" }},
		{"missing API fragment", "openapi", "missing indexed", func(f files) { delete(f, "components/schemas/Pet.yaml") }},
		{"duplicate API reference", "openapi", "duplicate indexed", func(f files) { f[apiIndex] = strings.ReplaceAll(f[apiIndex], "schemas/Name.yaml", "schemas/Pet.yaml") }},
		{"escaping API index", "openapi", "escaping", func(f files) {
			f[apiIndex] = strings.ReplaceAll(f[apiIndex], "components/schemas/Pet.yaml", "../Pet.yaml")
		}},
		{"escaping nested ref", "openapi", "escaping", func(f files) { f["components/schemas/Name.yaml"] = "$ref: '../../../away.yaml'\n" }},
		{"remote ref", "openapi", "invalid reference", func(f files) { f["components/schemas/Name.yaml"] = "$ref: 'https://example.org/remote.yaml'\n" }},
		{"unindexed nested ref", "openapi", "unindexed reference", func(f files) { f["components/schemas/Name.yaml"] = "$ref: missing.yaml\n" }},
		{"missing grouped example", "openapi", "missing or duplicate group member", func(f files) {
			f["components/examples/Names.yaml"] = strings.ReplaceAll(f["components/examples/Names.yaml"], "Last:", "Different:")
		}},
		{"unindexed grouped example", "openapi", "unindexed group member", func(f files) { f["components/examples/Names.yaml"] += "Extra:\n  value: spare\n" }},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := smallCLI
			if tc.kind == "openapi" {
				fixture = smallAPI
			}
			tree := splitFixture(t, fixture)
			tc.change(tree)
			if _, err := bundleContract(tc.kind, tree); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestRejectInvalidOpenAPI(t *testing.T) {
	parent := t.TempDir()
	tree := splitFixture(t, smallAPI)
	tree["components/schemas/Pet.yaml"] = strings.Replace(tree["components/schemas/Pet.yaml"], "type: object", "type: unknown-type", 1)
	if err := writeTrees(parent, map[string]files{"cli": splitFixture(t, smallCLI), "openapi": tree}); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	err := run(t.Context(), []string{"bundle", "--tree", parent, "--out", out}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "components/schemas/Pet.yaml:1:") || !strings.Contains(err.Error(), "unknown-type") {
		t.Fatalf("got %v", err)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 0 {
		t.Fatalf("published invalid bundle: %v, %v", entries, err)
	}
}

func TestRejectSymlinks(t *testing.T) {
	outside := t.TempDir()
	for _, name := range []string{"cli", "cli/commands", "cli/index.yaml"} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			link := filepath.Join(parent, name)
			if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
				t.Fatal(err)
			}
			target := outside
			if strings.HasSuffix(name, ".yaml") {
				target = filepath.Join(outside, "other.yaml")
				if err := os.WriteFile(target, []byte("cli: outside\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skip(err)
			}
			if _, err := loadTree(parent, "cli"); err == nil || !strings.Contains(err.Error(), "symlinks") {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestExistingSecondDestination(t *testing.T) {
	parent := t.TempDir()
	if err := os.Mkdir(filepath.Join(parent, "openapi"), 0755); err != nil {
		t.Fatal(err)
	}
	err := writeTrees(parent, map[string]files{"cli": splitFixture(t, smallCLI), "openapi": splitFixture(t, smallAPI)})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "cli")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partially published cli: %v", err)
	}
}

func TestCompare(t *testing.T) {
	base := "first: &a {x: 0x10, shared: one}\nsecond: &b {y: 2, shared: two}\nresult: {<<: [*a, *b], x: 5}\n"
	expanded := "first: {x: 16, shared: one}\nsecond: {y: 2, shared: two}\nresult: {shared: one, y: 2, x: 5}\n"
	var output strings.Builder
	if err := compare(&output, "trial", base, expanded); err != nil || !strings.Contains(output.String(), "equal ordered typed") {
		t.Fatalf("%v: %s", err, &output)
	}
	changed := strings.NewReplacer("x: 16", "x: '16'", "y: 2, x: 5", "x: 9, y: 2", "shared: two", "other: two").Replace(expanded)
	output.Reset()
	if err := compare(&output, "trial", base, changed); err == nil {
		t.Fatal("accepted differences")
	}
	for _, part := range []string{"trial/first/x:", `removed key "shared"`, `added key "other"`, "trial/result/x:", "key order"} {
		if !strings.Contains(output.String(), part) {
			t.Errorf("missing %q in %s", part, &output)
		}
	}
}

func TestDuplicateAnchorLocations(t *testing.T) {
	for _, tc := range []struct{ kind, fixture, file, addition, first, second string }{
		{"cli", smallCLI, "commands/show.yaml", "    note: &force other\n", "flags.yaml:2", "commands/show.yaml:7"},
		{"openapi", smallAPI, "components/examples/unreferenced.yaml", "Other:\n  summary: changed\n  value: !!str # mentions &names\n    &names other\n", "components/examples/Names.yaml:2", "components/examples/unreferenced.yaml:4"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			tree := splitFixture(t, tc.fixture)
			if tc.kind == "cli" {
				tree[tc.file] += tc.addition
			} else {
				tree[tc.file] = tc.addition
			}
			_, err := bundleContract(tc.kind, tree)
			for _, want := range []string{"duplicate anchor", tc.first, tc.second} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("got %v, want %s", err, want)
				}
			}
		})
	}
}

func TestGroupedComments(t *testing.T) {
	tree := splitFixture(t, smallAPI)
	for _, file := range []string{"components/examples/Names.yaml", "components/parameters.yaml"} {
		tree[file] = "# source header\n" + tree[file] + "# end of " + file + "\n"
	}
	file := "components/examples/Names.yaml"
	tree[file] = strings.Replace(tree[file], "Last:", "# between examples\nLast:", 1)
	got, err := bundleContract("openapi", tree)
	if err != nil {
		t.Fatal(err)
	}
	for _, comment := range []string{"# between examples", "# end of components/examples/Names.yaml", "# end of components/parameters.yaml"} {
		if strings.Count(got, comment) != 1 {
			t.Fatalf("lost or duplicated %q", comment)
		}
	}
	if err := compare(io.Discard, "grouped comments", smallAPI, got); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "# source header") {
		t.Fatal("included group header in bundle")
	}
}

func TestBundleSourceDiagnostics(t *testing.T) {
	for _, tc := range []struct{ name, kind, file, body, location, hint string }{
		{"unknown flag", "cli", "commands/list.yaml", "  - name: list\n    flags:\n      - {use_flag: missing}\n", "commands/list.yaml:3:", "unknown anchor"},
		{"encoding", "cli", "commands/list.yaml", "  - name: list\n    summary: \xff", "commands/list.yaml:2:", "UTF-8"},
		{"indentation", "cli", "commands/list.yaml", " # fragment\n - name: list\n", "commands/list.yaml:2:", "expected"},
		{"document start", "cli", "commands/list.yaml", "# fragment\n---\n  - name: list\n", "commands/list.yaml:2:", "document"},
		{"schema ref", "openapi", "components/schemas/Name.yaml", "# scalar\n$ref: '#/components/schemas/Pet/properties/name'\n", "components/schemas/Name.yaml:2:", `use a file-relative reference "Pet.yaml#/properties/name"`},
		{"group ref", "openapi", "components/parameters.yaml", "# header\nFilter:\n  name: filter\n  schema:\n    $ref: '#/paths/~1pets/get'\n", "components/parameters.yaml:5:", `use a file-relative reference "../paths/pets.yaml#/get"`},
		{"missing target", "openapi", "components/schemas/Name.yaml", "# a comment\n$ref: Missing.yaml\n", "components/schemas/Name.yaml:2:", "unindexed reference"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := smallCLI
			if tc.kind == "openapi" {
				fixture = smallAPI
			}
			tree := splitFixture(t, fixture)
			tree[tc.file] = tc.body
			_, err := bundleContract(tc.kind, tree)
			for _, want := range []string{tc.location, tc.hint} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("got %v, want %q", err, want)
				}
			}
		})
	}
}

func TestRejectUnconvertedUseFlag(t *testing.T) {
	tree := splitFixture(t, smallCLI)
	tree["commands/list.yaml"] += "    nested: {use_flag: force}\n"
	if _, err := bundleContract("cli", tree); err == nil || !strings.Contains(err.Error(), "commands/list.yaml:3:") || !strings.Contains(err.Error(), "use_flag") {
		t.Fatalf("unexpected diagnostic: %v", err)
	}
}

func TestIgnoreEditorFiles(t *testing.T) {
	parent := t.TempDir()
	if err := writeTrees(parent, map[string]files{"cli": splitFixture(t, smallCLI), "openapi": splitFixture(t, smallAPI)}); err != nil {
		t.Fatal(err)
	}
	for kind, fixture := range map[string]string{"cli": smallCLI, "openapi": smallAPI} {
		dir := "commands"
		if kind == "openapi" {
			dir = "paths"
		}
		for _, name := range []string{".DS_Store", "fragment.yaml~", ".fragment.yaml.swp"} {
			if err := os.WriteFile(filepath.Join(parent, kind, dir, name), []byte{0xff}, 0600); err != nil {
				t.Fatal(err)
			}
		}
		tree, err := loadTree(parent, kind)
		if err != nil {
			t.Fatal(err)
		}
		body, err := bundleContract(kind, tree)
		if err != nil || body != bundleHeader(kind)+fixture {
			t.Fatalf("%s changed with editor files: %v", kind, err)
		}
	}
}

func TestOpenAPIValidationLocations(t *testing.T) {
	const file = "components/schemas/Name.yaml"
	for _, tc := range []struct{ name, body, want string }{
		{"type", "title: inner\ntype: unknown-type\n", file + ":2:"},
		{"non-JSON scalar", "title: inner\nexample: .nan\n", file + ":2:"},
		{"semantic", "title: inner\ntype: array\n", file + ":1:"},
		{"decode", "title: inner\nproperties: []\n", file + ":2:"},
		{"pointer", "title: inner\nproperties:\n  nested: {$ref: Pet.yaml#/properties/missing}\n", file + ":3:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := splitFixture(t, smallAPI)
			tree[file] = tc.body
			s, err := bundleSource("openapi", tree)
			if err != nil {
				t.Fatal(err)
			}
			if err := validate(t.Context(), s); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}
