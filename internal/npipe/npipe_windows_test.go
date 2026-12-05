// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package npipe

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileAllAccess is FILE_ALL_ACCESS, what GENERIC_ALL grants on a pipe.
const fileAllAccess = 0x1f01ff

// TestListenIsOwnerOnly checks the descriptor and exclusive bind on Windows.
func TestListenIsOwnerOnly(t *testing.T) {
	_, endpoint, path, accepted := listenTest(t)
	user, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	client, err := Dial(testContext(t), path)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	nextConn(t, accepted)

	file, ok := client.(interface{ Fd() uintptr })
	if !ok {
		t.Fatalf("%T has no handle", client)
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_KERNEL_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(user) {
		t.Fatalf("pipe owner = %v, %v; want %s", owner, err, user)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("pipe descriptor control = %#x, %v; want a protected DACL", control, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 1 {
		t.Fatalf("pipe DACL = %v, %v; want one entry", dacl, err)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Mask != fileAllAccess ||
		!(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user) {
		t.Fatalf("pipe DACL entry: type %d, mask %#x; want full access for the owner alone", ace.Header.AceType, ace.Mask)
	}

	if second, err := Listen(endpoint); err == nil {
		_ = second.Close()
		t.Error("a second listener created the pipe again")
	}
}

// TestDialTrustsOnlyThePipeListenMakes checks the owner and DACL before I/O.
func TestDialTrustsOnlyThePipeListenMakes(t *testing.T) {
	listener, _, path, accepted := listenTest(t)

	// Positive control: Listen's pipe, the current account's alone.
	conn, err := Dial(testContext(t), path)
	if err != nil {
		t.Fatalf("dial the account's own pipe: %v", err)
	}
	peer := nextConn(t, accepted)
	written := make(chan error, 1)
	go func() {
		_, err := conn.Write([]byte("x"))
		written <- err
	}()
	var got [1]byte
	if _, err := io.ReadFull(peer, got[:]); err != nil || got[0] != 'x' {
		t.Fatalf("server read %q, %v; want the client's byte", got[:], err)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	_ = peer.Close()

	other, err := windows.CreateWellKnownSid(windows.WinBuiltinGuestsSid)
	if err != nil {
		t.Fatal(err)
	}
	conn, err = dialOwned(testContext(t), path, other)
	if conn != nil || !errors.Is(err, errForeignPipe) {
		t.Fatalf("dial a pipe another account owns = %v, %v; want %v", conn, err, errForeignPipe)
	}
	refusedUnread(t, listener, accepted)

	// The account owns this pipe, but its DACL also lets the guests serve
	// an instance of it.
	user, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	permissive := `\\.\pipe\varve-test-` + rand.Text()
	listener, err = listenPipe(permissive, "O:"+user.String()+"D:P(A;;GA;;;"+user.String()+")(A;;GA;;;BG)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	accepted = acceptAll(listener)
	conn, err = Dial(testContext(t), permissive)
	if conn != nil || !errors.Is(err, errForeignPipe) {
		t.Fatalf("dial a pipe open to another account = %v, %v; want %v", conn, err, errForeignPipe)
	}
	refusedUnread(t, listener, accepted)
}

// TestCheckOwnerOnlyDescriptorRefusesForeignOwner isolates the owner
// check with a protected DACL that grants access only to the expected SID.
func TestCheckOwnerOnlyDescriptorRefusesForeignOwner(t *testing.T) {
	want, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString("O:BGD:P(A;;GA;;;" + want.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkOwnerOnlyDescriptor(descriptor, want); !errors.Is(err, errForeignPipe) {
		t.Fatalf("descriptor with a foreign owner and matching ACE = %v, want %v", err, errForeignPipe)
	}
}

// TestDefaultURL checks that the default includes the full account SID.
func TestDefaultURL(t *testing.T) {
	user, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := DefaultURL()
	if want := "npipe:///varveio-" + user.String(); err != nil || endpoint != want {
		t.Fatalf("DefaultURL() = %q, %v; want %q", endpoint, err, want)
	}
	if _, ok := Path(endpoint); !ok {
		t.Fatalf("the default %s is not an endpoint", endpoint)
	}
}

// listenTest listens on a new pipe until the test ends and hands on each
// connection it accepts.
func listenTest(t *testing.T) (listener net.Listener, endpoint, path string, accepted <-chan net.Conn) {
	name := "varve-test-" + rand.Text()
	listener, err := Listen("npipe:///" + name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	return listener, "npipe:///" + name, `\\.\pipe\` + name, acceptAll(listener)
}

// acceptAll hands on each connection listener accepts. The channel closes
// once listener stops accepting.
func acceptAll(listener net.Listener) <-chan net.Conn {
	connections := make(chan net.Conn, 4)
	go func() {
		defer close(connections)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections <- conn
		}
	}()
	return connections
}

// refusedUnread closes listener and requires that every connection it had
// accepted was closed before the client sent a byte. A client that connects
// and closes before Accept sees it may never be handed on: go-winio retries
// such an instance, so the test cannot wait for it.
func refusedUnread(t *testing.T, listener net.Listener, accepted <-chan net.Conn) {
	t.Helper()
	_ = listener.Close()
	for peer := range accepted {
		closedUnread(t, peer)
	}
}

// closedUnread requires that the client closed peer before sending a byte.
func closedUnread(t *testing.T, peer net.Conn) {
	t.Helper()
	defer peer.Close()
	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	var got [1]byte
	if n, err := peer.Read(got[:]); n != 0 || err != io.EOF {
		t.Fatalf("server read %d bytes, %v; want the connection closed before any byte", n, err)
	}
}

func nextConn(t *testing.T, accepted <-chan net.Conn) net.Conn {
	t.Helper()
	select {
	case conn, ok := <-accepted:
		if !ok {
			t.Fatal("the listener stopped accepting")
		}
		return conn
	case <-time.After(10 * time.Second):
		t.Fatal("the listener accepted no connection")
		return nil
	}
}

func testContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}
