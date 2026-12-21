// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"golang.org/x/net/dns/dnsmessage"
)

func TestAddGCSBucketHostNotFound(t *testing.T) {
	t.Setenv("STORAGE_EMULATOR_HOST", "http://bucket-host.invalid.")
	resolver := &net.Resolver{PreferGo: true, Dial: dialNXDOMAIN}
	dialer := &net.Dialer{Resolver: resolver}
	previous := http.DefaultTransport
	transport := previous.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = dialer.DialContext
	http.DefaultTransport = transport
	t.Cleanup(func() {
		http.DefaultTransport = previous
		transport.CloseIdleConnections()
	})

	const timeout = 600 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	service := newTestService(nil, Machine{}, Readers{}, nil, nil)
	start := time.Now()
	_, _, err := service.AddBucket(ctx, NewBucket{
		Provider:       BucketProviderGCS,
		Name:           "example-results",
		LookupLocation: true,
	})
	elapsed := time.Since(start)

	var failure *apierr.Error
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("registration returned 499 CANCELED after %v, want 409 STORAGE_UNREACHABLE (network) well before %v", elapsed, timeout)
	}
	if !errors.As(err, &failure) || failure.HTTPStatus() != http.StatusConflict ||
		failure.Code() != apierr.CodeStorageUnreachable || failure.Details()["reason"] != "network" || elapsed >= timeout/2 {
		t.Fatalf("registration returned %v after %v, want 409 STORAGE_UNREACHABLE (network) in under %v", err, elapsed, timeout/2)
	}
}

// dialNXDOMAIN serves a DNS-over-TCP response entirely in memory.
func dialNXDOMAIN(_ context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	go func() {
		defer server.Close()

		var size [2]byte
		if _, err := io.ReadFull(server, size[:]); err != nil {
			return
		}
		query := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(server, query); err != nil {
			return
		}

		var message dnsmessage.Message
		if err := message.Unpack(query); err != nil {
			return
		}
		response := dnsmessage.Message{
			Header:    dnsmessage.Header{ID: message.ID, Response: true, RCode: dnsmessage.RCodeNameError},
			Questions: message.Questions,
		}
		reply, err := response.AppendPack(size[:])
		if err != nil {
			return
		}
		binary.BigEndian.PutUint16(reply, uint16(len(reply)-len(size)))
		_, _ = server.Write(reply)
	}()
	return client, nil
}
