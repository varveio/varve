// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package responsecheck holds the answers of the v1 handler under test to
// api/v1/openapi.yaml. Tests wrap the handler they serve with Handler; each
// answer is checked as written, before a client decodes it, and a test
// fails on an answer the contract does not describe. Main fails a test
// binary whose wrapped handlers left an operation, or a success status of
// one, unanswered. Only tests import this package.
package responsecheck

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"mime"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// prefix is the base path the contract's paths are served under.
const prefix = "/api/v1"

var (
	load     = sync.OnceValues(loadContract)
	mu       sync.Mutex
	answered = map[string]bool{}
)

// AnsweredInService names the operations and success statuses that no
// fixture of internal/server reaches, each with the internal/service test
// file that answers it. internal/server's run leaves them out and
// internal/service's run requires them.
var AnsweredInService = map[string]string{
	"analyzeInventory 200":            "inventory_figures_test.go: a Bucket's inventory counted",
	"getPublicBucketUsage 200":        "public_bucket_test.go: live public Bucket read",
	"getPublicBucketPathPatterns 200": "public_bucket_test.go: live public Bucket read",
	"listPublicBucketEntries 200":     "public_bucket_test.go: live public Bucket read",
	"createInventory 200":             "inventory_lister_test.go: a listing joined on its way",
	"deleteInventory 200":             "inventory_delete_test.go: a listing deleted",
	"getMachineUsageAnalysis 200":     "machine_usage_test.go: a machine read over imported listings",
	"importInventory 200":             "backend_inventories_test.go: a listing imported again",
	"importInventory 201":             "backend_inventories_test.go: a listing imported",
	"listInventories 200":             "backend_inventories_test.go: listings paged",
	"refreshPath 200":                 "refresh_named_test.go: a path refreshed from a listing",
	"resumeInventory 200":             "inventory_attempt_files_test.go: a listing resumed",
}

// Handler serves next and fails t on each answer whose status, media type
// or body the contract does not describe for the request's operation. A
// request that names no operation is answered as an Error.
func Handler(t testing.TB, next http.Handler) http.Handler {
	doc, err := load()
	if err != nil {
		t.Fatal(err)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture := &capturingWriter{ResponseWriter: w}
		next.ServeHTTP(capture, r)
		for _, problem := range check(doc, r, capture.status, capture.Header().Get("Content-Type"), capture.body.Bytes()) {
			t.Errorf("%s %s: %d: %s", r.Method, r.URL.RequestURI(), capture.status, problem)
		}
	})
}

// Main runs m's tests and answers their exit code. When every test ran and
// passed, it fails the run on each operation, and each success status
// declared for one, that no wrapped handler answered and that the package
// answers: for internal/service (service true) the names of
// AnsweredInService, for internal/server every other one.
func Main(m *testing.M, service bool) int {
	code := m.Run()
	if code != 0 || testing.Short() || flag.Lookup("test.run").Value.String() != "" || flag.Lookup("test.skip").Value.String() != "" {
		return code
	}
	doc, err := load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	mu.Lock()
	defer mu.Unlock()
	for _, item := range doc.Paths.Map() {
		for _, op := range item.Operations() {
			names := []string{op.OperationID}
			for status := range op.Responses.Map() {
				if strings.HasPrefix(status, "2") {
					names = append(names, op.OperationID+" "+status)
				}
			}
			for _, name := range names {
				if _, there := AnsweredInService[name]; there == service && !answered[name] {
					fmt.Fprintf(os.Stderr, "no wrapped handler answered %s\n", name)
					code = 1
				}
			}
		}
	}
	return code
}

// loadContract reads the contract from a package of internal/, the only
// place a test of this package runs.
func loadContract() (*openapi3.T, error) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		return nil, err
	}
	return doc, doc.Validate(openapi3.NewLoader().Context)
}

// capturingWriter passes an answer through and keeps its status and body.
type capturingWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *capturingWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *capturingWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.body.Write(data)
	return w.ResponseWriter.Write(data)
}

// Unwrap lets http.ResponseController reach the writer underneath.
func (w *capturingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// check names what in an answer the contract does not describe: an answer
// to no operation is an Error, but HEAD's, which carries no body over HTTP.
func check(doc *openapi3.T, r *http.Request, status int, contentType string, body []byte) []string {
	media, _, _ := mime.ParseMediaType(contentType)
	schema := doc.Components.Schemas["Error"]
	if op := operation(doc, r); op != nil {
		response, declared := op.Responses.Status(status), strconv.Itoa(status)
		if response == nil {
			response, declared = op.Responses.Default(), "default"
		}
		if response == nil {
			return []string{fmt.Sprintf("%s declares no status %d", op.OperationID, status)}
		}
		mu.Lock()
		answered[op.OperationID] = true
		answered[op.OperationID+" "+declared] = true
		mu.Unlock()

		content := response.Value.Content.Get(media)
		if content == nil {
			return []string{fmt.Sprintf("%s %s declares no media type %q", op.OperationID, declared, contentType)}
		}
		schema = content.Schema
	} else if r.Method == http.MethodHead && len(body) == 0 {
		return nil
	}

	if media != "application/json" {
		return []string{fmt.Sprintf("content type %q is not JSON", contentType)}
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return []string{fmt.Sprintf("body is not JSON: %v: %q", err, body)}
	}
	if err := schema.Value.VisitJSON(value, openapi3.VisitAsResponse(), openapi3.MultiErrors()); err != nil {
		return []string{err.Error()}
	}
	var problems []string
	undeclared(schema.Value, value, "", &problems)
	return problems
}

// operation finds the operation the contract routes r to, or nil.
func operation(doc *openapi3.T, r *http.Request) *openapi3.Operation {
	escaped, ok := strings.CutPrefix(r.URL.EscapedPath(), prefix)
	if !ok {
		return nil
	}
	segments := strings.Split(escaped, "/")
	for _, template := range doc.Paths.InMatchingOrder() {
		if matches(strings.Split(template, "/"), segments) {
			if op := doc.Paths.Value(template).GetOperation(r.Method); op != nil {
				return op
			}
		}
	}
	return nil
}

// matches says whether every segment of a path fits its pattern's: the
// same text, or any non-empty text for a {parameter}.
func matches(template, segments []string) bool {
	if len(template) != len(segments) {
		return false
	}
	for i, part := range template {
		if part != segments[i] && (!strings.HasPrefix(part, "{") || segments[i] == "") {
			return false
		}
	}
	return true
}

// undeclared adds to problems each member of value, at any depth, that no
// applicable schema declares: an object some schema gives properties is a
// structure, not a map, unless a schema allows additional properties.
func undeclared(schema *openapi3.Schema, value any, at string, problems *[]string) {
	schemas := applicable(schema, value)
	switch value := value.(type) {
	case []any:
		for i, item := range value {
			for _, s := range schemas {
				if s.Items != nil {
					undeclared(s.Items.Value, item, fmt.Sprintf("%s[%d]", at, i), problems)
				}
			}
		}

	case map[string]any:
		structured, open := false, false
		for _, s := range schemas {
			structured = structured || len(s.Properties) > 0
			open = open || s.AdditionalProperties.Schema != nil || (s.AdditionalProperties.Has != nil && *s.AdditionalProperties.Has)
		}
		for name, member := range value {
			declared := false
			for _, s := range schemas {
				if property := s.Properties[name]; property != nil {
					declared = true
					undeclared(property.Value, member, at+"."+name, problems)
				} else if extra := s.AdditionalProperties.Schema; extra != nil {
					declared = true
					undeclared(extra.Value, member, at+"."+name, problems)
				}
			}
			if !declared && structured && !open {
				*problems = append(*problems, fmt.Sprintf("%s.%s is not declared", at, name))
			}
		}
	}
}

// applicable is schema and, through allOf, oneOf and anyOf, each schema
// it composes that value satisfies.
func applicable(schema *openapi3.Schema, value any) []*openapi3.Schema {
	schemas := []*openapi3.Schema{schema}
	for _, branch := range schema.AllOf {
		schemas = append(schemas, applicable(branch.Value, value)...)
	}
	for _, branch := range append(slices.Clone(schema.OneOf), schema.AnyOf...) {
		if branch.Value.VisitJSON(value, openapi3.VisitAsResponse()) == nil {
			schemas = append(schemas, applicable(branch.Value, value)...)
		}
	}
	return schemas
}
