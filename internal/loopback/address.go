// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package loopback serves the portable API on a TCP port of this machine for
// `varve serve --listen`. The listener binds only a loopback address, keeps
// one generated token in the varve home, and guards every request with that
// token and with Host and Origin checks before the API handler runs.
package loopback

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// ErrNotThisMachine reports an address that is not a loopback address of
// this machine. Callers treat it as a refused request, not an outage.
var ErrNotThisMachine = errors.New("varve listens on this machine only: use a loopback address such as 127.0.0.1 or ::1, or localhost; another host reaches the record over SSH")

// LookupFunc resolves a host name to IP addresses, as
// net.DefaultResolver.LookupNetIP does.
type LookupFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

// Resolve returns the loopback addresses host names: a loopback IP literal,
// or every address of localhost when each one it resolves to is loopback.
// Any other host, including every other name, wraps ErrNotThisMachine without
// a lookup. The caller binds or dials the returned addresses, never the name,
// so the name is resolved only once.
func Resolve(ctx context.Context, host string, lookup LookupFunc) ([]netip.Addr, error) {
	if address, err := netip.ParseAddr(host); err == nil {
		address = address.Unmap()
		if address.Zone() != "" || !address.IsLoopback() {
			return nil, fmt.Errorf("%w (got %q)", ErrNotThisMachine, host)
		}

		return []netip.Addr{address}, nil
	}
	if !strings.EqualFold(host, "localhost") {
		return nil, fmt.Errorf("%w (got %q)", ErrNotThisMachine, host)
	}

	addresses, err := lookup(ctx, "ip", "localhost")
	if err != nil {
		return nil, fmt.Errorf("resolve localhost: %w", err)
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("%w (localhost has no address)", ErrNotThisMachine)
	}
	validated := make([]netip.Addr, 0, len(addresses))
	for _, address := range addresses {
		if !address.Unmap().IsLoopback() {
			return nil, fmt.Errorf("%w (localhost resolves to %s)", ErrNotThisMachine, address)
		}
		validated = append(validated, address.Unmap())
	}

	return validated, nil
}

func resolveListenAddress(ctx context.Context, value string, lookup LookupFunc) (netip.AddrPort, error) {
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("listen address %q must be HOST:PORT", value)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("listen port %q must be a number from 0 to 65535", port)
	}

	addresses, err := Resolve(ctx, host, lookup)
	if err != nil {
		return netip.AddrPort{}, err
	}

	return netip.AddrPortFrom(addresses[0], uint16(number)), nil
}

// authority is one name and port the listener answers for in the Host
// header. A port of zero stands for the listener's own port.
type authority struct {
	name string
	port uint16
}

// parseAuthority parses an --allowed-host value, HOST or HOST:PORT, where HOST
// is a DNS name or an IP address, bracketed when it is IPv6. An explicit port
// must not be 0, which stands for an omitted port.
func parseAuthority(value string) (authority, error) {
	parsed, ok := splitAuthority(value, 0)
	if !ok || !validAuthorityName(parsed.name) {
		return authority{}, fmt.Errorf("authority %q must be HOST or HOST:PORT", value)
	}
	if _, _, err := net.SplitHostPort(value); err == nil && parsed.port == 0 {
		return authority{}, fmt.Errorf("authority %q must not name port 0", value)
	}

	return parsed, nil
}

// splitAuthority splits HOST[:PORT] and normalizes HOST: lower case, and an IP
// address in its canonical spelling. Brackets are accepted only around an
// IPv6 literal, and an IPv6 literal only in brackets. An omitted port is
// defaultPort.
func splitAuthority(value string, defaultPort uint16) (authority, bool) {
	name := value
	port := defaultPort
	bracketed := strings.HasPrefix(value, "[")
	if host, portText, err := net.SplitHostPort(value); err == nil {
		number, err := strconv.ParseUint(portText, 10, 16)
		if err != nil {
			return authority{}, false
		}
		name = host
		port = uint16(number)
	} else if bracketed {
		if !strings.HasSuffix(value, "]") {
			return authority{}, false
		}
		name = value[1 : len(value)-1]
	}

	name = strings.ToLower(name)
	address, err := netip.ParseAddr(name)
	isIPv6 := err == nil && address.Is6()
	if bracketed != isIPv6 {
		return authority{}, false
	}
	if err == nil {
		if address.Zone() != "" {
			return authority{}, false
		}
		name = address.String()
	}
	if name == "" {
		return authority{}, false
	}

	return authority{name: name, port: port}, true
}

func validAuthorityName(name string) bool {
	if _, err := netip.ParseAddr(name); err == nil {
		return true
	}
	for _, character := range name {
		isLetter := character >= 'a' && character <= 'z'
		isDigit := character >= '0' && character <= '9'
		if !isLetter && !isDigit && character != '-' && character != '.' {
			return false
		}
	}

	return true
}
