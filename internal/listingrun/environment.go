// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"os"
	"runtime"
	"slices"
	"strings"
)

// anonymousListingVariables are the variables AllowedEnvironment always
// keeps: what a child needs to list a public Bucket anonymously the way
// its host reaches the network, and none of them a credential of a
// provider. PATH; the temporary folder (TMPDIR, and TEMP and TMP on
// Windows); SYSTEMROOT, without which a Windows process cannot resolve a
// host; the TLS trust the host chose (SSL_CERT_FILE, SSL_CERT_DIR,
// AWS_CA_BUNDLE); and its HTTP proxies (HTTPS_PROXY, HTTP_PROXY, NO_PROXY,
// in either case), which reach the provider as the host's own requests do.
// A proxy's URL can hold the proxy's own credentials, which the child then
// has. HOME is not among them: a provider's SDK reads credential files
// from it.
var anonymousListingVariables = []string{
	"PATH",
	"TMPDIR", "TEMP", "TMP",
	"SYSTEMROOT",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "AWS_CA_BUNDLE",
	"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy",
}

// AllowedEnvironment is an Options.Environment that gives the child only
// the variables of this process's environment that names lists, besides
// those an anonymous listing needs (PATH, the temporary folder, SYSTEMROOT,
// the TLS trust and the HTTP proxies; HOME and every provider credential
// are left out), read when each child starts. A host whose environment
// holds its own secrets, such as a database's address or a key, passes it
// so that no child has them. A child given no provider credential lists a
// Bucket anonymously only; names a host adds, such as
// STORAGE_EMULATOR_HOST under test, are its to vouch for. So are the
// proxies it keeps: a proxy's URL can hold the proxy's user and password,
// which every child then has, and a host that must keep them from its
// children leaves them out of its own environment or gives the children
// another Options.Environment. On Windows a name matches whatever its
// case.
func AllowedEnvironment(names ...string) func() []string {
	allowed := slices.Concat(anonymousListingVariables, names)
	return func() []string {
		var kept []string
		for _, variable := range os.Environ() {
			name, _, _ := strings.Cut(variable, "=")
			if slices.ContainsFunc(allowed, func(allowed string) bool { return sameVariable(name, allowed) }) {
				kept = append(kept, variable)
			}
		}
		return kept
	}
}

// lookupVariable is the value of the variable name in environment, the
// last one when it is there more than once, as a child started in
// environment reads it, or "" when it is not there.
func lookupVariable(environment []string, name string) string {
	value := ""
	for _, variable := range environment {
		if found, rest, ok := strings.Cut(variable, "="); ok && sameVariable(found, name) {
			value = rest
		}
	}
	return value
}

// sameVariable reports whether two variable names name one variable:
// whatever their case on Windows, spelled the same elsewhere.
func sameVariable(one, two string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(one, two)
	}
	return one == two
}
