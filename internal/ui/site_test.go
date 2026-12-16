// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

const fullSiteFile = `{
  "notice": {
    "text": "A public copy of example data.",
    "links": [ { "label": "About", "url": "https://example.org/about" } ],
    "button": { "label": "Get it", "url": "https://example.org/get" }
  },
  "footer": { "text": "Hosted by Example.", "links": [ { "label": "Terms", "url": "https://example.org/terms?a=1#b" } ] },
  "page": { "title": "Example archive · Varve", "description": "A public copy of example data." },
  "read_only": { "controls": "show", "save_message": "Nothing is kept here." }
}`

func TestParseSiteAcceptsAFullFile(t *testing.T) {
	site, err := parseSite([]byte(fullSiteFile))
	if err != nil {
		t.Fatal(err)
	}

	want := &Site{
		Notice: &SiteNotice{
			Text:   "A public copy of example data.",
			Links:  []SiteLink{{Label: "About", URL: "https://example.org/about"}},
			Button: &SiteLink{Label: "Get it", URL: "https://example.org/get"},
		},
		Footer:   &SiteFooter{Text: new("Hosted by Example."), Links: []SiteLink{{Label: "Terms", URL: "https://example.org/terms?a=1#b"}}},
		Page:     &SitePage{Title: new("Example archive · Varve"), Description: new("A public copy of example data.")},
		ReadOnly: &SiteReadOnly{Controls: new(siteControlsShow), SaveMessage: new("Nothing is kept here.")},
	}
	if !reflect.DeepEqual(site, want) {
		t.Fatalf("site = %+v, want %+v", site, want)
	}
}

func TestParseSiteAcceptsEveryMemberAlone(t *testing.T) {
	for _, file := range []string{
		`{}`,
		`{"notice":{"text":"Only text"}}`,
		`{"notice":{"text":"t","links":[]}}`,
		`{"footer":{"text":"Only text"}}`,
		`{"footer":{"links":[{"label":"Only a link","url":"https://example.org"}]}}`,
		`{"page":{"title":"Only a title"}}`,
		`{"page":{"description":"Only a description"}}`,
		`{"read_only":{}}`,
		`{"read_only":{"controls":"hide","save_message":"kept for later"}}`,
		`{"read_only":{"controls":"show"}}`,
		"\xef\xbb\xbf" + `{"notice":{"text":"after a byte order mark"}}`,
	} {
		if _, err := parseSite([]byte(file)); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
}

func TestParseSiteRefusals(t *testing.T) {
	link := func(url string) string {
		return `{"footer":{"links":[{"label":"l","url":"` + url + `"}]}}`
	}
	fourLinks := strings.TrimSuffix(strings.Repeat(`{"label":"l","url":"https://example.org"},`, 4), ",")

	for _, test := range []struct {
		name, file, want string
	}{
		{"not JSON", `notice: hello`, "it is not JSON"},
		{"an empty file", ``, "it is not JSON"},
		{"a list", `[]`, "the file must be one JSON object"},
		{"null", `null`, "the file must be one JSON object"},
		{"two values", `{} {}`, "the file must be one JSON object"},
		{"an unknown member", `{"notice":{"text":"t","html":"<b>"}}`, `unknown member "html"`},
		{"a member of the wrong type", `{"notice":{"text":7}}`, "notice.text has the wrong type"},
		{"a member of a link of the wrong type", `{"footer":{"links":[{"label":"l","url":true}]}}`, "footer.links[0].url has the wrong type"},
		{"a notice without text", `{"notice":{"links":[]}}`, "notice.text must not be empty"},
		{"a blank notice", `{"notice":{"text":"  "}}`, "notice.text must not be empty"},
		{"four notice links", `{"notice":{"text":"t","links":[` + fourLinks + `]}}`, "notice.links has 4 links, at most 3"},
		{"an empty footer", `{"footer":{}}`, "footer must have text or links"},
		{"a blank footer text", `{"footer":{"text":" ","links":[{"label":"l","url":"https://example.org"}]}}`, "footer.text must not be empty"},
		{"an empty page", `{"page":{}}`, "page must have a title or a description"},
		{"a blank page title", `{"page":{"title":" "}}`, "page.title must not be empty"},
		{"a blank page description", `{"page":{"title":"t","description":""}}`, "page.description must not be empty"},
		{"a page title of the wrong type", `{"page":{"title":["t"]}}`, "page.title has the wrong type"},
		{"a long page title", `{"page":{"title":"` + strings.Repeat("é", 71) + `"}}`, "page.title has 71 characters, at most 70"},
		{"a long page description", `{"page":{"description":"` + strings.Repeat("é", 201) + `"}}`, "page.description has 201 characters, at most 200"},
		{"a blank save message", `{"read_only":{"controls":"show","save_message":"  "}}`, "read_only.save_message must not be empty"},
		{"empty controls", `{"read_only":{"controls":""}}`, `read_only.controls must be "hide" or "show"`},
		{"a long notice label", `{"notice":{"text":"t","links":[{"label":"` + strings.Repeat("é", 21) + `","url":"https://example.org"}]}}`, "notice.links[0].label has 21 characters, at most 20"},
		{"a long button label", `{"notice":{"text":"t","button":{"label":"` + strings.Repeat("é", 25) + `","url":"https://example.org"}}}`, "notice.button.label has 25 characters, at most 24"},
		{"a long footer label", `{"footer":{"links":[{"label":"` + strings.Repeat("é", 41) + `","url":"https://example.org"}]}}`, "footer.links[0].label has 41 characters, at most 40"},
		{"a link without a label", `{"footer":{"links":[{"url":"https://example.org"}]}}`, "footer.links[0].label must not be empty"},
		{"a link without a url", `{"notice":{"text":"t","links":[{"label":"a","url":"https://example.org"},{"label":"b"}]}}`, "notice.links[1].url must be an https:// URL"},
		{"an http link", link("http://example.org"), "footer.links[0].url must be an https:// URL"},
		{"a script link", link("javascript:alert(1)"), "footer.links[0].url must be an https:// URL"},
		{"a relative link", link("/about"), "footer.links[0].url must be an https:// URL"},
		{"a link without a host", link("https:///about"), "footer.links[0].url must be an https:// URL"},
		{"a port that is none", link("https://example.org:99999/"), "footer.links[0].url must be an https:// URL"},
		{"a button that is not https", `{"notice":{"text":"t","button":{"label":"l","url":"ftp://example.org"}}}`, "notice.button.url must be an https:// URL"},
		{"unknown controls", `{"read_only":{"controls":"disable"}}`, `read_only.controls must be "hide" or "show"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			site, err := parseSite([]byte(test.file))
			if err == nil {
				t.Fatalf("accepted as %+v, want the error %q", site, test.want)
			}
			if err.Error() != test.want {
				t.Fatalf("error = %q, want %q", err, test.want)
			}
		})
	}
}

func TestLoadSiteNamesTheFile(t *testing.T) {
	folder := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return path
	}

	missing := filepath.Join(folder, "absent.json")
	if _, err := LoadSite(missing); err == nil || !strings.HasPrefix(err.Error(), "site file "+missing+": it cannot be read: ") || strings.Count(err.Error(), missing) != 1 {
		t.Fatalf("missing file: %v", err)
	}

	refused := write("refused.json", `{"notice":{"text":"t","color":"red"}}`)
	if _, err := LoadSite(refused); err == nil || err.Error() != "site file "+refused+`: unknown member "color"` {
		t.Fatalf("refused file: %v", err)
	}

	long := write("long.json", `{}`+strings.Repeat(" ", siteFileMaxBytes))
	if _, err := LoadSite(long); err == nil || err.Error() != "site file "+long+": it is longer than 65536 bytes" {
		t.Fatalf("long file: %v", err)
	}

	if site, err := LoadSite(write("site.json", fullSiteFile)); err != nil || site.Notice == nil || site.ReadOnly == nil {
		t.Fatalf("valid file: %+v, %v", site, err)
	}
}

func TestOptionsRefuseAReadOnlyMemberOnAServerThatIsNotReadOnly(t *testing.T) {
	site := &Site{ReadOnly: &SiteReadOnly{}}

	err := Options{Site: site}.Validate()
	if err == nil || !strings.Contains(err.Error(), "read_only") || !strings.Contains(err.Error(), "--read-only") {
		t.Fatalf("without --read-only: %v", err)
	}
	if err := (Options{Site: site, ReadOnly: true}).Validate(); err != nil {
		t.Fatalf("with --read-only: %v", err)
	}
	if err := (Options{Site: &Site{Notice: &SiteNotice{Text: "t"}}}).Validate(); err != nil {
		t.Fatalf("a notice on a writable server: %v", err)
	}
}

func TestConfigCarriesTheSite(t *testing.T) {
	config := func(site *Site) string {
		handler := newHandler(fstest.MapFS{}, http.NotFoundHandler(), testHosts(), "", "", "", time.Now(), time.Now, false)
		handler.site = site
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, newOriginRequest(http.MethodGet, testHost, "/ui/config", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d", response.Code)
		}

		return response.Body.String()
	}

	if got, want := config(nil), `{"auth_required":false}`+"\n"; got != want {
		t.Fatalf("config without a site = %q, want %q", got, want)
	}

	site, err := parseSite([]byte(`{"notice":{"text":"Hello.","links":[],"button":{"label":"Get it","url":"https://example.org/get"}},"read_only":{"controls":"show"}}`))
	if err != nil {
		t.Fatal(err)
	}
	// An empty list is served as no list.
	want := `{"auth_required":false,"site":{"notice":{"text":"Hello.","button":{"label":"Get it","url":"https://example.org/get"}},"read_only":{"controls":"show"}}}` + "\n"
	if got := config(site); got != want {
		t.Fatalf("config with a site =\n%s\nwant\n%s", got, want)
	}
}

// TestIndexCarriesTheSitePage serves the source document of the browser
// (ui/index.html): a site file's page is written into its title and
// description elements as text, and without one the document is served as
// it always was.
func TestIndexCarriesTheSitePage(t *testing.T) {
	index, err := os.ReadFile(filepath.Join("..", "..", "ui", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	serve := func(site *Site) string {
		t.Helper()
		handler := newHandler(fstest.MapFS{"index.html": {Data: index}}, http.NotFoundHandler(), testHosts(), "", "", "", time.Now(), time.Now, false)
		handler.site = site
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, newOriginRequest(http.MethodGet, testHost, "/s/archive", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d", response.Code)
		}
		nonce := assertDocumentNonce(t, response)

		return strings.Replace(response.Body.String(), nonce, cspNoncePlaceholder, 1)
	}
	served := strings.Replace(string(index), basePathPlaceholder, "", 1)

	for _, site := range []*Site{nil, {Notice: &SiteNotice{Text: "A public copy."}}} {
		if got := serve(site); got != served {
			t.Fatalf("with %+v the document =\n%s\nwant\n%s", site, got, served)
		}
	}

	const (
		title       = "nf-core megatests · Varve"
		description = "Read-only snapshot of nf-core's public test bucket: follow results folders to recorded Nextflow runs, work directories and failing tasks."
		escaped     = "Read-only snapshot of nf-core&#39;s public test bucket: follow results folders to recorded Nextflow runs, work directories and failing tasks."
	)
	document := serve(&Site{Page: &SitePage{Title: new(title), Description: new(description)}})
	for _, want := range []string{
		"<title>" + title + "</title>",
		`<meta property="og:title" content="` + title + `" />`,
		`<meta name="description" content="` + escaped + `" />`,
		`<meta property="og:description" content="` + escaped + `" />`,
		`<meta property="og:site_name" content="Varve" />`,
	} {
		if strings.Count(document, want) != 1 {
			t.Errorf("document does not hold %s once:\n%s", want, document)
		}
	}
	if strings.Contains(document, "<title>Varve</title>") || strings.Contains(document, "A record of the folders") {
		t.Errorf("document keeps Varve's own title or description:\n%s", document)
	}

	// Markup is text, in an element's text and in an attribute.
	document = serve(&Site{Page: &SitePage{Title: new(`<b>"Tom" & 'Jerry'</b>`)}})
	const markup = `&lt;b&gt;&#34;Tom&#34; &amp; &#39;Jerry&#39;&lt;/b&gt;`
	if !strings.Contains(document, "<title>"+markup+"</title>") || !strings.Contains(document, `<meta property="og:title" content="`+markup+`" />`) {
		t.Errorf("title is not escaped:\n%s", document)
	}
	// A page without a description keeps Varve's own.
	if strings.Count(document, `content="A record of the folders`) != 2 {
		t.Errorf("description is not Varve's own:\n%s", document)
	}
}

func TestInjectPage(t *testing.T) {
	page := &SitePage{Title: new("Archive"), Description: new("A copy.")}

	// The stand-in for an unbuilt bundle has no og: elements.
	got, err := injectPage([]byte(`<meta name="description" content="not built" /><title>Varve UI not built</title>`), page)
	if want := `<meta name="description" content="A copy." /><title>Archive</title>`; err != nil || string(got) != want {
		t.Fatalf("document = %q, %v; want %q", got, err, want)
	}

	if _, err := injectPage([]byte(`<title>a</title><title>b</title>`), page); err == nil {
		t.Fatal("two titles accepted")
	}
	if _, err := injectPage([]byte(`<title>a`), page); err == nil {
		t.Fatal("an unclosed title accepted")
	}
}
