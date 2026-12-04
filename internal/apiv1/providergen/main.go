// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command providergen generates, from the provider descriptions under
// api/v1/providers, the marked regions of the HTTP and command-line
// contracts, the strict decoder's Bucket settings members (settingsPath)
// and the provider registries of the storage and cli packages
// (registriesPath).
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	providersPath = "api/v1/providers"
	schemaDir     = "api/v1/openapi/components/schemas/"
	apiIndex      = "api/v1/openapi/root.yaml"
	commandsDir   = "api/v1/cli/commands/"
)

var slots = map[string][]string{
	apiIndex:                                {"settings-schemas", "create-schemas", "patch-schemas"},
	schemaDir + "StorageProtocol.yaml":      {"provider-enum"},
	schemaDir + "StorageSettings.yaml":      {"read-any-of"},
	schemaDir + "NewStorageSettings.yaml":   {"create-any-of"},
	schemaDir + "StorageSettingsPatch.yaml": {"patch-any-of"},
	commandsDir + "storage-add.yaml":        {"add-flags", "add-examples"},
	commandsDir + "storage-edit.yaml":       {"edit-flags"},
}

func main() {
	check := flag.Bool("check", false, "check the generated output without rewriting it")
	flag.Parse()
	err := run(".", *check)
	if err == nil {
		err = runSettings(".", *check)
	}
	if err == nil {
		err = runRegistries(".", *check)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "providergen:", err)
		os.Exit(1)
	}
}

// run renders all contract fragments before writing any of them. Each schema
// region has one mapping file regardless of how many providers it contains.
func run(repo string, check bool) error {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := fs.Sub(root.FS(), providersPath)
	if err != nil {
		return err
	}
	providers, err := readFragments(dir)
	if err != nil {
		return err
	}

	sections, outputs, err := render(providers)
	if err != nil {
		return err
	}

	changed := map[string][]byte{}
	for _, path := range slices.Sorted(maps.Keys(slots)) {
		current, err := root.ReadFile(path)
		if err != nil {
			return err
		}
		selected := map[string]*strings.Builder{}
		for _, name := range slots[path] {
			selected[name] = sections[name]
		}
		rendered, err := splice(current, selected)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if !bytes.Equal(rendered, current) {
			changed[path] = rendered
		}
	}
	for path, body := range outputs {
		current, err := root.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if !bytes.Equal(current, body) {
			changed[path] = body
		}
	}
	for _, path := range slices.Sorted(maps.Keys(changed)) {
		if check {
			return fmt.Errorf("%s has stale provider regions; run make generate", path)
		}
		if err := root.WriteFile(path, changed[path], 0644); err != nil {
			return err
		}
	}
	return nil
}

// render returns the marked sections and the three complete schema mappings.
func render(providers []fragment) (map[string]*strings.Builder, map[string][]byte, error) {
	sections := map[string]*strings.Builder{}
	for _, names := range slots {
		for _, name := range names {
			sections[name] = new(strings.Builder)
		}
	}
	groups := map[string]*strings.Builder{}
	for _, group := range slots[apiIndex] {
		groups[group] = new(strings.Builder)
	}
	var members []string
	for _, p := range providers {
		members = append(members, p.Member)
		for _, g := range []struct{ group, union, schema, body string }{
			{"settings-schemas", "read-any-of", p.ReadSchema, p.SettingsSchemas},
			{"create-schemas", "create-any-of", p.CreateSchema, p.CreateSchemas},
			{"patch-schemas", "patch-any-of", p.PatchSchema, p.PatchSchemas},
		} {
			fmt.Fprintf(sections[g.union], "  - $ref: '%s.yaml#/%s'\n", g.group, g.schema)
			for line := range strings.Lines(g.body) {
				groups[g.group].WriteString(strings.TrimPrefix(line, "    "))
			}
		}
		sections["add-flags"].WriteString(p.CLIAddFlags)
		sections["edit-flags"].WriteString(p.CLIEditFlags)
		if p.CLIExample != "" {
			fmt.Fprintf(sections["add-examples"], "      - %s\n", p.CLIExample)
		}
	}
	fmt.Fprintf(sections["provider-enum"], "enum: [%s]\n", strings.Join(members, ", "))

	outputs := map[string][]byte{}
	seen := map[string]bool{}
	for _, group := range slots[apiIndex] {
		body := groups[group].String()
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
			return nil, nil, err
		}
		schemas := doc.Content[0]
		if schemas.Kind != yaml.MappingNode {
			return nil, nil, fmt.Errorf("%s: expected schemas", group)
		}
		for i := 0; i < len(schemas.Content); i += 2 {
			name := schemas.Content[i].Value
			if !schemaName.MatchString(name) || seen[name] {
				return nil, nil, fmt.Errorf("%s: invalid or repeated schema %q", group, name)
			}
			seen[name] = true
			fmt.Fprintf(sections[group], "    %s: {$ref: components/schemas/%s.yaml#/%s}\n", name, group, name)
		}
		outputs[schemaDir+group+".yaml"] = []byte("# Generated by providergen from api/v1/providers/*.yaml. Edit those.\n" + body)
	}

	return sections, outputs, nil
}

// generate rewrites the file at path, inside repo, with what output makes
// of the provider descriptions and its current bytes; with check it only
// reports a file that differs.
func generate(repo, path string, check bool, output func(fs.FS, []byte) ([]byte, error)) error {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()

	current, err := root.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	dir, err := fs.Sub(root.FS(), providersPath)
	if err != nil {
		return err
	}
	rendered, err := output(dir, current)
	if err != nil {
		return err
	}

	if bytes.Equal(current, rendered) {
		return nil
	}
	if check {
		return fmt.Errorf("%s is stale; run make generate", path)
	}
	return root.WriteFile(path, rendered, 0o644)
}

func splice(current []byte, sections map[string]*strings.Builder) ([]byte, error) {
	var output bytes.Buffer
	var active string
	seen := make(map[string]bool, len(sections))

	for line := range bytes.SplitAfterSeq(current, []byte("\n")) {
		marker, ok := strings.CutPrefix(string(line), "# providers:")
		if !ok {
			if active == "" {
				output.Write(line)
			}
			continue
		}

		kind, slot, _ := strings.Cut(strings.TrimRight(marker, "\r\n"), " ")
		section, known := sections[slot]
		if !known {
			return nil, fmt.Errorf("unknown provider slot %q", slot)
		}
		switch kind {
		case "begin":
			if active != "" || seen[slot] {
				return nil, fmt.Errorf("unexpected provider begin marker for %q", slot)
			}
			active = slot
			seen[slot] = true
			output.Write(line)
			output.WriteString(section.String())
		case "end":
			if active != slot {
				return nil, fmt.Errorf("unmatched provider end marker for %q", slot)
			}
			active = ""
			output.Write(line)
		default:
			return nil, fmt.Errorf("unknown provider marker %q", kind)
		}
	}

	if active != "" {
		return nil, fmt.Errorf("unmatched provider begin marker for %q", active)
	}
	for _, slot := range slices.Sorted(maps.Keys(sections)) {
		if !seen[slot] {
			return nil, fmt.Errorf("missing provider marker pair for %q", slot)
		}
	}
	return output.Bytes(), nil
}
