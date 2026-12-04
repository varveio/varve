// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

import (
	"net/http"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/server"
)

// guard is the transport edge in front of the API handler. It checks every
// request on its own, in a fixed order: request target and Host, then Origin,
// then the bearer token. Forwarded headers are never consulted.
type guard struct {
	next        http.Handler
	secret      token
	authorities HostMatcher
}

func newGuard(next http.Handler, secret token, authorities HostMatcher) *guard {
	return &guard{next: next, secret: secret, authorities: authorities}
}

func (guard *guard) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodConnect || !strings.HasPrefix(request.RequestURI, "/") {
		writeError(response, apierr.CodeForbidden, "request target is not permitted")
		return
	}
	if !guard.authorities.Allows(request.Host) {
		writeError(response, apierr.CodeForbidden, "request Host is not permitted")
		return
	}
	if _, present := request.Header["Origin"]; present {
		writeError(response, apierr.CodeForbidden, "request Origin is not permitted")
		return
	}
	if !guard.authorized(request.Header.Values("Authorization")) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, apierr.CodeUnauthorized, "a valid token is required")
		return
	}

	request.Header.Del("Authorization")
	guard.next.ServeHTTP(response, request)
}

// HostMatcher holds the exact names and ports a listener answers for.
type HostMatcher []authority

// Allows reports whether host names one of the listener's authorities.
// A request Host without a port means port 80.
func (hosts HostMatcher) Allows(host string) bool {
	requested, ok := splitAuthority(host, 80)
	if !ok {
		return false
	}
	for _, allowed := range hosts {
		if requested == allowed {
			return true
		}
	}

	return false
}

func (guard *guard) authorized(values []string) bool {
	if len(values) != 1 {
		return false
	}
	scheme, credential, found := strings.Cut(values[0], " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return false
	}

	return guard.secret.matches(credential)
}

func writeError(response http.ResponseWriter, code apierr.Code, message string) {
	header := response.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	server.WriteListenerRefusal(response, apierr.New(code, message, nil))
}
