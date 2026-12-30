// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// lockedBuffer is a bytes.Buffer the server and the test may use at once.
type lockedBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (buffer *lockedBuffer) Write(data []byte) (int, error) {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.buffer.Write(data)
}

func (buffer *lockedBuffer) String() string {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.buffer.String()
}

// untilTestDeadline returns the context of a server or command that a test
// stops once it has printed what the test waits for. The only clock is go
// test's -timeout: the context ends a tenth of the time left before the
// test's deadline, so that one that never prints it fails its own test,
// with what it did print, instead of running into the package's timeout.
// A run with no timeout gets go test's default of ten minutes, so that it
// still ends.
func untilTestDeadline(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	deadline, ok := t.Deadline()
	if !ok {
		deadline = time.Now().Add(10 * time.Minute)
	}

	return context.WithDeadline(t.Context(), deadline.Add(-time.Until(deadline)/10))
}

// tcpAnnouncement is the line serve announces its TCP listener on.
var tcpAnnouncement = regexp.MustCompile(`listening on http://(127\.0\.0\.1:\d+); token in (\S+)\n`)

// listenOutput is the standard error of a serve with --listen: it keeps what
// is written and sends the TCP listener's address and token file, once serve
// has announced them.
type listenOutput struct {
	lockedBuffer
	once      sync.Once
	announced chan []string
}

func newListenOutput() *listenOutput {
	return &listenOutput{announced: make(chan []string, 1)}
}

func (output *listenOutput) Write(data []byte) (int, error) {
	written, err := output.lockedBuffer.Write(data)
	if match := tcpAnnouncement.FindStringSubmatch(output.String()); match != nil {
		output.once.Do(func() { output.announced <- match })
	}

	return written, err
}

// waitForListener returns the address and token file of the TCP listener
// that the serve run under ctx announces on output. done, which must be
// buffered, receives what serve returned, and keeps it for the caller.
func waitForListener(t *testing.T, ctx context.Context, output *listenOutput, done chan error) (address, tokenPath string) {
	t.Helper()
	select {
	case match := <-output.announced:
		return match[1], match[2]
	case err := <-done:
		done <- err
		t.Fatalf("serve returned %v before announcing its listener (context: %v), stderr %q", err, ctx.Err(), output.String())
	case <-ctx.Done():
		t.Fatalf("serve did not announce its listener before the test's deadline, stderr %q", output.String())
	}

	return "", ""
}

func isolateEndpointEnvironment(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("VARVE_HOME", home)
	for _, name := range []string{"VARVE_ENDPOINT", "VARVE_TOKEN", "VARVE_TOKEN_FILE", "VARVE_ALLOW_HTTP_HOSTS", "VARVE_OUTPUT"} {
		t.Setenv(name, "")
	}

	return home
}

func TestServeRefusesAnAddressOffThisMachineBeforeBinding(t *testing.T) {
	for _, address := range []string{"0.0.0.0:0", "[::]:0", ":0", "192.168.1.5:7410", "nope.invalid:0"} {
		home := isolateEndpointEnvironment(t)
		socketPath := filepath.Join(t.TempDir(), "varve.sock")
		var stderr bytes.Buffer

		err := serve(context.Background(), cli.ServeOptions{Socket: socketPath, Listen: address, Stderr: &stderr})

		var usage *cli.UsageError
		if !errors.As(err, &usage) || !strings.Contains(err.Error(), "this machine only") {
			t.Errorf("%s: serve = %v, want a usage refusal naming this machine", address, err)
		}
		if _, err := os.Lstat(socketPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the socket was bound", address)
		}
		if entries, _ := os.ReadDir(home); len(entries) != 0 {
			t.Errorf("%s: the home was written before the refusal", address)
		}
	}
}

func TestServeListenRequiresTokenForV1Read(t *testing.T) {
	skipUnixSocket(t)
	home, _ := seedHome(t)
	t.Setenv("VARVE_HOME", string(home))
	socketPath := filepath.Join(testtemp.SocketDirectory(t), "varve.sock")
	serverOutput := newListenOutput()
	ctx, cancel := untilTestDeadline(t)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, cli.ServeOptions{
			Socket: socketPath,
			Listen: "127.0.0.1:0",
			Stderr: serverOutput,
			Logger: slog.New(slog.NewTextHandler(serverOutput, &slog.HandlerOptions{Level: slog.LevelDebug})),
		})
	}()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	defer stop()

	address, tokenPath := waitForListener(t, ctx, serverOutput, done)
	endpoint := "http://" + address
	content, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	secret := strings.TrimSpace(string(content))
	waitForSocket(t, socketPath)

	remote, err := apiclient.Remote(endpoint+"/api/v1", http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := remote.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: ""}, func(_ context.Context, r *http.Request) error {
		r.Header.Set("Authorization", "Bearer "+secret)
		return nil
	})
	if err != nil || resp.JSON200 == nil || resp.JSON200.Path != "" {
		t.Fatalf("authorized read = %v, %v", resp, err)
	}

	_, err = remote.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: ""})
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.HTTPStatus() != http.StatusUnauthorized || failure.Code() != apierr.CodeUnauthorized {
		t.Fatalf("unauthorized read = %v", err)
	}
	if strings.Contains(serverOutput.String(), secret) {
		t.Error("server printed the token")
	}

	// The token of a server that is not read-only is kept in its home,
	// serve-token, for the next one: stopping the server leaves it there.
	if tokenPath != filepath.Join(string(home), "serve-token") {
		t.Errorf("token in %s, want serve-token in the home", tokenPath)
	}
	stop()
	if kept, err := os.ReadFile(tokenPath); err != nil || string(kept) != string(content) {
		t.Errorf("the home's token after the server stopped = %q, %v; want it as it was", kept, err)
	}
}

func waitForSocket(t *testing.T, socketPath string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Lstat(socketPath); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("serve did not bind its socket")
		}
	}
}

func TestServeNamesWhyTheSocketCannotBeBound(t *testing.T) {
	skipUnixSocket(t)
	isolateEndpointEnvironment(t)
	socketPath := filepath.Join(testtemp.SocketDirectory(t), "file")
	if err := os.WriteFile(socketPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	status := cli.Run(t.Context(), newRoot(io.Discard, &stderr, func() {}), []string{"serve", "--socket", socketPath})
	if status != 1 {
		t.Fatalf("serve exit = %d, want 1", status)
	}
	if !strings.Contains(stderr.String(), "serve local API") || !strings.Contains(stderr.String(), "must be a Unix socket") {
		t.Fatalf("stderr = %q, want the cause of the failed bind", stderr.String())
	}
}

// TestServeRefusesASocketFolderOpenToOthers serves on a socket whose
// folder other accounts can open: the error names the folder, the command
// that closes it to them, and the default socket.
func TestServeRefusesASocketFolderOpenToOthers(t *testing.T) {
	skipUnixSocket(t)
	isolateEndpointEnvironment(t)
	folder := testtemp.SocketDirectory(t)
	if err := os.Chmod(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	status := cli.Run(t.Context(), newRoot(io.Discard, &stderr, func() {}), []string{"serve", "--socket", filepath.Join(folder, "s")})
	want := "error: socket folder " + folder + " can be opened by other accounts; varve serve needs one only you can open\n" +
		"  to close it to others: chmod 700 " + folder + "\n" +
		"  to use the default socket: leave out --socket\n"
	if status != 1 || stderr.String() != want {
		t.Fatalf("exit %d, stderr:\n%s\nwant:\n%s", status, stderr.String(), want)
	}
}

// TestServeRefusesASocketPathTooLong serves on a socket path longer than
// a Unix socket address holds, which no client can connect to: the error
// names the path, its length and the limit, before anything listens.
func TestServeRefusesASocketPathTooLong(t *testing.T) {
	skipUnixSocket(t)
	isolateEndpointEnvironment(t)
	folder := testtemp.SocketDirectory(t)
	socketPath := filepath.Join(folder, strings.Repeat("s", 108-len(folder)-1))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	status := cli.Run(ctx, newRoot(io.Discard, &stderr, cancel), []string{"serve", "--socket", socketPath})
	want := regexp.MustCompile(`^error: socket path ` + regexp.QuoteMeta(socketPath) + ` is 108 bytes, longer than the (\d+) a Unix socket path can be on this system
  to use a shorter path: give --socket a path of at most (\d+) bytes
$`)
	match := want.FindStringSubmatch(stderr.String())
	if status != 1 || match == nil || match[1] != match[2] {
		t.Fatalf("exit %d, stderr %q", status, stderr.String())
	}
	if _, err := os.Lstat(socketPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused socket was bound: %v", err)
	}
}

// stderrProbe observes each command write before the command can continue.
type stderrProbe func([]byte)

func (observe stderrProbe) Write(p []byte) (int, error) {
	observe(p)
	return len(p), nil
}

// TestServeAnnounces checks that each address listens before serve names it.
// On Linux, a server with a TCP address also starts when its socket's path is
// too long for a client.
func TestServeAnnounces(t *testing.T) {
	skipUnixSocket(t)
	socketDir := testtemp.SocketDirectory(t)
	longFolder := filepath.Join(socketDir, strings.Repeat("d", 108))
	for _, mode := range []struct {
		name, folder string
		tcp, linux   bool
	}{
		{name: "socket", folder: socketDir},
		{name: "tcp", folder: socketDir, tcp: true},
		{name: "tcp beside a long socket path", folder: longFolder, tcp: true, linux: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			if mode.linux && runtime.GOOS != "linux" {
				t.Skip("only Linux binds a socket whose path is longer than its address")
			}
			home := isolateEndpointEnvironment(t)
			socket := filepath.Join(mode.folder, "s")
			args := []string{"serve", "--socket", socket}
			var address string
			if mode.tcp {
				port, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				address = port.Addr().String()
				if err := port.Close(); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--listen", address)
			}

			ctx, cancel := untilTestDeadline(t)
			defer cancel()
			var output bytes.Buffer
			want := "varve: listening on " + socket + "\n"
			if mode.tcp {
				want += "varve: listening on http://" + address + "; token in " + filepath.Join(home, "serve-token") + "\n"
			}

			stderr := stderrProbe(func(p []byte) {
				if output.Len() == 0 {
					info, err := os.Lstat(socket)
					if err != nil || info.Mode()&os.ModeSocket == 0 {
						t.Errorf("socket missing at first stderr write: %v", err)
					}
					if mode.tcp {
						conn, err := net.DialTimeout("tcp", address, time.Second)
						if err != nil {
							t.Errorf("TCP unbound at first stderr write: %v", err)
						} else {
							conn.Close()
						}
					}
				}
				output.Write(p)
				if output.String() == want || !strings.HasPrefix(want, output.String()) {
					cancel()
				}
			})
			status := cli.Run(ctx, newRoot(io.Discard, stderr, cancel), args)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("serve did not announce its listeners before the test's deadline: exit %d, stderr %q, want %q", status, output.String(), want)
			}
			if status != 0 || output.String() != want {
				t.Fatalf("exit %d, stderr must contain exactly the requested listener announcements", status)
			}
		})
	}
}

// TestServeReadOnlyListenKeepsItsTokenOutOfTheHome serves a record
// read-only with --listen, on a home with no serve-token and on one with
// the token of a server that is not read-only. The listener's token is its
// own: its file is outside the home, beside the socket in its owner-only
// folder, and is gone once the server stops, the
// home's token is refused, and the home's files are left as they were.
func TestServeReadOnlyListenKeepsItsTokenOutOfTheHome(t *testing.T) {
	skipUnixSocket(t)
	for _, homeToken := range []bool{false, true} {
		home, _ := seedHome(t)
		t.Setenv("VARVE_HOME", string(home))
		homeSecret := strings.Repeat("ab", 32)
		if homeToken {
			if err := os.WriteFile(filepath.Join(string(home), "serve-token"), []byte(homeSecret+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		before, err := os.ReadDir(string(home))
		if err != nil {
			t.Fatal(err)
		}

		socketPath := filepath.Join(testtemp.SocketDirectory(t), "varve.sock")
		serverOutput := newListenOutput()
		ctx, cancel := untilTestDeadline(t)
		done := make(chan error, 1)
		go func() {
			done <- serve(ctx, cli.ServeOptions{Socket: socketPath, Listen: "127.0.0.1:0", ReadOnly: true, Stderr: serverOutput})
		}()

		address, tokenPath := waitForListener(t, ctx, serverOutput, done)
		endpoint := "http://" + address
		if relative, err := filepath.Rel(string(home), tokenPath); err == nil && filepath.IsLocal(relative) {
			t.Errorf("home token %v: the read-only listener's token is in the home: %s", homeToken, tokenPath)
		}
		if filepath.Dir(tokenPath) != filepath.Dir(socketPath) {
			t.Errorf("home token %v: the read-only listener's token is in %s, want it beside the socket in %s", homeToken, filepath.Dir(tokenPath), filepath.Dir(socketPath))
		}
		content, err := os.ReadFile(tokenPath)
		if err != nil {
			t.Fatal(err)
		}
		secret := strings.TrimSpace(string(content))

		remote, err := apiclient.Remote(endpoint+"/api/v1", http.DefaultClient)
		if err != nil {
			t.Fatal(err)
		}
		for _, presented := range []string{secret, homeSecret} {
			_, err := remote.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: ""}, func(_ context.Context, r *http.Request) error {
				r.Header.Set("Authorization", "Bearer "+presented)
				return nil
			})
			var failure *apierr.Error
			if presented == secret && err != nil {
				t.Errorf("home token %v: read with the listener's token = %v", homeToken, err)
			}
			if presented == homeSecret && (!errors.As(err, &failure) || failure.Code() != apierr.CodeUnauthorized) {
				t.Errorf("home token %v: read with the home's token = %v, want UNAUTHORIZED", homeToken, err)
			}
		}

		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(tokenPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("home token %v: the listener's token file outlives the server: %v", homeToken, err)
		}
		after, err := os.ReadDir(string(home))
		if err != nil {
			t.Fatal(err)
		}
		if names(after) != names(before) {
			t.Errorf("home token %v: home = %s, want %s", homeToken, names(after), names(before))
		}
	}
}

func names(entries []os.DirEntry) string {
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, " ")
}

// TestARefusedReadOnlyStartCreatesNothing starts serve and ui read-only on
// a home that does not exist, which they refuse: the file tree that holds
// the home and the default socket's folder is left exactly as it was, with
// the default socket, a socket inside the home, and a TCP listener.
func TestARefusedReadOnlyStartCreatesNothing(t *testing.T) {
	skipUnixSocket(t)
	for _, tc := range []struct {
		name string
		args func(root string) []string
	}{
		{"serve, default socket", func(string) []string { return []string{"serve", "--read-only"} }},
		{"serve, socket inside the home", func(root string) []string {
			return []string{"serve", "--read-only", "--socket", filepath.Join(root, "home", "s")}
		}},
		{"serve, TCP listener", func(string) []string { return []string{"serve", "--read-only", "--listen", "127.0.0.1:0"} }},
		{"ui", func(string) []string { return []string{"ui", "--read-only", "--no-open", "--listen", "127.0.0.1:0"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateEndpointEnvironment(t)
			root := testtemp.SocketDirectory(t)
			for _, name := range []string{"run", "tmp"} {
				if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("VARVE_HOME", filepath.Join(root, "home"))
			t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
			t.Setenv("TMPDIR", filepath.Join(root, "tmp"))
			before := fileTree(t, root)

			var stderr bytes.Buffer
			status := cli.Run(t.Context(), newRoot(io.Discard, &stderr, func() {}), tc.args(root))
			if status != 1 || !strings.Contains(stderr.String(), "there is no record in") {
				t.Fatalf("exit %d, stderr %q; want the refusal of a home with no record", status, stderr.String())
			}
			if after := fileTree(t, root); after != before {
				t.Errorf("file tree after the refusal:\n%s\nwant:\n%s", after, before)
			}
		})
	}
}

// fileTree lists every path under root with its mode, one per line.
func fileTree(t *testing.T, root string) string {
	t.Helper()
	var tree strings.Builder
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(&tree, "%s %v\n", path, info.Mode())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree.String()
}

// TestServeRefusesASocketFolderNotItsOwn serves on a socket whose folder,
// or the folder that holds it, is a symbolic link, and on one in a folder
// of another account that it cannot open: each error names what is wrong
// and offers another folder of the user's own, and leaving out --socket
// only when the folder is not the default socket's.
func TestServeRefusesASocketFolderNotItsOwn(t *testing.T) {
	skipUnixSocket(t)
	const another = "  to use another folder: give --socket a path in a folder of your own that only you can open\n"
	const leaveOut = "  to use the default socket: leave out --socket\n"
	for _, tc := range []struct {
		name string
		// arrange makes the folders under root and returns the arguments
		// and the error serve must print.
		arrange func(t *testing.T, root string) ([]string, string)
	}{
		{"symbolic link", func(t *testing.T, root string) ([]string, string) {
			link := filepath.Join(root, "link")
			symlink(t, filepath.Join(root, "real"), link)
			return []string{"serve", "--socket", filepath.Join(link, "s")},
				"error: socket folder " + link + " is a symbolic link; varve serve needs a folder of your own, not a link\n" + another + leaveOut
		}},
		{"in a symbolic link", func(t *testing.T, root string) ([]string, string) {
			link := filepath.Join(root, "link")
			symlink(t, filepath.Join(root, "real"), link)
			folder := filepath.Join(link, "sub")
			return []string{"serve", "--socket", filepath.Join(folder, "s")},
				"error: socket folder " + folder + " is inside " + link + ", which is a symbolic link; varve serve needs a folder whose parent is not a link\n" + another + leaveOut
		}},
		{"default folder a symbolic link", func(t *testing.T, root string) ([]string, string) {
			folder := filepath.Dir(service.SocketPath())
			symlink(t, filepath.Join(root, "real"), folder)
			return []string{"serve"},
				"error: socket folder " + folder + " is a symbolic link; varve serve needs a folder of your own, not a link\n" + another
		}},
		{"another account's", func(t *testing.T, root string) ([]string, string) {
			if _, err := os.ReadDir("/root"); os.Geteuid() == 0 || !errors.Is(err, os.ErrPermission) {
				t.Skip("no folder of another account that this one cannot open")
			}
			return []string{"serve", "--socket", "/root/s"},
				"error: socket folder /root is not a folder of your own; varve serve needs one only you can open\n" + another + leaveOut
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateEndpointEnvironment(t)
			root := testtemp.SocketDirectory(t)
			for _, name := range []string{"real", "run", "tmp"} {
				if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
			t.Setenv("TMPDIR", filepath.Join(root, "tmp"))
			args, want := tc.arrange(t, root)

			var stderr bytes.Buffer
			status := cli.Run(t.Context(), newRoot(io.Discard, &stderr, func() {}), args)
			if status != 1 || stderr.String() != want {
				t.Fatalf("exit %d, stderr:\n%s\nwant:\n%s", status, stderr.String(), want)
			}
		})
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
