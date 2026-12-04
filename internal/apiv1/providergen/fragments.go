// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	schemaName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	schemeName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
)

// fragment is one provider's description: its member, stored code, scheme,
// cloud-account family, noun and identity, the contract text of its
// schemas and command-line flags, and the create members the browser may
// send.
type fragment struct {
	Member          string   `yaml:"member"`
	Order           int      `yaml:"order"`
	Stored          string   `yaml:"stored"`
	Scheme          string   `yaml:"scheme"`
	Account         string   `yaml:"account"`
	Noun            string   `yaml:"noun"`
	Identity        []string `yaml:"identity"`
	BrowserCreate   []string `yaml:"browser-create"`
	ReadSchema      string   `yaml:"read-schema"`
	SettingsSchemas string   `yaml:"settings-schemas"`
	CreateSchema    string   `yaml:"create-schema"`
	CreateSchemas   string   `yaml:"create-schemas"`
	PatchSchema     string   `yaml:"patch-schema"`
	PatchSchemas    string   `yaml:"patch-schemas"`
	CLIAddFlags     string   `yaml:"cli-add-flags"`
	CLIEditFlags    string   `yaml:"cli-edit-flags"`
	CLIExample      string   `yaml:"cli-example"`
}

// readFragments reads every provider description in dir, in the order
// they give: the order of the contract's Provider enum and of every list
// generated from them. A member, stored code, scheme, order, add flag or
// edit flag two descriptions share is refused.
func readFragments(dir fs.FS) ([]fragment, error) {
	entries, err := fs.ReadDir(dir, ".")
	if err != nil {
		return nil, err
	}

	var fragments []fragment
	seen := map[[2]string]string{}
	for _, entry := range entries {
		name := entry.Name()
		member, ok := strings.CutSuffix(name, ".yaml")
		if !ok || !entry.Type().IsRegular() {
			return nil, fmt.Errorf("unknown provider fragment %q", name)
		}
		f, err := readFragment(dir, name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if f.Member != member {
			return nil, fmt.Errorf("%s: expected member %q, got %q", name, member, f.Member)
		}
		keys := [][2]string{{"member", f.Member}, {"stored", f.Stored}, {"scheme", f.Scheme}, {"order", fmt.Sprint(f.Order)}}
		for _, list := range [][2]string{{"add flag", f.CLIAddFlags}, {"edit flag", f.CLIEditFlags}} {
			flags, err := flagNames(list[1])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			for _, flag := range flags {
				keys = append(keys, [2]string{list[0], flag})
			}
		}
		for _, key := range keys {
			if previous, found := seen[key]; found {
				return nil, fmt.Errorf("%s: duplicate %s %q also declared in %s", name, key[0], key[1], previous)
			}
			seen[key] = name
		}
		fragments = append(fragments, f)
	}
	if len(fragments) == 0 {
		return nil, errors.New("no provider fragments")
	}

	slices.SortFunc(fragments, func(a, b fragment) int { return a.Order - b.Order })
	return fragments, nil
}

func readFragment(dir fs.FS, name string) (fragment, error) {
	var f fragment
	data, err := fs.ReadFile(dir, name)
	if err != nil {
		return f, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&f); err != nil {
		return f, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return f, errors.New("expected exactly one YAML document")
	}

	if f.Member == "" || f.Scheme == "" || f.Stored == "" || f.Noun == "" || f.Order < 1 {
		return f, errors.New("expected a member, order, stored code, scheme and noun")
	}
	if !schemeName.MatchString(f.Scheme) || f.Scheme == "file" {
		return f, fmt.Errorf("scheme %q is not a URI scheme", f.Scheme)
	}
	for _, pair := range [][2]string{
		{f.ReadSchema, f.SettingsSchemas},
		{f.CreateSchema, f.CreateSchemas},
		{f.PatchSchema, f.PatchSchemas},
	} {
		schema, block := pair[0], pair[1]
		if !schemaName.MatchString(schema) || !strings.HasPrefix(block, "    "+schema+":\n") {
			return f, fmt.Errorf("invalid or missing schema definition for %q", schema)
		}
		if !strings.HasSuffix(block, "\n") || strings.Contains(block, "\n# providers:") {
			return f, errors.New("provider blocks must end with a newline and contain no provider markers")
		}
	}
	for _, block := range []string{f.CLIAddFlags, f.CLIEditFlags} {
		if block != "" && (!strings.HasPrefix(block, "      - name: ") || !strings.HasSuffix(block, "\n") || strings.Contains(block, "\n# providers:")) {
			return f, errors.New("command-line flags must be items of a flags list, end with a newline and contain no provider markers")
		}
	}
	if strings.Contains(f.CLIExample, "\n") {
		return f, errors.New("the command-line example must be one line")
	}
	return f, checkMembers(f)
}

// flagNames are the names of the command-line flags block lists.
func flagNames(block string) ([]string, error) {
	var flags []struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal([]byte(block), &flags); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(flags))
	for _, flag := range flags {
		names = append(names, flag.Name)
	}
	return names, nil
}

// checkMembers refuses an identity of other than one or two distinct
// members, the namespace first, that the create schema does not require as
// non-nullable strings, and a browser create member the create schema does
// not have.
func checkMembers(f fragment) error {
	create, err := schemaMembers(f.CreateSchemas, f.CreateSchema)
	if err != nil {
		return err
	}
	if len(f.Identity) < 1 || len(f.Identity) > 2 {
		return errors.New("expected an identity of one or two members")
	}
	for i, member := range f.Identity {
		if slices.Contains(f.Identity[:i], member) {
			return fmt.Errorf("identity member %q is repeated", member)
		}
		at := slices.IndexFunc(create, func(m objectMember) bool { return m.name == member })
		if at < 0 || !create[at].required {
			return fmt.Errorf("identity member %q is not a required member of %s", member, f.CreateSchema)
		}
		if create[at].kind != "string" || create[at].nullable {
			return fmt.Errorf("identity member %q of %s is not a non-nullable string", member, f.CreateSchema)
		}
	}
	for _, member := range f.BrowserCreate {
		if !slices.ContainsFunc(create, func(m objectMember) bool { return m.name == member }) {
			return fmt.Errorf("browser create member %q is not a member of %s", member, f.CreateSchema)
		}
	}
	return nil
}
