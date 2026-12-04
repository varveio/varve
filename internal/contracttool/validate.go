// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"go.yaml.in/yaml/v4"
)

func validate(ctx context.Context, s source) error {
	loader := openapi3.NewLoader()
	loader.Context = ctx
	loader.IncludeOrigin = true
	doc, err := loader.LoadFromData([]byte(s.block(0, len(s.lines))))
	if err != nil {
		if _, ok := errors.AsType[*yaml.LoadError](err); ok {
			return s.decodeError(err)
		}
		// kin-openapi reports positions as text when a YAML scalar has no
		// JSON representation. Translate the innermost error before printing it.
		for cause := err; cause != nil; cause = errors.Unwrap(cause) {
			line, message, found := strings.Cut(cause.Error(), ": ")
			if n, parseErr := strconv.Atoi(strings.TrimPrefix(line, "line ")); found && strings.HasPrefix(line, "line ") && parseErr == nil {
				return s.errorf(n, "%s", message)
			}
		}
		// Resolution failures quote the offending URI but have no position.
		line := s.root.Line
		msg := err.Error()
		referenceValues(s.root, false, func(v *yaml.Node) error {
			if strings.Contains(msg, strconv.Quote(v.Value)) {
				line = v.Line
				return err
			}
			return nil
		})
		return s.errorf(line, "%w", err)
	}
	if err := doc.Validate(ctx); err != nil {
		return s.errorf(s.validationLine(err), "%w", err)
	}
	return nil
}

func (s source) validationLine(err error) int {
	if e, ok := errors.AsType[*openapi3.SchemaTypeError](err); ok && e.Origin != nil {
		if field := e.Origin.Fields.Get("type"); field.Line != 0 {
			return field.Line
		}
	}
	// kin-openapi's validation errors expose Origin as a struct field,
	// without a shared method. Its Key points at the declaration in the
	// index. The declaration's value starts in the offending fragment.
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		v := reflect.Indirect(reflect.ValueOf(cause))
		if v.Kind() != reflect.Struct {
			continue
		}
		field := v.FieldByName("Origin")
		if !field.IsValid() || !field.CanInterface() {
			continue
		}
		origin, ok := field.Interface().(*openapi3.Origin)
		if !ok || origin == nil || origin.Key == nil {
			continue
		}
		key := origin.Key
		line := key.Line
		walk(s.root, func(n *yaml.Node) error {
			if n.Kind == yaml.MappingNode {
				for i := 0; i < len(n.Content); i += 2 {
					if k := n.Content[i]; k.Line == key.Line && k.Column == key.Column {
						line = n.Content[i+1].Line
						return err
					}
				}
			}
			return nil
		})
		return line
	}
	// Some document-wide and component errors carry only section context.
	var keys []string
	if e, ok := errors.AsType[*openapi3.SectionValidationError](err); ok {
		keys = []string{e.Section}
	}
	if e, ok := errors.AsType[*openapi3.ComponentValidationError](err); ok {
		group := e.Section + "s"
		switch e.Section {
		case "request body":
			group = "requestBodies"
		case "security scheme":
			group = "securitySchemes"
		}
		keys = []string{"components", group, e.Name}
	}
	if e, ok := errors.AsType[*openapi3.PathValidationError](err); ok {
		keys = []string{"paths", e.Path}
	}
	n := s.root
	for _, key := range keys {
		child := member(n, key)
		if child == nil {
			break
		}
		n = child
	}
	return n.Line
}
