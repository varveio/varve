// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testobjectstore"
)

// serveR2TLS serves store over TLS for host, routing child listing processes
// (via HTTPS_PROXY and AWS_CA_BUNDLE) and in-process live reads (via
// http.DefaultTransport) to the local listener without hitting DNS or the
// network.
func serveR2TLS(t *testing.T, host string, store *testobjectstore.Store) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: host},
		DNSNames:              []string{host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	trustedFile := filepath.Join(t.TempDir(), "r2-ca.pem")
	if err := os.WriteFile(trustedFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	origin := httptest.NewUnstartedServer(store)
	origin.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	origin.StartTLS()
	t.Cleanup(origin.Close)

	originAddr := origin.Listener.Addr().String()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only CONNECT", http.StatusMethodNotAllowed)
			return
		}
		upstream, err := net.Dial("tcp", originAddr)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		client, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		_, _ = client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() {
			_, _ = io.Copy(upstream, client)
			_ = upstream.Close()
		}()
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
	}))
	t.Cleanup(proxy.Close)

	t.Setenv("AWS_CA_BUNDLE", trustedFile)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("https_proxy", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Cleanup(swathsource.UseHostLookup(func(context.Context, string) ([]string, error) {
		return []string{"192.0.2.1"}, nil
	}))

	prevTransport := http.DefaultTransport
	cloned := prevTransport.(*http.Transport).Clone()
	origDial := cloned.DialContext
	if origDial == nil {
		var dialer net.Dialer
		origDial = dialer.DialContext
	}
	origProxy := cloned.Proxy
	cloned.Proxy = func(req *http.Request) (*url.URL, error) {
		if req.URL.Hostname() == host {
			return nil, nil
		}
		if origProxy != nil {
			return origProxy(req)
		}
		return nil, nil
	}
	cloned.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == host+":443" {
			return origDial(ctx, network, originAddr)
		}
		return origDial(ctx, network, addr)
	}
	http.DefaultTransport = cloned
	t.Cleanup(func() { http.DefaultTransport = prevTransport })
}
