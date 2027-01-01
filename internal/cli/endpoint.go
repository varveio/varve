// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/loopback"
	"github.com/varveio/varve/internal/storage"
)

// connectEndpoint opens a client for the server at --endpoint or
// VARVE_ENDPOINT (cli.yaml, `environment`): unix:///path, on Windows
// npipe:///NAME, http://HOST:PORT or https://HOST[:PORT], the client adding
// /api/v1. A plain http:// endpoint must name a loopback address or an
// allowed host, or it is a mistake of the command line, found before
// anything is sent. localhost is a loopback address when every address it
// resolves to is one (loopback.Resolve); it is resolved once and only those
// addresses are dialed. ctx bounds the lookup.
func (a *app) connectEndpoint(ctx context.Context, command *cobra.Command) (*apiv1.ClientWithResponses, func() error, error) {
	endpoint := a.endpointValue(command)
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.User != nil || strings.ContainsAny(endpoint, "?#") {
		return nil, nil, invalidEndpoint(endpoint)
	}

	unreachable := func(cause error) error {
		return apierr.Wrap(apierr.CodeUnavailable, fmt.Sprintf("the server at %s cannot be reached", redactedEndpoint(endpoint)), nil, cause)
	}

	switch parsed.Scheme {
	case "unix":
		if a.windows || parsed.Host != "" || parsed.Path == "" {
			return nil, nil, invalidEndpoint(endpoint)
		}
		socket := parsed.Path
		return a.localClient(func(ctx context.Context) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", socket)
		}, unreachable)
	case "npipe":
		dial := pipeDialer(endpoint)
		if dial == nil {
			return nil, nil, invalidEndpoint(endpoint)
		}
		return a.localClient(dial, unreachable)
	case "http", "https":
		if parsed.Hostname() == "" || parsed.Opaque != "" || strings.Contains(endpoint, "@") {
			return nil, nil, invalidEndpoint(endpoint)
		}
	default:
		return nil, nil, invalidEndpoint(endpoint)
	}

	// A plain http:// endpoint verified to be a loopback address is pinned
	// to it, allowed or not; an allowed host that is not one is dialed by
	// name and gets no inherited token.
	var pinned []netip.Addr
	if parsed.Scheme == "http" {
		pinned, err = loopback.Resolve(ctx, parsed.Hostname(), a.lookupLocalhost)
		switch {
		case err == nil:
		case slices.Contains(a.allowedHTTPHosts(command), parsed.Hostname()):
			pinned = nil
		case errors.Is(err, loopback.ErrNotThisMachine):
			return nil, nil, mistakef("%s is plain http to another machine; --allow-http-host HOST allows it", redactedEndpoint(endpoint))
		default:
			return nil, nil, unreachable(err)
		}
	}

	token, err := a.token(command, pinned != nil)
	if err != nil {
		return nil, nil, err
	}
	a.sentToken = token != ""
	a.loopback = pinned != nil

	direct := &http.Transport{}
	base := a.transport
	if base == nil {
		if standard, ok := http.DefaultTransport.(*http.Transport); ok {
			base = standard
		}
	}
	if base != nil {
		direct = base.Clone()
	}
	// Environment proxies must never receive requests to the server.
	direct.Proxy = nil
	if pinned != nil {
		direct.DialContext = dialPinned(direct.DialContext, pinned)
	}

	baseURL := strings.TrimSuffix(endpoint, "/") + "/api/v1"
	client, err := apiclient.RemoteWithBearer(baseURL, noRedirects(identified{failing{direct, unreachable}, a.userAgent}), token)

	return client, func() error {
		direct.CloseIdleConnections()
		return nil
	}, err
}

// localClient is a client of the server on this machine that dial reaches.
// It sends no token, and a failed dial is unreachable's error.
func (a *app) localClient(dial func(context.Context) (net.Conn, error), unreachable func(error) error) (*apiv1.ClientWithResponses, func() error, error) {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dial(ctx)
		},
		// As http.DefaultTransport, for a request that asks first (wholeBody).
		ExpectContinueTimeout: time.Second,
	}
	client, err := apiclient.Remote("http://varve.local/api/v1", noRedirects(identified{failing{transport, unreachable}, a.userAgent}))

	return client, noRelease, err
}

func invalidEndpoint(endpoint string) error {
	return &usageError{
		sentence: fmt.Sprintf("--endpoint needs URL, got %q", redactedEndpoint(endpoint)),
		steps:    []step{{"URL", "http://HOST:PORT, https://HOST or https://HOST:PORT, unix:///PATH, or on Windows npipe:///NAME"}},
	}
}

// redactedEndpoint is an endpoint as a message prints it. It treats misplaced URL
// delimiters as part of a possible password while preserving ordinary socket paths
// containing an @.
func redactedEndpoint(endpoint string) string {
	const redacted = "[redacted]"
	at := strings.LastIndexByte(endpoint, '@')
	suffix := ""
	if cut := strings.IndexAny(endpoint, "?#"); cut >= 0 {
		if cut < at {
			return redacted
		}
		endpoint, suffix = endpoint[:cut], redacted
	}
	if at < 0 {
		return redactedHost(endpoint) + suffix
	}

	for _, prefix := range []string{"//", "http://", "https://", "unix://"} {
		if len(endpoint) >= len(prefix) && strings.EqualFold(endpoint[:len(prefix)], prefix) {
			beforeAt := endpoint[len(prefix):at]
			if prefix == "unix://" && strings.Contains(beforeAt, "/") && !strings.ContainsAny(beforeAt, ":@") {
				return endpoint + suffix
			}
			return endpoint[:len(prefix)] + redacted + endpoint[at:] + suffix
		}
	}
	return redacted
}

// redactedHost is redactedEndpoint for an endpoint without an @, a query or a
// fragment. What has no scheme is masked whole, unless it is HOST:PORT, with a path
// or without, a host's name or the path of a socket. What
// follows a scheme is masked where it is no URL, or may hold a credential before
// the first / of its host (storage.HidesCredential), and for http and https where
// it has no host.
func redactedHost(endpoint string) string {
	const redacted = "[redacted]"
	address, _, _ := strings.Cut(endpoint, "/")
	if host, port, err := net.SplitHostPort(address); err == nil {
		_, notPort := strconv.ParseUint(port, 10, 16)
		_, notIP := netip.ParseAddr(host)
		if notPort == nil && (notIP == nil || address[0] != '[') {
			return endpoint
		}
	}
	if strings.HasPrefix(endpoint, "/") && !strings.HasPrefix(endpoint, "//") {
		return endpoint
	}
	if hostName.MatchString(strings.TrimSuffix(endpoint, "/")) {
		return endpoint
	}
	scheme, rest, found := strings.Cut(endpoint, ":")
	host := strings.TrimLeft(rest, "/")
	slashes := rest[:len(rest)-len(host)]
	local := strings.EqualFold(scheme, "unix") || strings.EqualFold(scheme, "npipe")
	web := strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")
	if !found || slashes != "//" && !local && !web {
		return redacted
	}

	_, err := url.Parse(endpoint)
	name, _, _ := strings.Cut(host, "/")
	path := local && slashes != "" && slashes != "//"
	switch {
	case err != nil,
		web && slashes != "//" && host != "",
		!path && storage.HidesCredential(scheme, strings.TrimSuffix(name, ":")):
		return scheme + ":" + slashes + redacted
	default:
		return redactStoreToken(endpoint)
	}
}

// hostName is a host's name in lower case. The token that serve makes is none: it is
// 64 characters, and a label has at most 63.
var hostName = regexp.MustCompile(`^[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})*$`)

// noRedirects is an HTTP client over transport that follows no redirect:
// the answer is the redirect itself, so neither the token nor the request
// reaches a host the endpoint did not name, and an unallowed plain-HTTP
// host is never dialed.
func noRedirects(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func noRelease() error {
	return nil
}

// allowedHTTPHosts is --allow-http-host, which replaces
// VARVE_ALLOW_HTTP_HOSTS, a list separated by commas.
func (a *app) allowedHTTPHosts(command *cobra.Command) []string {
	if command.Flags().Changed("allow-http-host") {
		return a.flags.allowHTTPHosts
	}

	var hosts []string
	for _, host := range strings.Split(a.env("VARVE_ALLOW_HTTP_HOSTS"), ",") {
		if host = strings.TrimSpace(host); host != "" {
			hosts = append(hosts, host)
		}
	}

	return hosts
}

// dialPinned dials the endpoint's port on the loopback addresses its host
// was verified to name, in order, and never the name itself: a resolver
// asked again at dial time could answer with another machine.
func dialPinned(dial func(context.Context, string, string) (net.Conn, error), addresses []netip.Addr) func(context.Context, string, string) (net.Conn, error) {
	if dial == nil {
		var dialer net.Dialer
		dial = dialer.DialContext
	}

	return func(ctx context.Context, network, address string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}

		var dialErr error
		for _, pinned := range addresses {
			conn, err := dial(ctx, network, net.JoinHostPort(pinned.String(), port))
			if err == nil {
				return conn, nil
			}
			dialErr = errors.Join(dialErr, err)
		}

		return nil, dialErr
	}
}

// token returns the credential for the selected HTTP endpoint. A token file
// passed on the command line is scoped to that invocation. Inherited settings
// follow VARVE_ENDPOINT. Without that pairing, only a plain HTTP endpoint
// verified to be a loopback address of this machine uses them, preserving
// the local server workflow: another machine, an allowed host included,
// gets none.
func (a *app) token(command *cobra.Command, loopbackEndpoint bool) (string, error) {
	file, named := a.flags.tokenFile, "--token-file"
	if !command.Flags().Changed("token-file") {
		configured := a.env("VARVE_ENDPOINT")
		if configured != "" {
			if command.Flags().Changed("endpoint") && strings.TrimSuffix(a.flags.endpoint, "/") != strings.TrimSuffix(configured, "/") {
				return "", nil
			}
		} else if !loopbackEndpoint {
			return "", nil
		}
		file, named = a.env("VARVE_TOKEN_FILE"), "VARVE_TOKEN_FILE"
		if file == "" {
			return strings.TrimSpace(a.env("VARVE_TOKEN")), nil
		}
	}

	token, err := loopback.ReadBearerTokenFile(file)
	if err != nil {
		return "", newFailure(apierr.CodeUnauthorized, nil, "the file of "+named+" cannot be read: "+tokenFileReason(file, err))
	}
	a.readTokenFile = true

	return token, nil
}

// tokenFileReason says why the token's file could not be read, and not its name,
// which may be the token itself.
func tokenFileReason(file string, err error) string {
	info, statErr := os.Lstat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "no such file"
	case statErr == nil && info.IsDir():
		return "it is a directory"
	case statErr == nil && info.Mode()&fs.ModeSymlink != 0:
		return "it is a symbolic link"
	case statErr == nil && !info.Mode().IsRegular():
		return "it is not a regular file"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case statErr != nil:
		return "it is not the name of a file"
	default:
		return "it does not hold a token"
	}
}

// failing turns a connection that fails into UNAVAILABLE.
type failing struct {
	next http.RoundTripper
	wrap func(error) error
}

func (f failing) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := f.next.RoundTrip(request)
	if err != nil && request.Context().Err() == nil {
		return nil, f.wrap(err)
	}

	return response, err
}

// identified sends each request, a retried one included, with userAgent
// as its one User-Agent. It sets it on a copy and leaves the caller's
// request as it was.
type identified struct {
	next      http.RoundTripper
	userAgent string
}

func (i identified) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	if request.Header == nil {
		request.Header = make(http.Header)
	}
	request.Header.Set("User-Agent", i.userAgent)

	return i.next.RoundTrip(request)
}

// userAgent is the User-Agent the command line sends an endpoint
// (files-and-the-environment.md): varve/ and version without a leading v.
// A version that is then empty or not an HTTP token is the development
// version, so the header always has that form.
func userAgent(version string) string {
	version = strings.TrimPrefix(version, "v")
	if version == "" || strings.ContainsFunc(version, notTokenChar) {
		version = developmentVersion
	}

	return programName + "/" + version
}

// notTokenChar is whether r cannot be in an HTTP token (RFC 9110,
// section 5.6.2).
func notTokenChar(r rune) bool {
	switch {
	case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		return false
	}

	return !strings.ContainsRune("!#$%&'*+-.^_`|~", r)
}

// traceRequests writes a --verbose line for each request the client makes.
func (a *app) traceRequests(client *apiv1.ClientWithResponses, stderr io.Writer) {
	inner, ok := client.ClientInterface.(*apiv1.Client)
	if !ok {
		return
	}
	base, err := url.Parse(inner.Server)
	if err != nil {
		return
	}

	// Resolve the directory the same way the generated client resolves
	// operation paths, so dot segments in the endpoint are normalized.
	directory := base.ResolveReference(&url.URL{Path: "./"}).EscapedPath()
	inner.RequestEditors = append(inner.RequestEditors, func(_ context.Context, request *http.Request) error {
		writeTrace(stderr, request.Method+" "+a.requestShown(request.URL, directory))
		return nil
	})
}
