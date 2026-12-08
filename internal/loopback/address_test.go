// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func TestResolveListenAddressRefusesEveryAddressOffThisMachine(t *testing.T) {
	lookups := 0
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		lookups++
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	for _, value := range []string{
		"0.0.0.0:7410",
		"[::]:7410",
		":7410",
		"192.168.1.20:7410",
		"10.0.0.1:0",
		"[fe80::1%eth0]:7410",
		"host.docker.internal:7410",
		"nope.invalid:7410",
		"localhost.example:7410",
	} {
		if _, err := resolveListenAddress(context.Background(), value, lookup); !errors.Is(err, ErrNotThisMachine) {
			t.Errorf("resolveListenAddress(%q) = %v, want ErrNotThisMachine", value, err)
		}
	}
	if lookups != 0 {
		t.Fatalf("a name other than localhost was looked up %d times", lookups)
	}
}

func TestResolveListenAddressAcceptsLoopback(t *testing.T) {
	refuse := func(context.Context, string, string) ([]netip.Addr, error) {
		t.Fatal("a loopback literal was looked up")
		return nil, nil
	}
	for value, want := range map[string]string{
		"127.0.0.1:7410": "127.0.0.1:7410",
		"[::1]:0":        "[::1]:0",
		"127.0.0.2:80":   "127.0.0.2:80",
	} {
		got, err := resolveListenAddress(context.Background(), value, refuse)
		if err != nil || got.String() != want {
			t.Errorf("resolveListenAddress(%q) = (%v, %v), want %s", value, got, err, want)
		}
	}
}

func TestResolveLocalhostRequiresEveryAnswerLoopback(t *testing.T) {
	answers := func(values ...string) LookupFunc {
		return func(context.Context, string, string) ([]netip.Addr, error) {
			var addresses []netip.Addr
			for _, value := range values {
				addresses = append(addresses, netip.MustParseAddr(value))
			}
			return addresses, nil
		}
	}

	got, err := resolveListenAddress(context.Background(), "LocalHost:7410", answers("::1", "127.0.0.1"))
	if err != nil || got.String() != "[::1]:7410" {
		t.Fatalf("localhost = (%v, %v), want the first validated answer", got, err)
	}
	for _, refused := range [][]string{{"127.0.0.1", "10.0.0.5"}, {"192.168.1.2"}, {}} {
		if _, err := resolveListenAddress(context.Background(), "localhost:7410", answers(refused...)); !errors.Is(err, ErrNotThisMachine) {
			t.Errorf("localhost resolving to %v = %v, want ErrNotThisMachine", refused, err)
		}
	}
}

func TestResolveListenAddressRefusesMalformedValues(t *testing.T) {
	for _, value := range []string{"127.0.0.1", "127.0.0.1:http", "127.0.0.1:70000", ""} {
		if _, err := resolveListenAddress(context.Background(), value, nil); err == nil {
			t.Errorf("resolveListenAddress(%q) succeeded", value)
		}
	}
}

func TestParseAuthority(t *testing.T) {
	for value, want := range map[string]authority{
		"host.docker.internal":      {name: "host.docker.internal", port: 0},
		"Host.Docker.Internal:7410": {name: "host.docker.internal", port: 7410},
		"[::1]:7410":                {name: "::1", port: 7410},
		"[::1]":                     {name: "::1", port: 0},
		"192.168.65.254":            {name: "192.168.65.254", port: 0},
	} {
		got, err := parseAuthority(value)
		if err != nil || got != want {
			t.Errorf("parseAuthority(%q) = (%+v, %v), want %+v", value, got, err, want)
		}
	}
	for _, value := range []string{"", "http://host", "host/path", "user@host", "host:port", ":7410", "alias.test:0", "[::1]:0", "[alias.test]", "[alias.test]:7410", "[127.0.0.1]:7410", "::1", "[::1"} {
		if _, err := parseAuthority(value); err == nil {
			t.Errorf("parseAuthority(%q) succeeded", value)
		}
	}
}

func TestOnPortAnswersForTheExtraNamesAlone(t *testing.T) {
	extra, err := ParseAllowedHosts([]string{"varve.example", "pinned.example:9000"})
	if err != nil {
		t.Fatal(err)
	}
	hosts := extra.OnPort(8080)

	for host, want := range map[string]bool{
		"varve.example":       true,
		"varve.example:443":   true,
		"varve.example:8080":  true,
		"pinned.example:9000": true,
		"pinned.example":      false,
		// The listener's own address and localhost are not among them.
		"localhost:8080": false,
		"localhost":      false,
		"0.0.0.0:8080":   false,
		"[::]:8080":      false,
		"127.0.0.1:8080": false,
	} {
		if got := hosts.Allows(host); got != want {
			t.Errorf("Allows(%q) = %t, want %t", host, got, want)
		}
	}
	if hosts := HostMatcher(nil).OnPort(8080); hosts.Allows("localhost:8080") || hosts.Allows("") {
		t.Error("a listener with no extra name answered for a Host")
	}
}

func TestAllowedHostWithoutPortAnswersTheBoundAndDefaultPorts(t *testing.T) {
	extra, err := ParseAllowedHosts([]string{"varve.example", "[2001:db8::1]", "pinned.example:9000"})
	if err != nil {
		t.Fatal(err)
	}
	hosts := extra.WithBoundAddress(netip.MustParseAddrPort("127.0.0.1:8080"))

	for host, want := range map[string]bool{
		// A proxy in front forwards the Host a browser sent it: no port, or
		// the default port of its scheme.
		"varve.example":     true,
		"VARVE.EXAMPLE":     true,
		"varve.example:80":  true,
		"varve.example:443": true,
		// A client that reaches the listener itself names the bound port.
		"varve.example:8080": true,
		"varve.example:8443": false,
		"[2001:db8::1]":      true,
		"[2001:db8::1]:443":  true,
		"[2001:db8::1]:8080": true,
		// A name with a port answers that port only.
		"pinned.example:9000": true,
		"pinned.example":      false,
		"pinned.example:443":  false,
		"pinned.example:8080": false,
		// The listener's own names keep the bound port.
		"localhost:8080": true,
		"localhost":      false,
		"127.0.0.1":      false,
		"127.0.0.1:443":  false,
		"other.example":  false,
		"":               false,
	} {
		if got := hosts.Allows(host); got != want {
			t.Errorf("Allows(%q) = %t, want %t", host, got, want)
		}
	}
}
