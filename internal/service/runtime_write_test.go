// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/varveio/varve/internal/server"
)

// largeAnswer is an API that answers each request with far more than a
// connection holds unread, and says on written how its write ended.
type largeAnswer struct {
	readOnly bool
	written  chan error
}

func (api largeAnswer) ReadOnly() bool { return api.readOnly }

func (api largeAnswer) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	chunk := make([]byte, 1<<20)
	for range 256 {
		if _, err := w.Write(chunk); err != nil {
			api.written <- err
			return
		}
	}
	api.written <- nil
}

// TestReadOnlySocketEndsAnAnswerNotTaken serves a read-only API whose
// answer is far larger than a connection holds, to a client that sends its
// request and reads nothing: the write ends at ReadOnlyWriteTimeout, and
// the answer is not held after it.
func TestReadOnlySocketEndsAnAnswerNotTaken(t *testing.T) {
	previous := server.ReadOnlyWriteTimeout
	server.ReadOnlyWriteTimeout = 200 * time.Millisecond
	t.Cleanup(func() { server.ReadOnlyWriteTimeout = previous })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	api := largeAnswer{readOnly: true, written: make(chan error, 1)}
	ctx, stop := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serveSocket(ctx, listener, api) }()
	t.Cleanup(func() {
		stop()
		<-served
	})

	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	if _, err := io.WriteString(client, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-api.written:
		if err == nil {
			t.Error("the whole answer was written to a client that read none of it")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the answer is still being written to a client that takes none of it")
	}
}

// TestOnlyAReadOnlyListenerEndsItsWrites gives a listener of a read-only
// API ReadOnlyWriteTimeout, and of any other API no write timeout.
func TestOnlyAReadOnlyListenerEndsItsWrites(t *testing.T) {
	if got := newServer(largeAnswer{readOnly: true}).WriteTimeout; got != server.ReadOnlyWriteTimeout {
		t.Errorf("read-only write timeout = %v, want %v", got, server.ReadOnlyWriteTimeout)
	}
	if got := newServer(largeAnswer{}).WriteTimeout; got != 0 {
		t.Errorf("write timeout = %v, want none", got)
	}
}
