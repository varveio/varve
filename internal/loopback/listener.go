// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"
)

const shutdownTimeout = 5 * time.Second

// Config is a validated `serve --listen` request: a loopback address of this
// machine and the extra names the listener answers for. Building it binds
// nothing.
type Config struct {
	address     netip.AddrPort
	authorities HostMatcher
}

// NewConfig validates listen, HOST:PORT, and each --allowed-host value,
// HOST[:PORT]. An address that is not a loopback address of this machine
// wraps ErrNotThisMachine.
func NewConfig(ctx context.Context, listen string, authorities []string) (Config, error) {
	address, err := resolveListenAddress(ctx, listen, net.DefaultResolver.LookupNetIP)
	if err != nil {
		return Config{}, err
	}

	parsed, err := ParseAllowedHosts(authorities)
	if err != nil {
		return Config{}, err
	}

	return Config{address: address, authorities: parsed}, nil
}

// ParseAllowedHosts validates the extra HOST[:PORT] names a listener answers for.
func ParseAllowedHosts(authorities []string) (HostMatcher, error) {
	parsed := make(HostMatcher, 0, len(authorities))
	for _, value := range authorities {
		item, err := parseAuthority(value)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, item)
	}

	return parsed, nil
}

// Listener is a bound loopback TCP listener with its token.
type Listener struct {
	listener    *net.TCPListener
	address     netip.AddrPort
	secret      token
	tokenPath   string
	authorities HostMatcher
}

// Listen prepares the token kept in home and binds the configured address.
// home must be owned by the current user and not writable by group or others.
func (config Config) Listen(home string) (*Listener, error) {
	secret, tokenPath, err := ensureToken(home)
	if err != nil {
		return nil, err
	}

	listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(config.address))
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", config.address, err)
	}
	bound := listener.Addr().(*net.TCPAddr).AddrPort()
	bound = netip.AddrPortFrom(bound.Addr().Unmap(), bound.Port())

	return &Listener{
		listener:    listener,
		address:     bound,
		secret:      secret,
		tokenPath:   tokenPath,
		authorities: config.authorities.WithBoundAddress(bound),
	}, nil
}

// WithBoundAddress adds the bound address and localhost on the bound port.
// Extra names without explicit ports also use the bound port.
func (extra HostMatcher) WithBoundAddress(bound netip.AddrPort) HostMatcher {
	answered := HostMatcher{
		{name: bound.Addr().String(), port: bound.Port()},
		{name: "localhost", port: bound.Port()},
	}
	for _, item := range extra {
		if item.port == 0 {
			item.port = bound.Port()
		}
		answered = append(answered, item)
	}

	return answered
}

// Format prints the listener's address and a placeholder for its token, for
// every verb.
func (listener Listener) Format(state fmt.State, _ rune) {
	fmt.Fprintf(state, "loopback.Listener{%s token=[redacted]}", listener.address)
}

// Address is the bound address and port, the real port after binding port 0.
func (listener *Listener) Address() netip.AddrPort {
	return listener.address
}

// TokenPath is the token file's path. The token itself is never exposed.
func (listener *Listener) TokenPath() string {
	return listener.tokenPath
}

// Serve answers requests with api behind the guard until ctx ends, then
// shuts down gracefully. It closes the listener.
func (listener *Listener) Serve(ctx context.Context, api http.Handler) error {
	server := &http.Server{
		Handler: newGuard(api, listener.secret, listener.authorities),
		// Without this, net/http answers OPTIONS * itself, before the guard.
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            5 * time.Second,
		ReadTimeout:                  30 * time.Second,
		IdleTimeout:                  60 * time.Second,
		MaxHeaderBytes:               64 << 10,
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(listener.listener)
	}()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve %s: %w", listener.address, err)
	case <-ctx.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := server.Shutdown(shutdownContext); err != nil {
			_ = server.Close()
			return fmt.Errorf("shut down %s: %w", listener.address, err)
		}
		if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve %s: %w", listener.address, err)
		}

		return nil
	}
}
