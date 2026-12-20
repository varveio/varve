// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/varveio/varve/internal/server"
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

// Bound is the configured address, bound and answering nothing until
// Listen or ListenWithNewToken gives it its token, so that an address that
// cannot be bound is refused before the record it serves is opened.
type Bound struct {
	listener    *net.TCPListener
	address     netip.AddrPort
	authorities HostMatcher
}

// Bind binds the configured address. The caller calls Close when it calls
// neither Listen nor ListenWithNewToken.
func (config Config) Bind() (*Bound, error) {
	listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(config.address))
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", config.address, err)
	}
	bound := listener.Addr().(*net.TCPAddr).AddrPort()
	bound = netip.AddrPortFrom(bound.Addr().Unmap(), bound.Port())

	return &Bound{listener: listener, address: bound, authorities: config.authorities}, nil
}

// Close releases the bound address.
func (bound *Bound) Close() error {
	return bound.listener.Close()
}

// Listen prepares the token kept in home and makes the bound address its
// listener, which then holds it; on failure the address is released.
// home must be owned by the current user and not writable by group or others.
func (bound *Bound) Listen(home string) (*Listener, error) {
	secret, tokenPath, err := ensureToken(home)
	if err != nil {
		_ = bound.Close()
		return nil, err
	}

	return bound.withToken(secret, tokenPath), nil
}

// ListenWithNewToken makes the bound address a listener with a token of
// its own, made for this listener and accepted by no other: it is written
// to a new file only the current user can read, in folder, which the
// caller has checked is the current user's alone, or in the system's
// temporary folder when folder is empty; never in a home. TokenPath
// reports its path. The caller removes the file with RemoveTokenFile once
// the listener has stopped. On failure the address is released.
func (bound *Bound) ListenWithNewToken(folder string) (*Listener, error) {
	line, err := generateTokenLine()
	if err != nil {
		_ = bound.Close()
		return nil, err
	}

	path, err := createOwnTokenFile(folder, line)
	if err != nil {
		_ = bound.Close()
		return nil, err
	}

	return bound.withToken(newToken([]byte(strings.TrimSuffix(line, "\n"))), path), nil
}

// withToken is the listener of the bound address for secret, whose file is
// tokenPath.
func (bound *Bound) withToken(secret token, tokenPath string) *Listener {
	return &Listener{
		listener:    bound.listener,
		address:     bound.address,
		secret:      secret,
		tokenPath:   tokenPath,
		authorities: bound.authorities.WithBoundAddress(bound.address),
	}
}

// WithBoundAddress adds the bound address and localhost on the bound port.
// An extra name without an explicit port is answered on the bound port, as a
// client that reaches the listener directly sends it, and on the default
// ports 80 and 443, as a client sends it to a proxy in front: a Host with no
// port (Allows reads it as port 80) or with the default port of either
// scheme.
func (extra HostMatcher) WithBoundAddress(bound netip.AddrPort) HostMatcher {
	answered := HostMatcher{
		{name: bound.Addr().String(), port: bound.Port()},
		{name: "localhost", port: bound.Port()},
	}

	return append(answered, extra.OnPort(bound.Port())...)
}

// OnPort returns the extra names alone, for a listener bound to port that
// does not answer for its own address: one that is not loopback, whose
// address and localhost name no host a client was told to use. A name
// without an explicit port is answered as WithBoundAddress says.
func (extra HostMatcher) OnPort(bound uint16) HostMatcher {
	answered := make(HostMatcher, 0, len(extra))
	for _, item := range extra {
		if item.port != 0 {
			answered = append(answered, item)
			continue
		}
		for _, port := range []uint16{bound, 80, 443} {
			answered = append(answered, authority{name: item.name, port: port})
		}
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

// RemoveTokenFile removes the token file. It is for a listener made by
// ListenWithNewToken, whose file is its own: the token of a listener made
// by Listen is kept in its home for the next one, and its caller does not
// call this. A file already gone, as a cleaner of temporary files can
// remove it, is removed.
func (listener *Listener) RemoveTokenFile() error {
	if err := os.Remove(listener.tokenPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove token file: %w", err)
	}

	return nil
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
		WriteTimeout:                 server.WriteTimeout(api),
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
