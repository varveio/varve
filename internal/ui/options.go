// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/varveio/varve/internal/loopback"
)

// Options configures the listener, browser launch, and session authentication.
type Options struct {
	ListenAddress string
	// AllowedHosts adds browser-facing names in HOST[:PORT] form.
	AllowedHosts []string
	NoOpen       bool
	NoAuth       bool
	// ReadOnly serves the local record read-only (server.Backend.ReadOnly).
	ReadOnly bool
}

// Validate checks options without opening a listener or accessing storage.
func (options Options) Validate() error {
	_, err := options.validate()
	return err
}

func (options Options) validate() (loopback.HostMatcher, error) {
	host, port, err := net.SplitHostPort(options.listenAddress())
	if err != nil {
		return nil, fmt.Errorf("UI listen address must be host:port: %w", err)
	}
	if err := validateListenPort(port); err != nil {
		return nil, fmt.Errorf("invalid UI listen port: %w", err)
	}
	if !loopbackHost(host) {
		return nil, fmt.Errorf("%w (got %q)", loopback.ErrNotThisMachine, host)
	}

	hosts, err := loopback.ParseAllowedHosts(options.AllowedHosts)
	if err != nil {
		return nil, err
	}
	for _, host := range options.AllowedHosts {
		parsed, err := url.Parse("http://" + host)
		if err != nil {
			return nil, fmt.Errorf("invalid UI allowed host %q: %w", host, err)
		}
		if wildcardHost(parsed.Hostname()) {
			return nil, fmt.Errorf("UI allowed host must name a browser-reachable host")
		}
		if address, err := netip.ParseAddr(parsed.Hostname()); err == nil && address.Is4In6() {
			return nil, fmt.Errorf("UI allowed host must use an IPv4 address instead of IPv4-mapped IPv6")
		}
	}

	return hosts, nil
}

// Resolve validates options and resolves the --listen host once, so the
// listener binds a numeric address and never a name. A loopback IP literal
// stays as given; localhost becomes the first address it resolves to, and
// every address it resolves to must be loopback. A refused address wraps
// loopback.ErrNotThisMachine.
func (options Options) Resolve(ctx context.Context) (Options, error) {
	if _, err := options.validate(); err != nil {
		return Options{}, err
	}

	return options.resolveListen(ctx, net.DefaultResolver.LookupNetIP)
}

// resolveListen replaces an explicit, validated listen host with the numeric
// loopback address loopback.Resolve returns for it. The default address is
// already numeric.
func (options Options) resolveListen(ctx context.Context, lookup loopback.LookupFunc) (Options, error) {
	if options.ListenAddress == "" {
		return options, nil
	}
	host, port, err := net.SplitHostPort(options.ListenAddress)
	if err != nil {
		return Options{}, fmt.Errorf("UI listen address must be host:port: %w", err)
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
