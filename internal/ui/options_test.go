// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"net"
	"testing"
)

func TestOptionsValidate(t *testing.T) {
	for _, test := range []struct {
		name      string
		options   Options
		wantError bool
	}{
		{name: "defaults"},
		{name: "IPv4 loopback", options: Options{ListenAddress: "127.0.0.1:0"}},
		{name: "other IPv4 loopback", options: Options{ListenAddress: "127.1.2.3:8080"}},
		{name: "IPv6 loopback", options: Options{ListenAddress: "[::1]:0"}},
		{name: "localhost", options: Options{ListenAddress: "LocalHost:8080"}},
		{name: "forwarded port", options: Options{ListenAddress: "127.0.0.1:8080", AllowedHosts: []string{"localhost:9090"}}},
		{name: "implicit bound port", options: Options{ListenAddress: "[::1]:8080", AllowedHosts: []string{"varve.example"}}},
		{name: "missing listen port", options: Options{ListenAddress: "127.0.0.1"}, wantError: true},
		{name: "invalid listen port", options: Options{ListenAddress: "127.0.0.1:65536"}, wantError: true},
		{name: "specific interface", options: Options{ListenAddress: "192.168.1.10:8080"}, wantError: true},
		{name: "wildcard IPv4", options: Options{ListenAddress: "0.0.0.0:8080"}, wantError: true},
		{name: "wildcard IPv6", options: Options{ListenAddress: "[::]:8080"}, wantError: true},
		{name: "empty listen host", options: Options{ListenAddress: ":8080"}, wantError: true},
		{name: "host name", options: Options{ListenAddress: "varve.example:8080"}, wantError: true},
		{name: "zoned loopback", options: Options{ListenAddress: "[::1%lo]:8080"}, wantError: true},
		{name: "wildcard authority", options: Options{AllowedHosts: []string{"0.0.0.0:8080"}}, wantError: true},
		{name: "scheme", options: Options{AllowedHosts: []string{"http://varve.example:8080"}}, wantError: true},
		{name: "credentials", options: Options{AllowedHosts: []string{"user@varve.example:8080"}}, wantError: true},
		{name: "path", options: Options{AllowedHosts: []string{"varve.example:8080/"}}, wantError: true},
		{name: "query", options: Options{AllowedHosts: []string{"varve.example:8080?"}}, wantError: true},
		{name: "fragment", options: Options{AllowedHosts: []string{"varve.example:8080#"}}, wantError: true},
		{name: "control character", options: Options{AllowedHosts: []string{"varve.example:8080\n"}}, wantError: true},
		{name: "zero authority port", options: Options{AllowedHosts: []string{"varve.example:0"}}, wantError: true},
		{name: "empty authority port", options: Options{AllowedHosts: []string{"varve.example:"}}, wantError: true},
		{name: "unbracketed IPv6 authority", options: Options{AllowedHosts: []string{"::1:8080"}}, wantError: true},
		{name: "mapped IPv6 authority", options: Options{AllowedHosts: []string{"[::ffff:127.0.0.1]:8080"}}, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.options.Validate(); (err != nil) != test.wantError {
				t.Fatalf("Validate() = %v, want error = %v", err, test.wantError)
			}
		})
	}
}

func TestBrowserAuthorityNormalizesHostAndPort(t *testing.T) {
	listener := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 80}
	for _, test := range []struct {
		authority string
		want      string
	}{
		{want: "127.0.0.1"},
		{authority: "varve.example:80", want: "varve.example"},
		{authority: "[::1]:80", want: "[::1]"},
		{authority: "varve.example:8080", want: "varve.example:8080"},
		{authority: "VARVE.EXAMPLE:08080", want: "varve.example:8080"},
		{authority: "[0:0:0:0:0:0:0:1]:8080", want: "[::1]:8080"},
	} {
		options := Options{}
		if test.authority != "" {
			options.AllowedHosts = []string{test.authority}
		}
		if got := options.browserAuthority(listener); got != test.want {
			t.Errorf("authority %q = %q, want %q", test.authority, got, test.want)
		}
	}
}
