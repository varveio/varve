// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"
)

// refs maps logical JSON pointers to the indexed documents and vice versa.
// An optional suffix addresses a node inside a component. Each lookup starts
// at the most specific pointer, which matters for grouped examples.
type refs struct{ toFile, toPointer map[string]string }

func newRefs(s source, all []slot) (refs, error) {
	r := refs{map[string]string{"#": apiIndex}, map[string]string{apiIndex: "#"}}
	for _, x := range all {
		target := x.file + x.fragment
		if _, exists := r.toPointer[target]; exists {
			return r, s.errorf(x.value.Line, "duplicate indexed target %s", target)
		}
		r.toFile[x.pointer] = target
		r.toPointer[target] = x.pointer
	}
	return r, nil
}

func lookup(table map[string]string, file, pointer string) (string, bool) {
	at := pointer
	for {
		if value, ok := table[file+at]; ok {
			suffix := strings.TrimPrefix(strings.TrimPrefix(pointer, at), "#")
			if suffix != "" && !strings.Contains(value, "#") {
				value += "#"
			}
			return value + suffix, true
		}
		i := strings.LastIndex(at, "/")
		if i < 0 {
			if at == "#" {
				at = ""
				continue
			}
			return "", false
		}
		at = at[:i]
	}
}

func (r refs) translate(from, value string, split bool) (string, error) {
	if split {
		if !strings.HasPrefix(value, "#/") {
			return "", fmt.Errorf("expected a bundled reference, got %q", value)
		}
		target, _ := lookup(r.toFile, "", value)
		file, fragment, _ := strings.Cut(target, "#")
		rel, err := filepath.Rel(filepath.FromSlash(path.Dir(from)), filepath.FromSlash(file))
		if err != nil {
			return "", err
		}
		if fragment != "" {
			rel += "#" + fragment
		}
		return filepath.ToSlash(rel), nil
	}
	if from != apiIndex && (strings.HasPrefix(value, "#/components/") || strings.HasPrefix(value, "#/paths/")) {
		relative, err := r.translate(from, value, true)
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("use a file-relative reference %q for %q", relative, value)
	}
	file, fragment, found := strings.Cut(value, "#")
	if file == "" {
		file = from
	} else {
		if strings.HasPrefix(file, "/") || strings.ContainsAny(file, "\\:%?") {
			return "", fmt.Errorf("escaping or invalid reference %q", value)
		}
		file = path.Join(path.Dir(from), file)
	}
	if !safeFile(file) {
		return "", fmt.Errorf("escaping reference %q in %s", value, from)
	}
	if found {
		fragment = "#" + fragment
	}
	result, ok := lookup(r.toPointer, file, fragment)
	if !ok {
		return "", fmt.Errorf("unindexed reference %q in %s", value, from)
	}
	return result, nil
}

// referenceValues visits OpenAPI reference objects. Examples, defaults and
// vendor extensions contain arbitrary user data. In a named map (such as
// properties), even a property named "$ref" is a name, not a reference.
func referenceValues(n *yaml.Node, named bool, visit func(*yaml.Node) error) error {
	switch n.Kind {
	case yaml.SequenceNode:
		for _, item := range n.Content {
			if err := referenceValues(item, false, visit); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		for i := 0; i < len(n.Content); i += 2 {
			key, val := n.Content[i].Value, n.Content[i+1]
			childNames := false
			if !named {
				switch key {
				case "$ref":
					if err := visit(val); err != nil {
						return err
					}
					continue
				case "default", "enum", "example", "value":
					continue
				case "paths", "schemas", "properties", "responses", "examples", "parameters", "headers", "content", "encoding", "links", "requestBodies", "callbacks", "securitySchemes":
					childNames = true
				}
				if strings.HasPrefix(key, "x-") {
					continue
				}
			}
			if err := referenceValues(val, childNames, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r refs) rewrite(s source, all []slot, split bool) error {
	var edits []edit
	err := referenceValues(s.root, false, func(v *yaml.Node) error {
		// A mapping can have children before its own $ref. Look up the
		// owner by position independently of traversal order.
		from := s.location(v.Line).file
		if split {
			from = apiIndex
			i := sort.Search(len(all), func(i int) bool { return all[i].end >= v.Line })
			if i < len(all) && all[i].key.Line <= v.Line {
				from = all[i].file
			}
		}
		to, err := r.translate(from, v.Value, split)
		if err != nil {
			return s.errorf(v.Line, "%w", err)
		}
		bundled := to
		old := v.Value
		switch v.Style {
		case yaml.SingleQuotedStyle:
			old = "'" + old + "'"
			to = "'" + to + "'"
		case yaml.DoubleQuotedStyle:
			old = "\"" + old + "\""
			to = "\"" + to + "\""
		case 0:
			// A bundled local reference starts with a YAML comment character.
			if strings.HasPrefix(to, "#") {
				to = "'" + to + "'"
			}
		default:
			return s.errorf(v.Line, "expected a single-line $ref")
		}
		e, err := s.token(v, old, to)
		if err != nil {
			return err
		}
		if !split {
			v.Value = bundled
		}
		edits = append(edits, e)
		return nil
	})
	if err == nil {
		s.apply(edits)
	}
	return err
}
