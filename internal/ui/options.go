// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/varveio/varve/internal/loopback"
)

// Options configures the listener, browser launch, and session authentication.
type Options struct {
	// ListenAddress is HOST:PORT. A loopback address or localhost is always
	// accepted. Any other address must be an IP literal and is accepted only
	// for a read-only server with at least one allowed host.
	ListenAddress string
	// AllowedHosts adds browser-facing names in HOST[:PORT] form.
	AllowedHosts []string
	NoOpen       bool
	NoAuth       bool
	// ReadOnly serves the local record read-only (server.Backend.ReadOnly).
	ReadOnly bool
	// BasePath is the path the server answers under, for a proxy in front
	// that passes the path through: empty for the root, or /PREFIX. A value
	// is given as the flag takes it; one trailing slash is dropped.
	BasePath string
	// ClientsRead says that the API handler refuses to list a Bucket whose
	// reader is the client. The page then offers no listing of one.
	ClientsRead bool
	// Site is the content of the site file (LoadSite), or nil without one.
	// Its read_only block is accepted only with ReadOnly, so a server meant
	// to be read-only is never started writable by leaving a flag out.
	Site *Site
}

// Validate checks options without opening a listener or accessing storage.
func (options Options) Validate() error {
	_, _, err := options.validate()
	return err
}

// validate checks options and returns the allowed hosts and the base path as
// the server holds them (cleanBasePath).
func (options Options) validate() (loopback.HostMatcher, string, error) {
	host, port, err := net.SplitHostPort(options.listenAddress())
	if err != nil {
		return nil, "", fmt.Errorf("UI listen address must be host:port: %w", err)
	}
	if err := validateListenPort(port); err != nil {
		return nil, "", fmt.Errorf("invalid UI listen port: %w", err)
	}
	if !loopbackHost(host) {
		if err := options.validatePublicListen(host); err != nil {
			return nil, "", err
		}
	}
	basePath, err := cleanBasePath(options.BasePath)
	if err != nil {
		return nil, "", err
	}
	if options.Site != nil && options.Site.ReadOnly != nil && !options.ReadOnly {
		return nil, "", errors.New("the site file has a read_only member, which describes a read-only server: add --read-only, or remove the member")
	}

	hosts, err := loopback.ParseAllowedHosts(options.AllowedHosts)
	if err != nil {
		return nil, "", err
	}
	for _, host := range options.AllowedHosts {
		parsed, err := url.Parse("http://" + host)
		if err != nil {
			return nil, "", fmt.Errorf("invalid UI allowed host %q: %w", host, err)
		}
		if wildcardHost(parsed.Hostname()) {
			return nil, "", fmt.Errorf("UI allowed host must name a browser-reachable host")
		}
		if address, err := netip.ParseAddr(parsed.Hostname()); err == nil && address.Is4In6() {
			return nil, "", fmt.Errorf("UI allowed host must use an IPv4 address instead of IPv4-mapped IPv6")
		}
	}

	return hosts, basePath, nil
}

// validatePublicListen admits a --listen host that is not loopback: an IP
// literal without a zone, a wildcard included, and only for a read-only
// server that names at least one allowed host. The refusal wraps
// loopback.ErrNotThisMachine and names each missing flag.
func (options Options) validatePublicListen(host string) error {
	address, err := netip.ParseAddr(host)
	if err != nil || address.Zone() != "" {
		return fmt.Errorf("%w (got %q)", loopback.ErrNotThisMachine, host)
	}

	var missing []string
	if !options.ReadOnly {
		missing = append(missing, "--read-only")
	}
	if len(options.AllowedHosts) == 0 {
		missing = append(missing, "--allowed-host")
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w (got %q). varve ui serves another address only with --read-only and at least one --allowed-host: add %s", loopback.ErrNotThisMachine, host, strings.Join(missing, " and "))
	}

	return nil
}

// cleanBasePath validates a --base-path value and returns it as the server
// holds it: empty for the root, or /PREFIX without a trailing slash. Each
// segment has only unreserved URL characters, so the value needs no escaping
// in a URL or in HTML and holds no query, fragment or dot segment. Its first
// segment is not one of the app's own (appSegments): the browser's router
// strips the base path from an address the app gives it, without regard to
// case, so a base path that starts like a page would send that page's links
// elsewhere.
func cleanBasePath(value string) (string, error) {
	if value == "" || value == "/" {
		return "", nil
	}

	invalid := fmt.Errorf("UI base path %q must be /PREFIX: segments of letters, digits, '.', '_', '~' and '-', none of them . or ..", value)
	if !strings.HasPrefix(value, "/") {
		return "", invalid
	}
	cleaned := strings.TrimSuffix(value, "/")
	segments := strings.Split(cleaned[1:], "/")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return "", invalid
		}
		for _, character := range segment {
			isLetter := character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
			isDigit := character >= '0' && character <= '9'
			if !isLetter && !isDigit && !strings.ContainsRune("._~-", character) {
				return "", invalid
			}
		}
	}
	if slices.Contains(appSegments, strings.ToLower(segments[0])) {
		return "", fmt.Errorf("UI base path %q must not start with /%s, which names a page of the UI", value, segments[0])
	}

	return cleaned, nil
}

// Resolve validates options and resolves the --listen host once, so the
// listener binds a numeric address and never a name. An IP literal stays as
// given; localhost becomes the first address it resolves to, and every
// address it resolves to must be loopback. A refused address wraps
// loopback.ErrNotThisMachine.
func (options Options) Resolve(ctx context.Context) (Options, error) {
	if _, _, err := options.validate(); err != nil {
		return Options{}, err
	}

	return options.resolveListen(ctx, net.DefaultResolver.LookupNetIP)
}

// resolveListen replaces an explicit, validated listen host with the numeric
// loopback address loopback.Resolve returns for it. The default address is
// already numeric, and so is an address that is not loopback
// (validatePublicListen).
func (options Options) resolveListen(ctx context.Context, lookup loopback.LookupFunc) (Options, error) {
	if options.ListenAddress == "" {
		return options, nil
	}
	host, port, err := net.SplitHostPort(options.ListenAddress)
	if err != nil {
		return Options{}, fmt.Errorf("UI listen address must be host:port: %w", err)
	}
	if !loopbackHost(host) {
		return options, nil
	}

	addresses, err := loopback.Resolve(ctx, host, lookup)
	if err != nil {
		return Options{}, err
	}
	options.ListenAddress = net.JoinHostPort(addresses[0].String(), port)

	return options, nil
}

// DefaultListenAddress is the loopback address the UI tries first. A stable
// port keeps the browser origin, and the per-browser preferences stored under
// it, the same across launches.
const DefaultListenAddress = "127.0.0.1:7400"

// fallbackListenAddress lets the OS choose a free loopback port when the
// default port cannot be bound, for example by a second running UI.
const fallbackListenAddress = "127.0.0.1:0"

func (options Options) listenAddress() string {
	if options.ListenAddress == "" {
		return DefaultListenAddress
	}

	return options.ListenAddress
}

func (options Options) browserAuthority(listener net.Addr) string {
	host, port, _ := net.SplitHostPort(listener.String())
	if len(options.AllowedHosts) > 0 {
		first := options.AllowedHosts[0]
		if name, explicitPort, err := net.SplitHostPort(first); err == nil {
			host, port = name, explicitPort
		} else {
			host = strings.TrimSuffix(strings.TrimPrefix(first, "["), "]")
		}
	}
	host = strings.ToLower(host)
	if address, err := netip.ParseAddr(host); err == nil {
		host = address.String()
	}
	if port != "" {
		number, _ := strconv.Atoi(port)
		port = strconv.Itoa(number)
	}

	// Browsers normalize host spelling and omit the default HTTP port in Host
	// and Origin headers.
	if port != "" && port != "80" {
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}

	return host
}

func wildcardHost(host string) bool {
	if host == "" {
		return true
	}
	address, err := netip.ParseAddr(host)

	return err == nil && address.IsUnspecified()
}

// loopbackHost reports whether host, the HOST of --listen, is a loopback
// address of this machine: a loopback IP literal without a zone, or
// localhost.
func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address, err := netip.ParseAddr(host)

	return err == nil && address.Zone() == "" && address.Unmap().IsLoopback()
}

func validateListenPort(port string) error {
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return fmt.Errorf("port must be a number between 0 and 65535")
	}

	return nil
}
