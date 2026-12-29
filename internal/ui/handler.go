// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/klauspost/compress/gzhttp"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/loopback"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

// SessionHeader carries the ephemeral browser-session authorization token.
const SessionHeader = "X-Varve-UI-Session"

const (
	baseContentSecurityPolicy = "default-src 'self'; connect-src 'self'; img-src 'self'; style-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'"
	cspNoncePlaceholder       = "__VARVE_CSP_NONCE__"
	// basePathPlaceholder is the content of the document's varve-base-path
	// meta element as the build leaves it; the page reads the base path there.
	basePathPlaceholder = "__VARVE_BASE_PATH__"
	// relativeReference opens each address the built document gives its own
	// files: the bundle is built with relative addresses (ui/vite.config.ts),
	// and the document is served at every page's address, so each is rewritten
	// to start at the base path.
	relativeReference = `="./`
	// healthPath is the liveness route for a load balancer or an orchestrator.
	healthPath = "/ui/health"
)

type handler struct {
	assets       fs.FS
	api          http.Handler
	hosts        loopback.HostMatcher
	bootstrap    string
	session      string
	authRequired bool
	expires      time.Time
	now          func() time.Time
	bootstrapMux sync.Mutex
	used         bool
	// basePath is empty or /PREFIX (cleanBasePath): the handler answers only
	// under it.
	basePath string
	// compressed is route, gzipped for a client that accepts it where the
	// answer is of a kind and size worth it.
	compressed http.Handler
	// site is the content of the site file, or nil without one: the server
	// sets it. It is served in the answer of /ui/config.
	site *Site
	// clientsRead is Options.ClientsRead.
	clientsRead bool
	// readOnly is set for a server over a read-only API handler
	// (server.Backend.ReadOnly): the server sets it. The bridge then
	// leaves which operations and parameters are answered to that
	// handler's own classification, which refuses every write and every
	// read past the record and bounds the costly reads.
	readOnly bool
}

func newHandler(assets fs.FS, api http.Handler, hosts loopback.HostMatcher, basePath, bootstrap, session string, expires time.Time, now func() time.Time, authRequired bool) *handler {
	handler := &handler{
		assets:       assets,
		api:          api,
		hosts:        hosts,
		basePath:     basePath,
		bootstrap:    bootstrap,
		session:      session,
		authRequired: authRequired,
		expires:      expires,
		now:          now,
	}
	handler.compressed = gzhttp.GzipHandler(http.HandlerFunc(handler.route))

	return handler
}

// ServeHTTP answers the health route first, for any Host: a probe names the
// address it dials, not a name a browser uses, and the answer says nothing
// of the record. Every other request passes Host and Origin admission, then
// is answered only under the base path.
//
// The base path and every route are matched on the path as the request
// spells it, escapes included, so a proxy in front that admits or refuses by
// the literal path reads a request as this handler does: an encoded form of
// the prefix, of a route or of a separator names none of them.
func (handler *handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	setSecurityHeaders(response.Header(), "")
	inner, under := handler.below(request.URL.EscapedPath())
	if under && inner == healthPath {
		handler.serveHealth(response, request)
		return
	}
	if under && (inner == "/ui/session" || inner == "/ui/config" || inner == "/api" || strings.HasPrefix(inner, "/api/")) {
		response.Header().Set("Cache-Control", "no-store")
	}

	if !handler.hosts.Allows(request.Host) {
		handler.writeError(response, http.StatusForbidden, "FORBIDDEN", "request Host is not permitted")
		return
	}
	// A browser sends at most one Origin. TLS-terminating forwards can
	// supply an HTTPS origin for the same Host.
	if origins := request.Header.Values("Origin"); len(origins) > 1 ||
		(len(origins) == 1 && !originNamesHost(origins[0], request.Host)) {
		handler.writeError(response, http.StatusForbidden, "FORBIDDEN", "request Origin is not permitted")
		return
	}

	if handler.basePath == "" {
		handler.answer(response, request)
		return
	}
	if !under {
		http.NotFound(response, request)
		return
	}
	if inner == "" {
		target := url.URL{Path: handler.basePath + "/", RawQuery: request.URL.RawQuery}
		http.Redirect(response, request, target.String(), http.StatusPermanentRedirect)
		return
	}
	http.StripPrefix(handler.basePath, http.HandlerFunc(handler.answer)).ServeHTTP(response, request)
}

// answer routes an admitted request by its path below the base path, and
// compresses the answer. The session answer carries the session token, so
// it is never compressed: a compressed secret beside text a page chose can
// leak through the answer's length (BREACH).
func (handler *handler) answer(response http.ResponseWriter, request *http.Request) {
	if request.URL.EscapedPath() == "/ui/session" {
		handler.route(response, request)
		return
	}
	handler.compressed.ServeHTTP(response, request)
}

// originNamesHost reports whether origin is http:// or https:// followed by
// host. A browser leaves the default port of its scheme out of Origin, and
// a proxy may forward the Host with it, so that one port, 80 for http and
// 443 for https, is read as no port on both sides. Any other port must be
// spelled alike in both. host has passed admission, so it is a name the
// listener answers for, with at most one port.
func originNamesHost(origin, host string) bool {
	for _, scheme := range []struct{ prefix, defaultPort string }{{"http://", ":80"}, {"https://", ":443"}} {
		if authority, ok := strings.CutPrefix(origin, scheme.prefix); ok {
			return strings.TrimSuffix(authority, scheme.defaultPort) == strings.TrimSuffix(host, scheme.defaultPort)
		}
	}

	return false
}

// below returns the part of an escaped request path below the base path,
// empty for the base path itself, and false for a path outside it, one that
// only starts like the base path included. The base path has no character
// that is ever escaped (cleanBasePath), so an escaped path under it starts
// with it letter for letter.
func (handler *handler) below(escapedPath string) (string, bool) {
	inner, ok := strings.CutPrefix(escapedPath, handler.basePath)
	if !ok || handler.basePath != "" && inner != "" && !strings.HasPrefix(inner, "/") {
		return "", false
	}

	return inner, true
}

// route answers an admitted request by its escaped path below the base path.
func (handler *handler) route(response http.ResponseWriter, request *http.Request) {
	switch escaped := request.URL.EscapedPath(); {
	case escaped == "/ui/config":
		handler.serveConfig(response, request)
	case escaped == "/ui/session":
		handler.exchange(response, request)
	case escaped == "/api" || strings.HasPrefix(escaped, "/api/"):
		handler.serveAPI(response, request)
	default:
		handler.serveAsset(response, request)
	}
}

// serveHealth reports that the server answers requests. It reads nothing of
// the record, so a slow read never delays it, and needs no session.
func (handler *handler) serveHealth(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		response.Header().Set("Allow", "GET, HEAD")
		handler.writeError(response, http.StatusMethodNotAllowed, "INVALID_REQUEST", "the health check requires GET or HEAD")
		return
	}

	handler.writeJSON(response, http.StatusOK, map[string]string{"status": "ok"})
}

// uiConfig is the answer of /ui/config.
type uiConfig struct {
	AuthRequired bool  `json:"auth_required"`
	ClientsRead  bool  `json:"clients_read,omitempty"`
	Site         *Site `json:"site,omitempty"`
}

func (handler *handler) serveConfig(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		handler.writeError(response, http.StatusMethodNotAllowed, "INVALID_REQUEST", "UI configuration requires GET")
		return
	}

	handler.writeJSON(response, http.StatusOK, uiConfig{AuthRequired: handler.authRequired, ClientsRead: handler.clientsRead, Site: handler.site})
}

func (handler *handler) exchange(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		handler.writeError(response, http.StatusMethodNotAllowed, "INVALID_REQUEST", "session exchange requires POST")
		return
	}
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		handler.writeError(response, http.StatusBadRequest, "INVALID_REQUEST", "session exchange requires application/json")
		return
	}

	request.Body = http.MaxBytesReader(response, request.Body, 4<<10)
	var input *struct {
		Bootstrap string `json:"bootstrap"`
	}
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input == nil {
		handler.writeError(response, http.StatusBadRequest, "INVALID_REQUEST", "invalid session exchange")
		return
	}
	if err := requireJSONEOF(decoder); err != nil {
		handler.writeError(response, http.StatusBadRequest, "INVALID_REQUEST", "invalid session exchange")
		return
	}

	handler.bootstrapMux.Lock()
	valid := !handler.used && handler.now().Before(handler.expires) && equalToken(input.Bootstrap, handler.bootstrap)
	if valid {
		handler.used = true
	}
	handler.bootstrapMux.Unlock()
	if !valid {
		handler.writeError(response, http.StatusUnauthorized, "UNAUTHORIZED", "the UI launch token is invalid or expired")
		return
	}

	handler.writeJSON(response, http.StatusOK, map[string]string{"token": handler.session})
}

func (handler *handler) serveAPI(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	if handler.authRequired && !equalToken(request.Header.Get(SessionHeader), handler.session) {
		handler.writeError(response, http.StatusUnauthorized, "UNAUTHORIZED", "a valid UI session is required")
		return
	}
	// A bridged request names its target in origin form only, the one form
	// ui/proxy-policy.mjs reads a path from, and carries no literal `#`: a
	// browser never sends a fragment, and the two lists would read the path
	// and query around one apart. Either is refused before any route or
	// shape is consulted.
	if !strings.HasPrefix(request.RequestURI, "/") || strings.Contains(request.RequestURI, "#") {
		handler.writeError(response, http.StatusMethodNotAllowed, "INVALID_REQUEST", "the UI does not permit this API operation")
		return
	}
	// A read-only server's API handler answers what it reads and refuses
	// the rest; its routes need no escape in their path.
	if handler.readOnly {
		if strings.Contains(request.URL.EscapedPath(), "%") {
			handler.writeError(response, http.StatusMethodNotAllowed, "INVALID_REQUEST", "the UI does not permit this API operation")
			return
		}
		handler.api.ServeHTTP(response, request)
		return
	}
	route, allowed := allowedAPI(request.Method, request.URL.EscapedPath())
	if !allowed {
		handler.writeError(response, http.StatusMethodNotAllowed, "INVALID_REQUEST", "the UI does not permit this API operation")
		return
	}
	if !admitRequestShape(response, request, route) {
		handler.writeError(response, http.StatusMethodNotAllowed, "INVALID_REQUEST", "the UI does not permit this API operation")
		return
	}

	handler.api.ServeHTTP(response, request)
}

// requestShape names what a bridged route admits beyond its method and path.
type requestShape int

const (
	// v1Query admits the query keys of the matched api/v1 route, each once
	// unless the route repeats it (v1Route.queryAdmitted).
	v1Query requestShape = iota
	// v1Body admits no query, the media type application/json and a JSON
	// object of at most maxShapedBody bytes; the API checks its members.
	v1Body
	// v1NoBody admits no query and no body.
	v1NoBody
	// v1InventoryCreateBody admits no query, the media type of v1Body and
	// exactly the JSON body {}, {"anonymous": boolean}, or {"report": ...}
	// with only server-settable report options.
	v1InventoryCreateBody
	// v1InventoryCommitBody admits no query, the media type of v1Body and
	// exactly the JSON body {"location": string}. The other members, for a
	// listing at a drop-off, stay with the CLI.
	v1InventoryCommitBody
	// v1PathCreateBody admits the media type of v1Body and exactly the JSON
	// body {"path": string}: the browser registers a path and writes on it
	// afterwards.
	v1PathCreateBody
	// v1PathPatchBody admits the media type application/merge-patch+json and
	// a JSON object whose members are among description, tags and
	// attributes; the API checks their values.
	v1PathPatchBody
	// v1RefreshBody admits the media type of v1Body and exactly the JSON
	// body {} or {"source": "live" or "inventory"}: a refresh's limits and
	// a named listing stay with the CLI.
	v1RefreshBody
	// v1StorageCreateBody admits the media type of v1Body and a JSON object
	// that adds one Filesystem, or one Bucket by its URI, with what the
	// browser's form sends, as storageCreateAdmitted says.
	v1StorageCreateBody
	// v1StorageCheckBody admits the media type of v1Body and a JSON object
	// that describes one Bucket, as bucketAdmitted says.
	v1StorageCheckBody
	// v1StoragePatchBody admits the media type of v1PathPatchBody and exactly
	// the JSON body {"inventory_id": string}: the browser puts an inventory in
	// use, and every other edit of a storage stays with the CLI.
	v1StoragePatchBody
	// v1MachinePatchBody admits the media type of v1PathPatchBody and a JSON
	// object whose members are among slug, description and tags; the API
	// checks their values.
	v1MachinePatchBody
	// v1NamedMachinePatchBody admits the same media type and limits the
	// named-machine editors to description and tags.
	v1NamedMachinePatchBody
)

// maxShapedBody bounds the bodies the bridge reads to check their shape. It
// is the server's body budget, 1 MiB as sent (api/v1, *The size of a body*):
// a tag value has no limit of its own beyond that budget, so the largest
// valid edit is a body of exactly the budget. The budget counts the bytes as
// sent, as this bound does, so no body the API would take is refused here
// for its size.
const maxShapedBody = 1 << 20

// bridgeRoute is one allowlisted API route as the bridge enforces it.
type bridgeRoute struct {
	shape requestShape
	// v1 is the matched api/v1 operation.
	v1 *v1Route
}

// v1Route is one api/v1 operation the browser calls: its method, its route
// below /api/v1 with each parameter segment in braces, and the query keys the
// contract gives it. A request admits each key at most once, a key of a list
// in repeated any number of times, and must carry every required key. A route
// with a body shape checks the body against that shape.
type v1Route struct {
	method   string
	pattern  string
	required []string
	optional []string
	// repeated are the keys of a list given once per element.
	repeated []string
	// queryValue checks each value of a matched query key when set, but for
	// a repeated key's one empty value, the empty list (emptyList).
	queryValue func(key, value string) bool
	// body is one of the v1 body shapes for a route checked by its body, and
	// zero for one checked by its query alone. A body route with query keys
	// is checked by both.
	body requestShape
	// emptyBody refuses any body on a route checked by its query.
	emptyBody bool
}

// v1Routes are the api/v1 operations the bridge admits. ui/proxy-policy.mjs
// keeps the same list, and ui/bridge-v1-cases.json holds the requests both
// are tested against. A write enters with the page that makes it.
var v1Routes = []v1Route{
	{method: http.MethodGet, pattern: "/storage", optional: []string{"kind", "limit", "cursor"}},
	{method: http.MethodGet, pattern: "/storage/{storage}"},
	{method: http.MethodGet, pattern: "/storage/{storage}/path", required: []string{"path"}, optional: []string{"include_automatic"}},
	{method: http.MethodGet, pattern: "/storage/{storage}/paths", optional: []string{"under_path", "nearest_descendants", "include_automatic", "limit", "cursor"}},
	{method: http.MethodGet, pattern: "/storage/{storage}/entries", optional: []string{"path", "source", "sort", "direction", "max_duration_seconds", "limit", "cursor", "include_automatic"}},
	{
		method:     http.MethodGet,
		pattern:    "/storage/{storage}/usage",
		optional:   []string{"path", "depth", "sort", "include", "query", "resolution"},
		repeated:   []string{"include"},
		queryValue: usageQueryValueAdmitted,
		emptyBody:  true,
	},
	{method: http.MethodGet, pattern: "/storage/{storage}/path-patterns", optional: []string{"path", "read_large"}, queryValue: patternsQueryValueAdmitted},
	{method: http.MethodGet, pattern: "/record"},
	{method: http.MethodGet, pattern: "/machines", optional: []string{"limit", "cursor"}},
	{method: http.MethodGet, pattern: "/machines/{machine}"},
	{
		method:     http.MethodGet,
		pattern:    "/machines/{machine_or_own}/usage",
		optional:   []string{"path", "depth", "sort", "view", "include", "query", "resolution"},
		repeated:   []string{"include"},
		queryValue: usageQueryValueAdmitted,
		emptyBody:  true,
	},
	{method: http.MethodGet, pattern: "/protocols"},
	{method: http.MethodGet, pattern: "/report-formats"},
	{method: http.MethodGet, pattern: "/cloud-accounts", optional: []string{"limit", "cursor"}},
	{method: http.MethodGet, pattern: "/tag-keys", optional: []string{"include_varve", "limit", "cursor"}},
	{method: http.MethodGet, pattern: "/paths", optional: []string{"storage_ids", "under_path", "strictly_under", "machine", "machine_path", "include_varve", "include_automatic", "query", "include", "sort", "item_attributes", "direction", "limit", "cursor", "group_by", "group_sort", "group_limit", "group_unfiltered_keys", "group_attributes", "group_figures", "group_columns"}, repeated: []string{"storage_ids", "include", "item_attributes", "group_by", "group_attributes"}, emptyBody: true},
	{method: http.MethodPost, pattern: "/paths/query", body: v1Body},
	{method: http.MethodGet, pattern: "/inventories", optional: []string{"storage", "status", "limit", "cursor"}, emptyBody: true},
	{method: http.MethodGet, pattern: "/inventories/{inventory}", emptyBody: true},
	{method: http.MethodPost, pattern: "/inventories/{inventory}/cancel", body: v1NoBody},
	{method: http.MethodPost, pattern: "/inventories/{inventory}/resume", body: v1NoBody},
	{method: http.MethodPost, pattern: "/storage/{storage}/inventories", body: v1InventoryCreateBody},
	{method: http.MethodPost, pattern: "/storage/{storage}/inventories/commit", body: v1InventoryCommitBody},
	{method: http.MethodPost, pattern: "/storage/{storage}/paths", body: v1PathCreateBody},
	{method: http.MethodPatch, pattern: "/storage/{storage}/path", required: []string{"path"}, body: v1PathPatchBody},
	{method: http.MethodPost, pattern: "/storage/{storage}/path/refresh", required: []string{"path"}, body: v1RefreshBody},
	{method: http.MethodPost, pattern: "/storage", body: v1StorageCreateBody},
	{method: http.MethodPost, pattern: "/storage-check", body: v1StorageCheckBody},
	{method: http.MethodPatch, pattern: "/storage/{storage}", body: v1StoragePatchBody},
	{method: http.MethodPatch, pattern: "/record/machine", body: v1MachinePatchBody},
	{method: http.MethodPatch, pattern: "/machines/{machine}", body: v1NamedMachinePatchBody},
	{method: http.MethodGet, pattern: "/machines/{machine_or_own}/mounts", optional: []string{"all"}, emptyBody: true},
}

// v1JSONMediaType is the Content-Type a v1 body admits: application/json,
// optionally with charset=utf-8, ASCII letters in any case. ui/proxy-policy.mjs
// holds the same pattern; v1MediaTypeAdmitted keeps Unicode folding out of it.
var v1JSONMediaType = regexp.MustCompile(`(?i)^application/json(?:[ \t]*;[ \t]*charset=utf-8)?$`)

// v1MergePatchMediaType is the Content-Type a v1 merge patch admits, under
// the rules of v1JSONMediaType. ui/proxy-policy.mjs holds the same pattern.
var v1MergePatchMediaType = regexp.MustCompile(`(?i)^application/merge-patch\+json(?:[ \t]*;[ \t]*charset=utf-8)?$`)

// v1MediaTypeAdmitted reports whether a v1 body's request carries exactly one
// Content-Type field, all ASCII, matching mediaType, and only ASCII
// Connection fields, none nominating it: a proxy drops a nominated field, so
// the API would not receive the value checked here, and the two lists trim
// only ASCII space alike.
func v1MediaTypeAdmitted(header http.Header, mediaType *regexp.Regexp) bool {
	values := header.Values("Content-Type")
	if len(values) != 1 || !isASCII(values[0]) || !mediaType.MatchString(values[0]) {
		return false
	}

	for _, field := range header.Values("Connection") {
		if !isASCII(field) {
			return false
		}
		for _, name := range strings.Split(field, ",") {
			if strings.EqualFold(strings.TrimSpace(name), "Content-Type") {
				return false
			}
		}
	}

	return true
}

// isASCII reports whether text has only ASCII bytes, so that case folding
// and matching read it alike on both lists.
func isASCII(text string) bool {
	for index := range len(text) {
		if text[index] >= utf8.RuneSelf {
			return false
		}
	}

	return true
}

// matchV1 returns the api/v1 operation that a method and an escaped request
// path name, or false when they name none.
func matchV1(method, requestPath string) (*v1Route, bool) {
	rest, ok := strings.CutPrefix(requestPath, "/api/v1/")
	if !ok {
		return nil, false
	}

	segments := strings.Split(rest, "/")
	for index := range v1Routes {
		route := &v1Routes[index]
		if route.method == method && route.matches(segments) {
			return route, true
		}
	}

	return nil, false
}

func (route *v1Route) matches(segments []string) bool {
	pattern := strings.Split(strings.TrimPrefix(route.pattern, "/"), "/")
	if len(pattern) != len(segments) {
		return false
	}

	for index, part := range pattern {
		if !v1SegmentAdmitted(part, segments[index]) {
			return false
		}
	}

	return true
}

// v1SegmentAdmitted reports whether an escaped segment fills one segment of a
// route. A parameter admits only a slug, a tag key or the canonical spelling
// of an ID in ASCII letters of any case, as the API reads an ID (an inventory
// has no slug, so only its ID), none of whose
// characters is ever escaped, so an escape of any kind, an empty segment and a
// dot segment are refused. The machine of listMachineMounts and
// getMachineUsage also admits `-`, the record's own machine.
func v1SegmentAdmitted(part, segment string) bool {
	switch part {
	case "{storage}":
		id, err := extid.ParseStorageID(segment)
		return v1Slug(segment) || err == nil && isASCII(segment) && id.String() == strings.ToLower(segment)
	case "{machine}":
		id, err := extid.ParseMachineID(segment)
		return v1Slug(segment) || err == nil && isASCII(segment) && id.String() == strings.ToLower(segment)
	case "{machine_or_own}":
		return segment == "-" || v1SegmentAdmitted("{machine}", segment)
	case "{inventory}":
		id, err := extid.ParseInventoryID(segment)
		return err == nil && isASCII(segment) && id.String() == strings.ToLower(segment)
	case "{tag_key}":
		return v1TagKey.MatchString(segment)
	default:
		return part == segment
	}
}

// v1TagKey is the contract's key grammar with its length limit.
var v1TagKey = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

// v1Slug reports whether segment is a slug the contract allows: not the
// shape of an ID, and none of the reserved `file`, `s3`, `gs`, `az` or a
// single letter.
func v1Slug(segment string) bool {
	if !storage.ValidSlug(segment) {
		return false
	}

	switch segment {
	case "file", "s3", "gs", "az":
		return false
	}

	return len(segment) != 1 || segment[0] < 'a' || segment[0] > 'z'
}

// maxQueryPairs is the most &-separated pairs a bridged query may hold, empty
// ones included: net/url's default limit, held here so that no GODEBUG
// setting moves it. ui/proxy-policy.mjs holds the same figure.
const maxQueryPairs = 10_000

// queryAdmitted reports whether a raw query carries the route's required keys
// and only its allowed keys and values, each key once unless it is repeated,
// in at most maxQueryPairs pairs.
func (route *v1Route) queryAdmitted(rawQuery string) bool {
	if strings.Count(rawQuery, "&")+1 > maxQueryPairs {
		return false
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return false
	}

	for key, list := range values {
		if !slices.Contains(route.required, key) && !slices.Contains(route.optional, key) {
			return false
		}
		if len(list) != 1 && !slices.Contains(route.repeated, key) {
			return false
		}
		if route.queryValue != nil && !route.emptyList(key, list) {
			for _, value := range list {
				if !route.queryValue(key, value) {
					return false
				}
			}
		}
	}
	for _, key := range route.required {
		if _, ok := values[key]; !ok {
			return false
		}
	}

	return true
}

// emptyList reports whether list is a repeated key given once with an empty
// value: the empty list, as the contract reads a list parameter, which has no
// value for queryValue to check. An empty value among others is checked.
func (route *v1Route) emptyList(key string, list []string) bool {
	return slices.Contains(route.repeated, key) && len(list) == 1 && list[0] == ""
}

// patternsQueryValueAdmitted admits read_large as the boolean it is.
func patternsQueryValueAdmitted(key, value string) bool {
	return key != "read_large" || value == "true" || value == "false"
}

func usageQueryValueAdmitted(key, value string) bool {
	switch key {
	case "resolution":
		return apiv1.UsageResolutionParam(value).Valid()
	case "sort":
		return apiv1.UsageSort(value).Valid()
	case "include":
		return apiv1.UsagePart(value).Valid()
	case "query":
		// The server reads the query; the bridge checks its length, as
		// UsageQueryParam gives it.
		length := utf8.RuneCountInString(value)
		return length >= 1 && length <= pathquery.MaxLength && utf8.ValidString(value)
	default:
		return true
	}
}

// bodyQueryAdmitted reports whether a body route's query is admitted: its
// keys, as queryAdmitted says, for a route that takes any, and otherwise none
// at all, not even an empty one.
func (route *v1Route) bodyQueryAdmitted(target *url.URL) bool {
	if len(route.required) == 0 && len(route.optional) == 0 {
		return target.RawQuery == "" && !target.ForceQuery
	}

	return route.queryAdmitted(target.RawQuery)
}

// allowedAPI matches an escaped request path against the bridge's exact route
// allowlist, the api/v1 namespace's own list and nothing else, and returns
// what the matched route admits.
func allowedAPI(method, requestPath string) (bridgeRoute, bool) {
	if !strings.HasPrefix(requestPath, "/api/v1/") {
		return bridgeRoute{}, false
	}
	route, ok := matchV1(method, requestPath)
	if ok && route.body != v1Query {
		return bridgeRoute{shape: route.body, v1: route}, true
	}

	return bridgeRoute{shape: v1Query, v1: route}, ok
}

// admitRequestShape reports whether the request's query and body have the
// shape its route admits. A body it checks is read whole and restored for the
// API.
func admitRequestShape(response http.ResponseWriter, request *http.Request, route bridgeRoute) bool {
	hasQuery := request.URL.RawQuery != "" || request.URL.ForceQuery

	switch shape := route.shape; shape {
	case v1Query:
		if route.v1.emptyBody && !shapedBodyAdmitted(response, request, v1NoBody) {
			return false
		}
		return route.v1.queryAdmitted(request.URL.RawQuery)
	case v1Body, v1InventoryCreateBody, v1InventoryCommitBody, v1PathCreateBody, v1RefreshBody, v1StorageCreateBody, v1StorageCheckBody:
		return route.v1.bodyQueryAdmitted(request.URL) && v1MediaTypeAdmitted(request.Header, v1JSONMediaType) && shapedBodyAdmitted(response, request, shape)
	case v1PathPatchBody, v1StoragePatchBody, v1MachinePatchBody, v1NamedMachinePatchBody:
		return route.v1.bodyQueryAdmitted(request.URL) && v1MediaTypeAdmitted(request.Header, v1MergePatchMediaType) && shapedBodyAdmitted(response, request, shape)
	case v1NoBody:
		return !hasQuery && shapedBodyAdmitted(response, request, shape)
	default:
		return false
	}
}

// shapedBodyAdmitted reads the body whole, at most maxShapedBody bytes,
// restores it for the API and reports whether it has the shape.
func shapedBodyAdmitted(response http.ResponseWriter, request *http.Request, shape requestShape) bool {
	body, err := io.ReadAll(http.MaxBytesReader(response, request.Body, maxShapedBody))
	if err != nil {
		return false
	}
	if len(body) == 0 {
		request.Body = http.NoBody
	} else {
		request.Body = io.NopCloser(bytes.NewReader(body))
	}
	request.ContentLength = int64(len(body))

	return bodyAdmitted(body, shape)
}

func bodyAdmitted(body []byte, shape requestShape) bool {
	if shape == v1NoBody {
		return len(body) == 0
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	var object map[string]json.RawMessage
	if err := decoder.Decode(&object); err != nil || object == nil {
		return false
	}
	if err := requireJSONEOF(decoder); err != nil {
		return false
	}
	if checksRepeats(shape) && repeatsMember(body) {
		return false
	}

	switch shape {
	case v1Body:
		return true
	case v1InventoryCreateBody:
		return inventoryCreateAdmitted(object)
	case v1PathPatchBody:
		return membersAmong(object, "description", "tags", "attributes")
	case v1RefreshBody:
		return len(object) == 0 || len(object) == 1 && isJSONStringOf(object["source"], "live", "inventory")
	case v1StorageCreateBody:
		return storageCreateAdmitted(object)
	case v1StorageCheckBody:
		return bucketAdmitted(object, "uri", "options", "anonymous")
	case v1MachinePatchBody:
		return membersAmong(object, "slug", "description", "tags")
	case v1NamedMachinePatchBody:
		return membersAmong(object, "description", "tags") && namedMachinePatchValuesAdmitted(object)
	}
	field := "inventory_id"
	if shape == v1InventoryCommitBody {
		field = "location"
	}
	if shape == v1PathCreateBody {
		field = "path"
	}
	raw, ok := object[field]
	if len(object) != 1 || !ok {
		return false
	}
	var value string

	return bytes.HasPrefix(raw, []byte(`"`)) && json.Unmarshal(raw, &value) == nil
}

func namedMachinePatchValuesAdmitted(object map[string]json.RawMessage) bool {
	if description, ok := object["description"]; ok && !isNullableNonemptyString(description) {
		return false
	}

	if raw, ok := object["tags"]; ok {
		var tags map[string]json.RawMessage
		if err := json.Unmarshal(raw, &tags); err != nil {
			return false
		}
		for _, value := range tags {
			if !isNullableNonemptyString(value) {
				return false
			}
		}
	}

	return true
}

func isNullableNonemptyString(raw json.RawMessage) bool {
	return string(raw) == "null" || isJSONString(raw) && string(raw) != `""`
}

// checksRepeats reports whether a body of shape is refused when it repeats a
// member: each body the browser writes since the path writes.
func checksRepeats(shape requestShape) bool {
	switch shape {
	case v1InventoryCreateBody, v1InventoryCommitBody, v1PathCreateBody, v1PathPatchBody, v1RefreshBody, v1StorageCreateBody, v1StorageCheckBody, v1StoragePatchBody, v1MachinePatchBody, v1NamedMachinePatchBody:
		return true
	default:
		return false
	}
}

// inventoryCreateAdmitted reports whether object starts a live listing ({} or
// {"anonymous": boolean}) or a server-side provider report conversion
// ({"report": {format, location, options?}}), refusing non-server-settable or
// unknown report options at the bridge.
func inventoryCreateAdmitted(object map[string]json.RawMessage) bool {
	if len(object) == 0 {
		return true
	}
	if len(object) != 1 {
		return false
	}
	if raw, ok := object["anonymous"]; ok {
		return isJSONBoolean(raw)
	}
	raw, ok := object["report"]
	return ok && reportCreateAdmitted(raw)
}

func reportCreateAdmitted(raw json.RawMessage) bool {
	report, ok := jsonObject(raw)
	if !ok || !membersAmong(report, "format", "location", "options") {
		return false
	}
	var formatName, location string
	if !isJSONString(report["format"]) || json.Unmarshal(report["format"], &formatName) != nil {
		return false
	}
	if !isJSONString(report["location"]) || json.Unmarshal(report["location"], &location) != nil {
		return false
	}
	format, known := storage.LookupReportFormat(formatName)
	if !known || !format.ServerSupported || !reportLocationAdmitted(format, location) {
		return false
	}
	options, present := report["options"]
	return !present || reportOptionsAdmitted(format, options)
}

func reportLocationAdmitted(format storage.ReportFormat, location string) bool {
	scheme, rest, found := strings.Cut(location, "://")
	if !found || !slices.Contains(format.Location.Schemes, scheme) {
		return false
	}
	authority, _, _ := strings.Cut(rest, "/")
	if authority == "" || strings.Contains(authority, "@") {
		return false
	}
	if strings.ContainsAny(location, "?#") {
		return false
	}
	for _, r := range location {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func reportOptionsAdmitted(format storage.ReportFormat, raw json.RawMessage) bool {
	options, ok := jsonObject(raw)
	if !ok {
		return false
	}
	for name, value := range options {
		option, exists := format.Option(name)
		if !exists || !option.ServerSettable {
			return false
		}
		if option.Type == source.OptionBool {
			if !isJSONBoolean(value) {
				return false
			}
		} else if !isJSONString(value) {
			return false
		}
	}
	return true
}

// filesystemMembers are the members the browser's form sends of a Filesystem
// it adds, each with the JSON value it admits. Setup sends mount_only only as
// true, so a folder left after an unmount is refused rather than registered on
// the filesystem that holds it.
var filesystemMembers = map[string]func(json.RawMessage) bool{
	"path": isJSONString, "write_marker": isJSONBoolean, "mount_only": isJSONTrue,
}

// storageCreateAdmitted reports whether object adds one Filesystem, or one
// Bucket by its URI, with only what the browser's form sends.
func storageCreateAdmitted(object map[string]json.RawMessage) bool {
	if slug, present := object["slug"]; present && !isJSONString(slug) {
		return false
	}
	if raw, present := object["filesystem"]; present {
		filesystem, ok := jsonObject(raw)
		if !ok || !membersAmong(object, "slug", "filesystem") {
			return false
		}
		for member, value := range filesystem {
			if admits, known := filesystemMembers[member]; !known || !admits(value) {
				return false
			}
		}
		return true
	}

	return bucketAdmitted(object, "slug", "uri", "options", "anonymous")
}

// bucketAdmitted reports whether object describes one Bucket by its URI with
// members alone. What names a credential, an endpoint, a cloud account, a
// reader or a pricing setting stays with the CLI.
func bucketAdmitted(object map[string]json.RawMessage, members ...string) bool {
	var uri string
	if !isJSONString(object["uri"]) || json.Unmarshal(object["uri"], &uri) != nil || !membersAmong(object, members...) {
		return false
	}
	// An alias URI expands to an endpoint_url on the server, so the browser
	// bridge refuses it just as it refuses options.endpoint_url.
	if scheme, _, found := strings.Cut(uri, "://"); found {
		if _, alias, ok := storage.ProtocolOrAlias(strings.ToLower(scheme)); ok && alias != nil {
			return false
		}
	}
	if anonymous, present := object["anonymous"]; present && !isJSONBoolean(anonymous) {
		return false
	}
	raw, present := object["options"]
	return !present || optionsAdmitted(uri, raw)
}

// optionsAdmitted reports whether raw is an object of options the protocol of
// uri describes, each a string or a boolean, and none that names an endpoint
// or a credential. An option it does not know is refused, since nothing tells
// what it names.
func optionsAdmitted(uri string, raw json.RawMessage) bool {
	options, ok := jsonObject(raw)
	if !ok {
		return false
	}
	var protocol storage.BucketProtocol
	if scheme, _, found := strings.Cut(uri, "://"); found {
		protocol, _ = storage.ProtocolOfScheme(scheme)
	}
	for name, value := range options {
		option, known := protocol.Option(name)
		if !known || option.Class != source.ClassPlain || !isJSONString(value) && !isJSONBoolean(value) {
			return false
		}
	}
	return true
}

// jsonObject is raw's members when it is a JSON object that repeats none.
func jsonObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil || repeatsMember(raw) {
		return nil, false
	}
	return object, true
}

// repeatsMember reports whether the JSON object body names one top-level
// member twice, which decoding it into a map would hide. A body that is not
// one JSON object counts as repeating.
func repeatsMember(body []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if _, err := decoder.Token(); err != nil {
		return true
	}

	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return true
		}
		name, _ := token.(string)
		if seen[name] {
			return true
		}
		seen[name] = true

		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return true
		}
	}

	return false
}

// isJSONBoolean reports whether raw is the JSON literal true or false.
func isJSONBoolean(raw json.RawMessage) bool {
	return string(raw) == "true" || string(raw) == "false"
}

// isJSONTrue reports whether raw is the JSON literal true.
func isJSONTrue(raw json.RawMessage) bool {
	return string(raw) == "true"
}

// isJSONString reports whether raw, one JSON value, is a string.
func isJSONString(raw json.RawMessage) bool {
	return bytes.HasPrefix(raw, []byte(`"`))
}

// membersAmong reports whether every member of object is named in names,
// spelled exactly.
func membersAmong(object map[string]json.RawMessage, names ...string) bool {
	for name := range object {
		if !slices.Contains(names, name) {
			return false
		}
	}

	return true
}

// isJSONStringOf reports whether raw is a JSON string whose value is one of
// values.
func isJSONStringOf(raw json.RawMessage, values ...string) bool {
	var value string
	if !bytes.HasPrefix(raw, []byte(`"`)) || json.Unmarshal(raw, &value) != nil {
		return false
	}

	return slices.Contains(values, value)
}

func (handler *handler) serveAsset(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		response.Header().Set("Allow", "GET, HEAD")
		http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if spaRoute(request.URL.EscapedPath()) {
		handler.serveIndex(response, request, http.StatusOK)
		return
	}

	name := strings.TrimPrefix(request.URL.Path, "/")
	if name == "" || !fs.ValidPath(name) || path.Clean(name) != name {
		http.NotFound(response, request)
		return
	}
	// A file is named as it is spelled: an escaped form of its address, as
	// of any route's, is not the file.
	if request.URL.EscapedPath() != request.URL.Path {
		if path.Ext(name) == "" {
			handler.serveIndex(response, request, http.StatusNotFound)
			return
		}
		http.NotFound(response, request)
		return
	}
	if name == "index.html" {
		handler.serveIndex(response, request, http.StatusOK)
		return
	}

	data, err := fs.ReadFile(handler.assets, name)
	if err != nil {
		if path.Ext(name) == "" {
			handler.serveIndex(response, request, http.StatusNotFound)
			return
		}
		http.NotFound(response, request)
		return
	}

	contentType := mime.TypeByExtension(path.Ext(name))
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	response.Header().Set("Content-Type", contentType)
	response.Header().Set("Cache-Control", assetCacheControl(name))
	response.WriteHeader(http.StatusOK)
	if request.Method == http.MethodGet {
		_, _ = response.Write(data)
	}
}

// assetCacheControl keeps for good only a file under assets/, whose name
// the Vite build derives from its content; any other file, such as
// favicon.svg, keeps its name across builds and is revalidated.
func assetCacheControl(name string) string {
	if strings.HasPrefix(name, "assets/") {
		return "public, max-age=31536000, immutable"
	}

	return "no-cache"
}

func (handler *handler) serveIndex(response http.ResponseWriter, request *http.Request, status int) {
	data, err := fs.ReadFile(handler.assets, "index.html")
	if err != nil {
		http.NotFound(response, request)
		return
	}
	nonce, err := newCSPNonce()
	if err != nil {
		http.Error(response, "internal server error", http.StatusInternalServerError)
		return
	}
	rendered, err := injectCSPNonce(data, nonce)
	if err != nil {
		http.Error(response, "internal server error", http.StatusInternalServerError)
		return
	}
	rendered, err = injectBasePath(rendered, handler.basePath)
	if err != nil {
		http.Error(response, "internal server error", http.StatusInternalServerError)
		return
	}
	if handler.site != nil {
		// Last, so that no text of the site file is read as a placeholder.
		rendered, err = injectPage(rendered, handler.site.Page)
		if err != nil {
			http.Error(response, "internal server error", http.StatusInternalServerError)
			return
		}
	}

	setSecurityHeaders(response.Header(), nonce)
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	response.Header().Set("Cache-Control", "no-cache")
	response.WriteHeader(status)
	if request.Method == http.MethodGet {
		_, _ = response.Write(rendered)
	}
}

func newCSPNonce() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(random), nil
}

func injectCSPNonce(document []byte, nonce string) ([]byte, error) {
	placeholder := []byte(cspNoncePlaceholder)
	if bytes.Count(document, placeholder) != 1 {
		return nil, errors.New("HTML document must contain exactly one CSP nonce placeholder")
	}

	return bytes.Replace(document, placeholder, []byte(nonce), 1), nil
}

// injectBasePath gives the document the base path: in the meta element the
// page reads it from, and at the start of each address of the document's own
// files. basePath needs no escaping (cleanBasePath).
func injectBasePath(document []byte, basePath string) ([]byte, error) {
	placeholder := []byte(basePathPlaceholder)
	if bytes.Count(document, placeholder) != 1 {
		return nil, errors.New("HTML document must contain exactly one base path placeholder")
	}
	document = bytes.Replace(document, placeholder, []byte(basePath), 1)

	return bytes.ReplaceAll(document, []byte(relativeReference), []byte(`="`+basePath+"/")), nil
}

// pageElements are the elements of the built document (ui/index.html) that
// say what the page is, each opened as the document spells it and closed at
// the end of its text. injectPage rewrites that text.
var pageElements = []struct {
	open, close string
	description bool
}{
	{open: "<title>", close: "</title>"},
	{open: `<meta property="og:title" content="`, close: `"`},
	{open: `<meta name="description" content="`, close: `"`, description: true},
	{open: `<meta property="og:description" content="`, close: `"`, description: true},
}

// injectPage writes the site file's page title into the document's title
// and og:title, and its description into its description and
// og:description, escaped as text. Without a page, or for a text the page
// does not give, the document keeps its own. An element the document lacks,
// as the stand-in for an unbuilt bundle lacks og:title, is left out; one it
// has twice is an error.
func injectPage(document []byte, page *SitePage) ([]byte, error) {
	if page == nil {
		return document, nil
	}

	for _, element := range pageElements {
		text := page.Title
		if element.description {
			text = page.Description
		}
		open := []byte(element.open)
		if text == nil || !bytes.Contains(document, open) {
			continue
		}
		if bytes.Count(document, open) != 1 {
			return nil, fmt.Errorf("HTML document has more than one %s", element.open)
		}

		start := bytes.Index(document, open) + len(open)
		length := bytes.Index(document[start:], []byte(element.close))
		if length < 0 {
			return nil, fmt.Errorf("HTML document does not close %s", element.open)
		}
		document = slices.Concat(document[:start], []byte(html.EscapeString(*text)), document[start+length:])
	}

	return document, nil
}

// The first segments of the app's own addresses, each named here only.
const (
	// storageNamespace holds the pages of storage and of machines.
	storageNamespace = "s"
	// inventoriesPage is the page of every inventory, and holds one page of
	// inventories for each storage.
	inventoriesPage = "inventories"
)

// appSegments are the first segments of the app's own addresses: the storage
// namespace, then each page below home. spaRoute admits pages by it, and
// cleanBasePath refuses a base path that starts with one of them.
var appSegments = []string{storageNamespace, "setup", "settings", "add-storage", inventoriesPage}

// spaRoute admits the app's own pages: home, the setup, settings and Add
// storage pages, the page of every inventory, one storage's inventories page
// (one storage slug or ID, nothing deeper), and the storage namespace, which
// holds machines' pages too.
func spaRoute(escapedPath string) bool {
	if escapedPath == "/" {
		return true
	}

	first, deeper, nested := strings.Cut(strings.TrimPrefix(escapedPath, "/"), "/")
	if !strings.HasPrefix(escapedPath, "/") || !slices.Contains(appSegments, first) {
		return false
	}

	switch first {
	case storageNamespace:
		return nested
	case inventoriesPage:
		return !nested || v1SegmentAdmitted("{storage}", deeper)
	default:
		return !nested
	}
}

func (handler *handler) writeError(response http.ResponseWriter, status int, code, message string) {
	handler.writeJSON(response, status, map[string]any{
		"error": map[string]any{
			"code":       code,
			"message":    message,
			"details":    map[string]any{},
			"request_id": nil,
		},
	})
}

func (handler *handler) writeJSON(response http.ResponseWriter, status int, body any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(body)
}

func setSecurityHeaders(header http.Header, nonce string) {
	policy := baseContentSecurityPolicy
	if nonce != "" {
		policy = strings.Replace(policy, "style-src 'self'", "style-src 'self' 'nonce-"+nonce+"'", 1)
	}

	header.Set("Content-Security-Policy", policy)
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
}

func equalToken(left, right string) bool {
	leftDigest := sha256.Sum256([]byte(left))
	rightDigest := sha256.Sum256([]byte(right))

	return subtle.ConstantTimeCompare(leftDigest[:], rightDigest[:]) == 1
}

func requireJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); errors.Is(err, io.EOF) {
		return nil
	} else if err != nil {
		return err
	}

	return errors.New("multiple JSON values")
}
