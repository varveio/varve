// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build embedui

package ui

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestEmbeddedBundleIsPresentWithoutSourceMaps(t *testing.T) {
	assets, err := embeddedAssets()
	if err != nil {
		t.Fatal(err)
	}
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	// The placeholder's title is "Varve UI not built", so only the built bundle matches.
	if !bytes.Contains(index, []byte("<title>Varve</title>")) {
		t.Fatalf("embedded index is not the built Varve UI: %q", index)
	}
	if err := fs.WalkDir(assets, ".", func(name string, _ fs.DirEntry, err error) error {
		if err == nil && path.Ext(name) == ".map" {
			t.Fatalf("source map embedded: %s", name)
		}

		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestEmbeddedBundleIsServedUnderABasePath serves the built bundle under
// /demo: the document, at a page's own address, names each of its files
// under the base path, each is served there, and nothing in the document
// starts at the root or stays relative to the page.
func TestEmbeddedBundleIsServedUnderABasePath(t *testing.T) {
	assets, err := embeddedAssets()
	if err != nil {
		t.Fatal(err)
	}
	api := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		_, _ = response.Write([]byte(`{}`))
	})
	handler := newHandler(assets, api, testHosts(), "/demo", "", "", time.Now(), time.Now, false)
	get := func(target string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, newOriginRequest(http.MethodGet, testHost, target, nil))

		return response
	}

	built, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(built, []byte(`<meta name="varve-base-path" content="`+basePathPlaceholder+`"`)) != 1 {
		t.Fatalf("built index does not carry the base path placeholder once: %s", built)
	}

	reference := regexp.MustCompile(`(?:src|href)="([^"]*)"`)
	for _, page := range []string{"/demo/", "/demo/s/work/logs/build.txt", "/demo/inventories/work"} {
		response := get(page)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s: status %d", page, response.Code)
		}
		document := response.Body.String()
		assertDocumentNonce(t, response)
		if !strings.Contains(document, `<meta name="varve-base-path" content="/demo"`) {
			t.Fatalf("GET %s: document does not name the base path: %s", page, document)
		}

		references := reference.FindAllStringSubmatch(document, -1)
		if len(references) < 3 {
			t.Fatalf("GET %s: document names %d files, want its icon, script and style: %s", page, len(references), document)
		}
		for _, match := range references {
			if !strings.HasPrefix(match[1], "/demo/") {
				t.Errorf("GET %s: document names %q outside the base path", page, match[1])
				continue
			}
			if file := get(match[1]); file.Code != http.StatusOK || file.Body.Len() == 0 {
				t.Errorf("GET %s: status %d, %d bytes", match[1], file.Code, file.Body.Len())
			}
			if file := get(strings.TrimPrefix(match[1], "/demo")); file.Code != http.StatusNotFound {
				t.Errorf("GET %s outside the base path: status %d, want 404", strings.TrimPrefix(match[1], "/demo"), file.Code)
			}
		}
	}

	// The scripts and styles name each other relatively, so none of them
	// holds a file's address that starts at the root.
	rooted := regexp.MustCompile("[\"'`(]/(?:assets/|favicon)")
	if err := fs.WalkDir(assets, "assets", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || (path.Ext(name) != ".js" && path.Ext(name) != ".css") {
			return err
		}
		data, err := fs.ReadFile(assets, name)
		if err != nil {
			return err
		}
		if found := rooted.Find(data); found != nil {
			t.Errorf("%s holds the rooted address %q", name, found)
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for target, want := range map[string]int{
		"/demo/ui/config":     http.StatusOK,
		"/demo/ui/health":     http.StatusOK,
		"/demo/api/v1/record": http.StatusOK,
		"/demo":               http.StatusPermanentRedirect,
		"/":                   http.StatusNotFound,
		"/ui/config":          http.StatusNotFound,
		"/api/v1/record":      http.StatusNotFound,
	} {
		if response := get(target); response.Code != want {
			t.Errorf("GET %s: status %d, want %d", target, response.Code, want)
		}
	}
}

// TestEmbeddedBundleCarriesTheSitePage serves the built bundle with and
// without a site file's page: the served document, parsed as a link preview
// parses it, has one title and one of each metadata element, and they hold
// the page's text or Varve's own.
func TestEmbeddedBundleCarriesTheSitePage(t *testing.T) {
	assets, err := embeddedAssets()
	if err != nil {
		t.Fatal(err)
	}
	serve := func(site *Site) string {
		t.Helper()
		handler := newHandler(assets, http.NotFoundHandler(), testHosts(), "", "", "", time.Now(), time.Now, false)
		handler.site = site
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, newOriginRequest(http.MethodGet, testHost, "/s/archive", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d", response.Code)
		}

		return response.Body.String()
	}

	assertPageMetadata(t, serve(nil), "Varve", varveDescription)
	page := &SitePage{Title: new("Harbor lab archive · Varve"), Description: new("A snapshot of the harbor lab's archive bucket.")}
	assertPageMetadata(t, serve(&Site{Page: page}), *page.Title, *page.Description)
}
