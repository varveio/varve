// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

type ordered struct {
	scalar
	kind   yaml.Kind
	keys   []scalar
	fields map[scalar]*ordered
	items  []*ordered
}

// normalized expands aliases and merge keys. Inherited keys occupy the merge
// position; explicitly declared keys always occupy their own position.
// Earlier mappings in a YAML merge sequence take precedence over later ones.
func normalized(root *yaml.Node) (*ordered, error) {
	done := map[*yaml.Node]*ordered{}
	active := map[*yaml.Node]bool{}
	var visit func(*yaml.Node) (*ordered, error)
	visit = func(n *yaml.Node) (*ordered, error) {
		if active[n] {
			return nil, fmt.Errorf("line %d: cyclic alias", n.Line)
		}
		if v := done[n]; v != nil {
			return v, nil
		}
		active[n] = true
		defer delete(active, n)
		v := &ordered{kind: n.Kind, scalar: scalar{tag: n.ShortTag()}}
		switch n.Kind {
		case yaml.AliasNode:
			return visit(n.Alias)
		case yaml.ScalarNode:
			key, err := typedScalar(n)
			if err != nil {
				return nil, err
			}
			v.scalar = key
		case yaml.SequenceNode:
			for _, child := range n.Content {
				item, err := visit(child)
				if err != nil {
					return nil, err
				}
				v.items = append(v.items, item)
			}
		case yaml.MappingNode:
			v.fields = map[scalar]*ordered{}
			explicit := map[scalar]bool{}
			for i := 0; i < len(n.Content); i += 2 {
				k, err := visit(n.Content[i])
				if err != nil {
					return nil, err
				}
				explicit[k.scalar] = true
			}
			for i := 0; i < len(n.Content); i += 2 {
				k := done[n.Content[i]].scalar
				val, err := visit(n.Content[i+1])
				if err != nil {
					return nil, err
				}
				if k.tag != "!!merge" {
					v.keys = append(v.keys, k)
					v.fields[k] = val
					continue
				}
				maps := []*ordered{val}
				if val.kind == yaml.SequenceNode {
					maps = val.items
				}
				for _, m := range maps {
					if m.kind != yaml.MappingNode {
						return nil, fmt.Errorf("line %d: merge expects a mapping", n.Content[i].Line)
					}
					for _, key := range m.keys {
						if !explicit[key] && v.fields[key] == nil {
							v.keys = append(v.keys, key)
							v.fields[key] = m.fields[key]
						}
					}
				}
			}
		}
		done[n] = v
		return v, nil
	}
	return visit(root)
}

func differences(w io.Writer, at string, a, b *ordered) int {
	count := 0
	report := func(format string, args ...any) {
		fmt.Fprintf(w, "%s: %s\n", at, fmt.Sprintf(format, args...))
		count++
	}
	if a.scalar != b.scalar || a.kind != b.kind {
		report("%s %q -> %s %q", a.tag, a.value, b.tag, b.value)
		return count
	}
	switch a.kind {
	case yaml.MappingNode:
		var left, right []scalar
		for _, k := range a.keys {
			if b.fields[k] != nil {
				left = append(left, k)
			} else {
				report("removed key %q", k)
			}
		}
		for _, k := range b.keys {
			if a.fields[k] == nil {
				report("added key %q", k)
				continue
			}
			right = append(right, k)
			key := strings.NewReplacer("~", "~0", "/", "~1").Replace(k.String())
			count += differences(w, at+"/"+key, a.fields[k], b.fields[k])
		}
		if !slices.Equal(left, right) {
			report("key order %q -> %q", left, right)
		}
	case yaml.SequenceNode:
		for i := 0; i < max(len(a.items), len(b.items)); i++ {
			switch {
			case i >= len(a.items):
				report("added item %d", i)
			case i >= len(b.items):
				report("removed item %d", i)
			default:
				count += differences(w, fmt.Sprintf("%s/%d", at, i), a.items[i], b.items[i])
			}
		}
	}
	return count
}

func compare(w io.Writer, name, base, bundle string) error {
	if base == bundle {
		fmt.Fprintf(w, "%s: byte-identical (%d bytes)\n", name, len(base))
		return nil
	}
	if stripBundleHeader(name, bundle) == stripBundleHeader(name, base) {
		fmt.Fprintf(w, "%s: only the generated header differs\n", name)
		return nil
	}
	parseOrdered := func(data string) (*ordered, error) {
		s, err := parse(data)
		if err != nil {
			return nil, err
		}
		return normalized(s.root)
	}
	a, err := parseOrdered(base)
	if err != nil {
		return err
	}
	b, err := parseOrdered(bundle)
	if err != nil {
		return err
	}
	if count := differences(w, name, a, b); count > 0 {
		return fmt.Errorf("%s: %d ordered YAML differences", name, count)
	}
	fmt.Fprintf(w, "%s: different bytes, equal ordered typed YAML\n", name)
	return nil
}
