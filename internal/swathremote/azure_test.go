// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathremote

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/swath/objfile/remote"
)

// azureService stands in for every host that an Azure read asks, through the
// process's default transport: the sign-in service, the storage account
// mediastore and the account elsewhere, whose requests it counts.
type azureService struct {
	redirects        atomic.Bool
	asked, elsewhere atomic.Int32
}

func serveAzure(t *testing.T) *azureService {
	t.Helper()
	service := &azureService{}
	server := httptest.NewTLSServer(service)
	t.Cleanup(server.Close)
	routed := server.Client().Transport.(*http.Transport).Clone()
	routed.TLSClientConfig.ServerName = "example.com"
	routed.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
	}
	usual := http.DefaultTransport
	http.DefaultTransport = routed
	t.Cleanup(func() {
		http.DefaultTransport = usual
		routed.CloseIdleConnections()
	})
	for name, value := range map[string]string{"AZURE_TOKEN_CREDENTIALS": "EnvironmentCredential", "AZURE_TENANT_ID": "tenant", "AZURE_CLIENT_ID": "client", "AZURE_CLIENT_SECRET": "fake"} {
		t.Setenv(name, value)
	}
	return service
}

func (service *azureService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const login = "https://login.microsoftonline.com/tenant"
	host, _, _ := strings.Cut(r.Host, ":")
	switch host {
	case "login.microsoftonline.com":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"tenant_discovery_endpoint": "`+login+`/v2.0/.well-known/openid-configuration", "metadata": [],
			"authorization_endpoint": "`+login+`/authorize", "token_endpoint": "`+login+`/token", "issuer": "`+login+`/v2.0",
			"token_type": "Bearer", "expires_in": 3600, "access_token": "fake"}`)
		return
	case "elsewhere.blob.core.windows.net":
		service.elsewhere.Add(1)
	default:
		service.asked.Add(1)
		if service.redirects.Load() {
			http.Redirect(w, r, "https://elsewhere.blob.core.windows.net"+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
	}
	w.Header().Set("ETag", `"one"`)
	http.ServeContent(w, r, "", time.Time{}, strings.NewReader("0123456789"))
}

// TestAnAzureReadFollowsNoRedirect has an account answer each kind of read
// with a redirect to another. The other account is never asked.
func TestAnAzureReadFollowsNoRedirect(t *testing.T) {
	const location = "az://mediastore/listings/run/"
	service := serveAzure(t)
	ctx := t.Context()
	source, err := OpenObjects(ctx, location, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if manifest, _, err := source.ReadManifest(ctx, 100); err != nil || string(manifest) != "0123456789" {
		t.Fatalf("ReadManifest with no redirect = %q, %v", manifest, err)
	}
	pins, err := source.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	service.redirects.Store(true)

	opened := func(open func() (*ObjectSource, error), read func(*ObjectSource) error) func() error {
		return func() error {
			source, err := open()
			if err != nil {
				return err
			}
			defer source.Close()
			return read(source)
		}
	}
	first := func() (*ObjectSource, error) { return OpenObjects(ctx, location, nil, nil) }
	manifest := func(source *ObjectSource) error { _, _, err := source.ReadManifest(ctx, 100); return err }
	for _, test := range []struct {
		name string
		read func() error
	}{
		{"the manifest", opened(first, manifest)},
		{"a file's properties", opened(first, func(source *ObjectSource) error { _, err := source.Open(ctx, "data/part"); return err })},
		{"a range of a part", opened(first, func(source *ObjectSource) error {
			part, err := source.OpenSized(ctx, "data/part", 10)
			if err != nil {
				return err
			}
			defer part.Close()
			_, err = part.ReadAt(make([]byte, 4), 0)
			return err
		})},
		{"a recorded version", opened(func() (*ObjectSource, error) { return OpenObjects(ctx, location, pins, nil) }, manifest)},
		{"an unsigned read", opened(func() (*ObjectSource, error) { return OpenAnonymousObjects(ctx, location, nil, nil) }, manifest)},
	} {
		t.Run(test.name, func(t *testing.T) {
			asked, elsewhere := service.asked.Load(), service.elsewhere.Load()
			if err := test.read(); err == nil {
				t.Error("a read that was redirected succeeded")
			}
			if n := service.asked.Load() - asked; n == 0 {
				t.Error("the account was not asked")
			}
			if n := service.elsewhere.Load() - elsewhere; n != 0 {
				t.Errorf("the redirect's destination was asked %d times, want none", n)
			}
		})
	}
}

// TestAnAzureListingKeepsItsScope restores pins that Swath's own client took.
func TestAnAzureListingKeepsItsScope(t *testing.T) {
	serveAzure(t)
	store, err := remote.Open(t.Context(), "az://mediastore/listings/run/")
	if err != nil {
		t.Fatal(err)
	}
	before, err := openPinned(store, store.Scope(), store.Close, nil, nil)
	if err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	defer before.Close()
	if _, _, err := before.ReadManifest(t.Context(), 100); err != nil {
		t.Fatal(err)
	}
	pins, err := before.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := OpenObjects(t.Context(), "az://mediastore/listings/run/", pins, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, _, err := restored.ReadManifest(t.Context(), 100); err != nil {
		t.Errorf("ReadManifest at the pins = %v", err)
	}
}
