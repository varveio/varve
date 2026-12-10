// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/service"
)

// TestFindAsksAShortQueryWithGet runs find through a server: a query whose
// address fits is asked with GET /api/v1/paths, a longer one with POST
// /api/v1/paths/query, and both print the same rows, page by page with
// --all, a page of each form reading the cursor of the other.
func TestFindAsksAShortQueryWithGet(t *testing.T) {
	ctx := context.Background()
	backend, closeRecord, err := service.OpenBackend(ctx, service.Home(filepath.Join(t.TempDir(), "home")), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	api := service.NewAPIHandler(backend)
	var mu sync.Mutex
	var asked []string
	onePage := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/paths") {
			mu.Lock()
			asked = append(asked, r.Method+" "+r.URL.RequestURI())
			if onePage {
				pageOfOne(t, r)
			}
			mu.Unlock()
		}
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	t.Setenv("VARVE_ENDPOINT", server.URL)
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")

	try := func(args ...string) (string, string, int) {
		var stdout, stderr bytes.Buffer
		root := cli.New(nil, nil, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		exit := cli.Run(ctx, root, args)
		return stdout.String(), stderr.String(), exit
	}
	run := func(args ...string) string {
		t.Helper()
		stdout, stderr, exit := try(args...)
		if exit != 0 {
			t.Fatalf("%q: exit %d: %s", args, exit, stderr)
		}
		return stdout
	}
	ask := func(args ...string) (string, []string) {
		t.Helper()
		mu.Lock()
		asked = nil
		mu.Unlock()
		out := run(args...)
		mu.Lock()
		defer mu.Unlock()
		return out, asked
	}
	methods := func(requests []string) string {
		var words []string
		for _, request := range requests {
			method, _, _ := strings.Cut(request, " ")
			words = append(words, method)
		}
		return strings.Join(words, " ")
	}

	run("storage", "add", "s3://example-archive", "--slug", "archive", "--s3-region", "eu-west-1")
	for _, path := range []string{"atlas/", "sigma/", "vega/"} {
		run("register", "archive:"+path, "--no-refresh")
	}

	short, requests := ask("find", "archive:", "-q", "path:*", "-o", "tsv")
	if !strings.Contains(short, "\tsigma/\t") {
		t.Fatalf("a short query printed %q", short)
	}
	id, _, _ := strings.Cut(strings.Split(short, "\n")[1], "\t")
	want := url.Values{"storage_ids": {id}, "under_path": {""}, "query": {"path:*"}}
	if len(requests) != 1 || !askedGet(requests[0], want) {
		t.Fatalf("a short query asked %q, want GET /api/v1/paths with %v", requests, want)
	}

	long := strings.TrimSpace(strings.Repeat("path:* ", 400))
	got, requests := ask("find", "archive:", "-q", long, "-o", "tsv")
	if methods(requests) != "POST" || got != short {
		t.Errorf("a long query asked %q and printed %q, want one POST and %q", requests, got, short)
	}

	// The server answers a row a page, as if each were a thousand.
	onePage = true
	paged, requests := ask("find", "archive:", "-q", "path:*", "--all", "-o", "tsv")
	if len(requests) != strings.Count(short, "\n")-1 || strings.Contains(methods(requests), "POST") || paged != short {
		t.Errorf("--all asked %q and printed %q, want a GET for each row and %q", requests, paged, short)
	}

	// A key that holds a comma is one element of group_by, asked by GET;
	// an empty key alone has no GET form, since group_by= is the empty
	// list, and is posted. Each is refused as the server refuses the body.
	for _, key := range []string{"project,area", ""} {
		mu.Lock()
		asked = nil
		mu.Unlock()
		_, stderr, exit := try("find", "archive:", "--group-by", key, "-o", "json")
		mu.Lock()
		requests := asked
		mu.Unlock()
		want := url.Values{"storage_ids": {id}, "under_path": {""}, "include": {"groups"}, "group_by": {key}}
		form := len(requests) == 1 && askedGet(requests[0], want)
		if key == "" {
			form = methods(requests) == "POST"
		}
		if !form || exit != 1 || !strings.Contains(stderr, `"code": "INVALID_KEY"`) {
			t.Errorf("--group-by %q asked %q, exit %d: %s; want one GET with %v, or one POST for an empty key, refused with INVALID_KEY", key, requests, exit, stderr, want)
		}
	}

	// Two keys are group_by twice, in order.
	grouped, requests := ask("find", "archive:", "--group-by", "project", "--group-by", "area", "-o", "json")
	want = url.Values{"storage_ids": {id}, "under_path": {""}, "include": {"groups"}, "group_by": {"project", "area"}}
	if len(requests) != 1 || !askedGet(requests[0], want) || !strings.Contains(grouped, `"project"`) {
		t.Errorf("two keys asked %q and printed %s, want one GET with %v", requests, grouped, want)
	}

	// A query whose first address fits and whose next, with its cursor,
	// does not: the cursor of a GET reads the next page by POST.
	mixed := false
	for words := 100; words < 200 && !mixed; words++ {
		query := strings.TrimSpace(strings.Repeat("path:* ", words))
		got, requests := ask("find", "archive:", "-q", query, "--all", "-o", "tsv")
		if got != short {
			t.Fatalf("%d terms printed %q, want %q", words, got, short)
		}
		mixed = strings.HasPrefix(methods(requests), "GET POST")
	}
	if !mixed {
		t.Error("no query asked its first page by GET and its next by POST")
	}
}

// pageOfOne asks r, a query of paths in either form, for a page of one
// row.
func pageOfOne(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Method == http.MethodGet {
		query := r.URL.Query()
		query.Set("limit", "1")
		r.URL.RawQuery = query.Encode()
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	body["limit"] = 1
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
}

// askedGet reports whether request, as "METHOD URI", is a GET of
// /api/v1/paths whose parameters are want, in any order.
func askedGet(request string, want url.Values) bool {
	method, uri, _ := strings.Cut(request, " ")
	path, query, _ := strings.Cut(uri, "?")
	got, err := url.ParseQuery(query)
	return method == http.MethodGet && path == "/api/v1/paths" && err == nil && reflect.DeepEqual(got, want)
}
