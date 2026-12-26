// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/varveio/varve/internal/loopback"
)

const (
	bootstrapLifetime = 2 * time.Minute
	shutdownTimeout   = 5 * time.Second
)

var browserLaunchPage = template.Must(template.New("browser launch").Parse(`<!doctype html>
<meta charset="utf-8">
<meta name="referrer" content="no-referrer">
<title>Open Varve</title>
<script>window.location.replace({{.}});</script>
<noscript>Copy the launch URL printed by Varve into your browser's address bar.</noscript>
`))

type runtimeDependencies struct {
	listen func(network, address string) (net.Listener, error)
	lookup loopback.LookupFunc
	open   func(string) error
	now    func() time.Time
}

// Listen validates options and binds the UI's address, so that an address
// that cannot be bound is refused before the record it serves is opened.
// Options default to DefaultListenAddress, falling back to an OS-selected
// loopback port, with session authentication and automatic browser launch.
// The caller calls Run, or Close when it does not.
func Listen(ctx context.Context, errorOutput io.Writer, options Options) (*Listener, error) {
	return listen(ctx, errorOutput, options, runtimeDependencies{
		listen: net.Listen,
		lookup: net.DefaultResolver.LookupNetIP,
		open:   openBrowser,
		now:    time.Now,
	})
}

// Listener is the UI's bound address (Listen), which answers nothing
// until Run.
type Listener struct {
	listener net.Listener
	// defaultErr is why DefaultListenAddress could not be bound when the
	// listener fell back to another port, or nil. Run says so, as serving
	// starts: a start refused before then has used no other port.
	defaultErr   error
	options      Options
	hosts        loopback.HostMatcher
	basePath     string
	errorOutput  io.Writer
	dependencies runtimeDependencies
}

// Close releases the bound address of a listener that Run is not called on.
func (l *Listener) Close() error {
	return l.listener.Close()
}

type readOnlyHandler interface {
	ReadOnly() bool
}

// readOnlyAPI reports whether api says it answers only reads, as the
// handler of a read-only server does (server.NewLoggedHandler).
func readOnlyAPI(api http.Handler) bool {
	readOnly, ok := api.(readOnlyHandler)
	return ok && readOnly.ReadOnly()
}

// run is Listen and Run with dependencies of the caller's.
func run(ctx context.Context, api http.Handler, errorOutput io.Writer, options Options, dependencies runtimeDependencies) error {
	listener, err := listen(ctx, errorOutput, options, dependencies)
	if err != nil {
		return err
	}

	return listener.Run(ctx, api)
}

func listen(ctx context.Context, errorOutput io.Writer, options Options, dependencies runtimeDependencies) (*Listener, error) {
	hosts, basePath, err := options.validate()
	if err != nil {
		return nil, err
	}
	options, err = options.resolveListen(ctx, dependencies.lookup)
	if err != nil {
		return nil, err
	}

	listener, defaultErr, err := listenForUI(options, dependencies)
	if err != nil {
		return nil, fmt.Errorf("listen for UI: %w", err)
	}

	return &Listener{
		listener:     listener,
		defaultErr:   defaultErr,
		options:      options,
		hosts:        hosts,
		basePath:     basePath,
		errorOutput:  errorOutput,
		dependencies: dependencies,
	}, nil
}

// Run serves the embedded UI on the bound address until ctx ends, bridging
// the API routes it admits to api, and then releases the address.
func (l *Listener) Run(ctx context.Context, api http.Handler) error {
	listener, options, hosts, basePath := l.listener, l.options, l.hosts, l.basePath
	errorOutput, dependencies := l.errorOutput, l.dependencies
	defer listener.Close()

	if options.ReadOnly && !readOnlyAPI(api) {
		return errors.New("a read-only browser server needs an API handler that is read-only")
	}
	if l.defaultErr != nil {
		if _, err := fmt.Fprintf(errorOutput, "varve: cannot listen on %s (%v); using another port\n", DefaultListenAddress, l.defaultErr); err != nil {
			return fmt.Errorf("print UI listen fallback: %w", err)
		}
	}

	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return fmt.Errorf("UI listener must have a TCP address")
	}
	bound := address.AddrPort()
	bound = netip.AddrPortFrom(bound.Addr().Unmap(), bound.Port())
	host := options.browserAuthority(address)

	assets, err := embeddedAssets()
	if err != nil {
		return fmt.Errorf("open embedded UI assets: %w", err)
	}
	// A loopback listener also answers for its own address and localhost. One
	// on another address answers only for the names --allowed-host gives.
	answered := hosts.OnPort(bound.Port())
	if bound.Addr().IsLoopback() {
		answered = hosts.WithBoundAddress(bound)
	}
	var bootstrap, session string
	if !options.NoAuth {
		bootstrap, err = randomToken()
		if err != nil {
			return fmt.Errorf("generate UI bootstrap token: %w", err)
		}
		session, err = randomToken()
		if err != nil {
			return fmt.Errorf("generate UI session token: %w", err)
		}
	}

	handler := newHandler(assets, api, answered, basePath, bootstrap, session, dependencies.now().Add(bootstrapLifetime), dependencies.now, !options.NoAuth)
	handler.site = options.Site
	handler.clientsRead = options.ClientsRead
	handler.readOnly = readOnlyAPI(api)

	server := &http.Server{
		Handler:                      handler,
		DisableGeneralOptionsHandler: true, // Route OPTIONS * through Host admission too.
		ReadHeaderTimeout:            5 * time.Second,
		ReadTimeout:                  30 * time.Second,
		IdleTimeout:                  60 * time.Second,
		MaxHeaderBytes:               64 << 10,
	}
	if handler.readOnly {
		// Longer than the longest read (explore.UsageTimeout), so that a
		// client that reads its answer slowly holds no connection forever.
		server.WriteTimeout = 3 * time.Minute
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(listener)
	}()

	launchURL := "http://" + host + basePath + "/"
	if !options.NoAuth {
		launchURL += "#bootstrap=" + bootstrap
	} else {
		warning := "WARNING: UI authentication is disabled. Any process able to reach this listener can do all the UI does: read and change the record, list this machine's mounts, read the names and sizes of what this server's user can read, write a marker on a Filesystem it adds, and read Buckets with the server's cloud credentials."
		if options.ReadOnly {
			warning = "WARNING: UI authentication is disabled. Any process able to reach this listener can read everything the record holds: its storage, registered paths, descriptions, tags and attributes, and the figures of the inventories in use."
		}
		if _, err := fmt.Fprintln(errorOutput, warning); err != nil {
			_ = server.Close()
			<-serveErr
			return fmt.Errorf("print UI authentication warning: %w", err)
		}
	}
	if _, err := fmt.Fprintln(errorOutput, launchURL); err != nil {
		_ = server.Close()
		<-serveErr
		return fmt.Errorf("print UI launch URL: %w", err)
	}
	if !options.NoOpen {
		target := launchURL
		var err error
		if !options.NoAuth {
			var dir string
			dir, err = makeBrowserLaunchDir()
			if err == nil {
				defer os.RemoveAll(dir)
				target, err = writeBrowserLaunchFile(dir, launchURL)
			}
		}
		if err == nil {
			err = dependencies.open(target)
		}
		if err != nil {
			_, _ = fmt.Fprintf(errorOutput, "varve: could not open browser: %v\n", err)
		}
	}

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}

		return fmt.Errorf("serve UI: %w", err)
	case <-ctx.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := server.Shutdown(shutdownContext); err != nil {
			_ = server.Close()
			return fmt.Errorf("shut down UI: %w", err)
		}
		if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve UI: %w", err)
		}

		return nil
	}
}

// listenForUI binds the requested address. Only the default address falls back
// to an OS-selected port, and then defaultErr is why the default could not be
// bound; an explicit --listen address that cannot be bound fails.
func listenForUI(options Options, dependencies runtimeDependencies) (listener net.Listener, defaultErr error, err error) {
	listener, err = dependencies.listen("tcp", options.listenAddress())
	if err == nil || options.ListenAddress != "" {
		return listener, nil, err
	}

	listener, fallbackErr := dependencies.listen("tcp", fallbackListenAddress)
	return listener, err, fallbackErr
}

func randomToken() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func makeBrowserLaunchDir() (string, error) {
	const pattern = "varve-ui-"
	if runtime.GOOS == "linux" {
		// Confined Snap browsers have a private /tmp and can read non-hidden
		// paths in the user's home through the home interface.
		home, err := os.UserHomeDir()
		if err == nil && filepath.IsAbs(home) {
			dir, err := os.MkdirTemp(home, pattern)
			if err == nil {
				return dir, nil
			}
		}
	}

	return os.MkdirTemp("", pattern)
}

func writeBrowserLaunchFile(dir, launchURL string) (string, error) {
	path, err := filepath.Abs(filepath.Join(dir, "launch.html"))
	if err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	writeErr := browserLaunchPage.Execute(file, launchURL)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return "", err
	}

	return path, nil
}

func openBrowser(target string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("open", target)
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		command = exec.Command("xdg-open", target)
	}
	if err := command.Start(); err != nil {
		return err
	}

	go func() {
		_ = command.Wait()
	}()

	return nil
}
