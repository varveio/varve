// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"

	"github.com/varveio/varve/internal/loopback"
)

var errListenRefused = errors.New("listen refused by test")

// resolveRun runs the UI with lookup answering for localhost and a listener
// that records each address and binds nothing.
func resolveRun(t *testing.T, listen string, answer ...netip.Addr) ([]string, error) {
	t.Helper()

	var addresses []string
	err := run(context.Background(), nil, io.Discard, Options{ListenAddress: listen, NoOpen: true}, runtimeDependencies{
		listen: func(_, address string) (net.Listener, error) {
			addresses = append(addresses, address)
			return nil, errListenRefused
		},
		lookup: func(context.Context, string, string) ([]netip.Addr, error) {
			return answer, nil
		},
	})

	return addresses, err
}

func TestRunRefusesLocalhostResolvingToAnotherInterface(t *testing.T) {
	addresses, err := resolveRun(t, "localhost:0", netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.168.1.10"))
	if !errors.Is(err, loopback.ErrNotThisMachine) {
		t.Fatalf("run() = %v, want %v", err, loopback.ErrNotThisMachine)
	}
	if len(addresses) != 0 {
		t.Fatalf("listen addresses = %q, want none", addresses)
	}
}

func TestRunBindsTheNumericAddressLocalhostResolvesTo(t *testing.T) {
	addresses, err := resolveRun(t, "localhost:0", netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::1"))
	if !errors.Is(err, errListenRefused) {
		t.Fatalf("run() = %v, want %v", err, errListenRefused)
	}
	if len(addresses) != 1 || addresses[0] != "127.0.0.1:0" {
		t.Fatalf("listen addresses = %q, want [127.0.0.1:0]", addresses)
	}
}

func TestRunRefusesZonedMappedLoopbackLiteral(t *testing.T) {
	addresses, err := resolveRun(t, "[::ffff:127.0.0.1%lo]:0")
	if !errors.Is(err, loopback.ErrNotThisMachine) {
		t.Fatalf("run() = %v, want %v", err, loopback.ErrNotThisMachine)
	}
	if len(addresses) != 0 {
		t.Fatalf("listen addresses = %q, want none", addresses)
	}
}
