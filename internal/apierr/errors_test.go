// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apierr

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

func TestStatusTableMatchesGeneratedErrorCodes(t *testing.T) {
	// apiv1 uses apierr for request validation, so read its generated
	// constants without importing it and introducing an import cycle.
	file, err := parser.ParseFile(token.NewFileSet(), "../apiv1/api.gen.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	generated := make(map[Code]bool)
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.CONST {
			continue
		}
		for _, spec := range group.Specs {
			value := spec.(*ast.ValueSpec)
			typ, ok := value.Type.(*ast.Ident)
			if !ok || typ.Name != "ErrorCode" {
				continue
			}
			for _, expr := range value.Values {
				literal, ok := expr.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					t.Fatalf("expected a generated ErrorCode string literal, got %T", expr)
				}
				code, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatal(err)
				}
				generated[Code(code)] = true
			}
		}
	}

	for code := range generated {
		if _, ok := statusByCode[code]; !ok {
			t.Errorf("status table is missing %q", code)
		}
	}
	for code := range statusByCode {
		if !generated[code] {
			t.Errorf("status table contains %q outside the generated enum", code)
		}
	}
}

func TestReceivedStatusTakesPrecedence(t *testing.T) {
	for _, code := range []Code{CodeSlugRequired, "FUTURE_SERVER_ERROR"} {
		original := New(code, "request failed", nil)
		received := original.WithHTTPStatus(429)
		if received.HTTPStatus() != 429 || received.Code() != code {
			t.Errorf("received error = code %q status %d", received.Code(), received.HTTPStatus())
		}
		if original.HTTPStatus() != StatusForCode(code) {
			t.Errorf("WithHTTPStatus modified original error %q", code)
		}
	}
}
