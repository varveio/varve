// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// apiIndex is what the reference shows of the HTTP contract: each
// operation in path order and the status of each error code.
type apiIndex struct {
	Operations    []operation
	ErrorStatuses [][2]string
	Codes         []string

	byID map[string]operation
}

type operation struct {
	ID, Method, Path, Summary string
	Parameters                []parameter
	Body                      string
	Responses                 []response
}

type parameter struct {
	Name, In string
	Required bool
}

type response struct {
	Status, Schema string
}

// The members of openapi.yaml the index reads. A parameter, a response
// and a schema may each be a $ref to components.
type apiDocument struct {
	Paths      yaml.Node `yaml:"paths"`
	Components struct {
		Parameters map[string]apiParameter `yaml:"parameters"`
		Responses  map[string]apiResponse  `yaml:"responses"`
		Schemas    struct {
			ErrorCode struct {
				Description string   `yaml:"description"`
				Enum        []string `yaml:"enum"`
			} `yaml:"ErrorCode"`
		} `yaml:"schemas"`
	} `yaml:"components"`
}

type apiParameter struct {
	Ref      string `yaml:"$ref"`
	Name     string `yaml:"name"`
	In       string `yaml:"in"`
	Required bool   `yaml:"required"`
}

type apiContent map[string]struct {
	Schema struct {
		Ref  string `yaml:"$ref"`
		Type string `yaml:"type"`
	} `yaml:"schema"`
}

type apiResponse struct {
	Ref     string     `yaml:"$ref"`
	Content apiContent `yaml:"content"`
}

type apiOperation struct {
	OperationID string         `yaml:"operationId"`
	Summary     string         `yaml:"summary"`
	Parameters  []apiParameter `yaml:"parameters"`
	RequestBody struct {
		Content apiContent `yaml:"content"`
	} `yaml:"requestBody"`
	Responses yaml.Node `yaml:"responses"`
}

var methods = []string{"get", "put", "post", "delete", "patch"}

// loadAPI reads the HTTP contract at path.
func loadAPI(path string) (*apiIndex, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var doc apiDocument
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}

	api := &apiIndex{
		Codes: doc.Components.Schemas.ErrorCode.Enum,
		byID:  map[string]operation{},
	}
	// The ErrorCode description defines a Code | Status | When | Details
	// table. Keep the status lookup here and link to the full conditions.
	statuses := map[string]string{}
	for line := range strings.Lines(doc.Components.Schemas.ErrorCode.Description) {
		rest, ok := strings.CutPrefix(line, "| `")
		if !ok {
			continue
		}
		code, rest, ok := strings.Cut(rest, "` | ")
		status, _, hasStatus := strings.Cut(rest, " |")
		if !ok || !hasStatus || status == "" || statuses[code] != "" || !slices.Contains(api.Codes, code) {
			return nil, fmt.Errorf("invalid ErrorCode row: %s", line)
		}
		statuses[code] = status
	}
	for _, code := range api.Codes {
		status, ok := statuses[code]
		if !ok {
			return nil, fmt.Errorf("no status row for ErrorCode %s", code)
		}
		api.ErrorStatuses = append(api.ErrorStatuses, [2]string{code, status})
	}

	for i := 1; i < len(doc.Paths.Content); i += 2 {
		route := doc.Paths.Content[i-1].Value
		ops, err := pathOperations(&doc, route, doc.Paths.Content[i])
		if err != nil {
			return nil, err
		}
		for _, op := range ops {
			api.Operations = append(api.Operations, op)
			api.byID[op.ID] = op
		}
	}

	return api, nil
}

// pathOperations are the operations of one path, in the order the
// contract writes their methods, each with the path's parameters before
// its own.
func pathOperations(doc *apiDocument, route string, node *yaml.Node) ([]operation, error) {
	var shared struct {
		Parameters []apiParameter `yaml:"parameters"`
	}
	if err := node.Decode(&shared); err != nil {
		return nil, fmt.Errorf("%s: %w", route, err)
	}

	var ops []operation
	for i := 1; i < len(node.Content); i += 2 {
		method := node.Content[i-1].Value
		if !slices.Contains(methods, method) {
			continue
		}

		var raw apiOperation
		if err := node.Content[i].Decode(&raw); err != nil {
			return nil, fmt.Errorf("%s %s: %w", method, route, err)
		}

		op := operation{
			ID:      raw.OperationID,
			Method:  strings.ToUpper(method),
			Path:    route,
			Summary: raw.Summary,
			Body:    schemaName(raw.RequestBody.Content),
		}
		for _, p := range append(shared.Parameters, raw.Parameters...) {
			resolved, err := doc.parameter(p)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", op.ID, err)
			}
			op.Parameters = append(op.Parameters, parameter{resolved.Name, resolved.In, resolved.Required})
		}
		for j := 1; j < len(raw.Responses.Content); j += 2 {
			var r apiResponse
			if err := raw.Responses.Content[j].Decode(&r); err != nil {
				return nil, fmt.Errorf("%s: %w", op.ID, err)
			}
			op.Responses = append(op.Responses, response{raw.Responses.Content[j-1].Value, doc.responseSchema(r)})
		}
		ops = append(ops, op)
	}

	return ops, nil
}

func (doc *apiDocument) parameter(p apiParameter) (apiParameter, error) {
	if p.Ref == "" {
		return p, nil
	}

	name := strings.TrimPrefix(p.Ref, "#/components/parameters/")
	resolved, ok := doc.Components.Parameters[name]
	if !ok {
		return p, fmt.Errorf("no parameter %s", p.Ref)
	}

	return resolved, nil
}

// responseSchema names what a response holds: its schema, in code, or
// "no body".
func (doc *apiDocument) responseSchema(r apiResponse) string {
	if r.Ref != "" {
		r = doc.Components.Responses[strings.TrimPrefix(r.Ref, "#/components/responses/")]
	}
	if name := schemaName(r.Content); name != "" {
		return "`" + name + "`"
	}

	return "no body"
}

// schemaName is the name of the JSON schema of content, or its type when
// it is written in place.
func schemaName(content apiContent) string {
	for _, media := range []string{"application/json", "application/merge-patch+json"} {
		if c, ok := content[media]; ok {
			if c.Schema.Ref != "" {
				return c.Schema.Ref[strings.LastIndex(c.Schema.Ref, "/")+1:]
			}

			return c.Schema.Type
		}
	}

	return ""
}
