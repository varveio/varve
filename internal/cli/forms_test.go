// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/testtemp"
)

// A KEY=JSON value is one JSON value, with nothing after it.
func TestKeyJSONRefusesWhatFollowsTheValue(t *testing.T) {
	for _, input := range []string{"seed=1]", "seed=1}", "seed=1 2", `seed="a" "b"`} {
		if _, _, err := parseKeyJSON(input); err != errForm {
			t.Errorf("%s: got %v, want errForm", input, err)
		}
	}
}

// KEY=VALUE splits at the first "=": the key is not empty, and the value
// may be, or may hold another "=".
func TestKeyValueForm(t *testing.T) {
	for _, test := range []struct {
		input, key, value string
		err               error
	}{
		{"team=core", "team", "core", nil},
		{"team=", "team", "", nil},
		{"team=a=b", "team", "a=b", nil},
		{"=core", "", "", errForm},
		{"=", "", "", errForm},
		{"team", "", "", errForm},
		{"", "", "", errForm},
	} {
		if key, value, err := parseKeyValue(test.input); key != test.key || value != test.value || err != test.err {
			t.Errorf("%q: got %q, %q, %v; want %q, %q, %v", test.input, key, value, err, test.key, test.value, test.err)
		}
	}
}

// TestRefusedValueRedacted checks that a refused flag value or operand
// that is a URI with a secret is printed as displayWord prints it, in each
// mistake that names the value, and never as typed.
func TestRefusedValueRedacted(t *testing.T) {
	const secret = "s3://u:SECRET@b"
	cases := []struct {
		args    []string
		mistake string
	}{
		{[]string{"find", "--min-size", secret}, `--min-size needs SIZE, got "s3://[redacted]@b"`},
		{[]string{"ls", "-o", secret}, `varve ls has no -o s3://[redacted]@b`},
		{[]string{"tag", "work:", secret + "="}, `tag "s3://[redacted]@b" needs a value`},
		{[]string{"edit", "work:", "--tag", secret + "="}, `tag "s3://[redacted]@b" needs a value`},
		{[]string{"register", "work:", "--tag", secret + "="}, `tag "s3://[redacted]@b" needs a value`},
		{[]string{"storage", "add", "s3://b", "--tag", secret + "="}, `tag "s3://[redacted]@b" needs a value`},
		{[]string{"storage", "edit", "work", "--tag", secret + "="}, `tag "s3://[redacted]@b" needs a value`},
		{[]string{"machine", "add", "lab", "--tag", secret + "="}, `tag "s3://[redacted]@b" needs a value`},
		{[]string{"machine", "edit", "lab", "--tag", secret + "="}, `tag "s3://[redacted]@b" needs a value`},
		{[]string{"cloud-account", "add", "lab", "--provider", "aws", "--tag", secret + "="}, `tag "s3://[redacted]@b" needs a value`},
		{[]string{"cloud-account", "edit", "lab", "--tag", secret + "="}, `tag "s3://[redacted]@b" needs a value`},
		{[]string{"tag", "work:", secret}, `varve tag needs KEY=VALUE, got "s3://[redacted]@b"`},
		{[]string{"storage", "add", "s3://b", "--s3-region", secret}, `--s3-region needs an AWS region such as us-east-1, got "s3://[redacted]@b"`},
		{[]string{"register", "work:", "-f", secret}, `s3://[redacted]@b: it cannot be read`},
		{[]string{"register", "work:", "--no-refresh=" + secret}, `invalid argument "s3://[redacted]@b" for "--no-refresh" flag: must be true or false`},
		{[]string{"serve", "--verbose=" + secret}, `invalid argument "s3://[redacted]@b" for "-v, --verbose" flag: must be true or false`},
		{[]string{"serve", secret}, `varve serve takes 0 operands, got 1`},
		{[]string{"ui", secret}, `varve ui takes 0 operands, got 1`},
	}

	for _, c := range cases {
		t.Run(strings.Join(c.args[:len(c.args)-1], " "), func(t *testing.T) {
			server, stand := serveRoutes(t, nil)
			got := runAgainst(t, server, c.args...)
			if got.exit != 2 || !strings.HasPrefix(got.stderr, "error: "+c.mistake+"\n") {
				t.Errorf("got %+v, want exit 2 and error: %s", got, c.mistake)
			}
			if strings.Contains(got.stderr, "SECRET") {
				t.Errorf("stderr %q holds the secret", got.stderr)
			}
			if len(stand.sent) != 0 {
				t.Errorf("sent %v, want no request", stand.sent)
			}
		})
	}
}

// TestFlagValueNotUTF8 checks that a value of a metadata flag that is not
// UTF-8 is refused for its form, as `--NAME needs FORM, got "VALUE"`,
// before any request: JSON would change it on the wire.
func TestFlagValueNotUTF8(t *testing.T) {
	server, stand := serveRoutes(t, nil)
	for _, tc := range []struct{ command, flag, form, value string }{
		{"edit", "description", "TEXT", "a\x9bb"},
		{"register", "description", "TEXT", "a\x9bb"},
		{"edit", "tag", "KEY=VALUE", "team=a\x9bb"},
		{"register", "tag", "KEY=VALUE", "te\x9bam=a"},
		{"edit", "remove-tag", "KEY", "te\x9bam"},
		{"edit", "attr", "KEY=VALUE", "k=a\x9bb"},
		{"register", "attr", "KEY=VALUE", "k=a\x9bb"},
		{"edit", "attr-json", "KEY=JSON", "j=\"a\x9bb\""},
		{"register", "attr-json", "KEY=JSON", "j=\"a\x9bb\""},
		{"edit", "remove-attr", "KEY[=VALUE]", "k\x9b"},
	} {
		t.Run(tc.command+"/"+tc.flag, func(t *testing.T) {
			runAgainst(t, server, tc.command, "work:a", "--"+tc.flag, tc.value).check(t, commandRun{
				stderr: fmt.Sprintf("error: --%s needs %s, got %q\n  see: varve %s --help\n", tc.flag, tc.form, tc.value, tc.command),
				exit:   exitUsage,
			})
		})
	}
	if len(stand.sent) != 0 {
		t.Errorf("sent %d requests, want none", len(stand.sent))
	}
}

// TestEndpointSocketNotUTF8 checks that an --endpoint of unix:// whose
// path is not UTF-8, a name this machine opens, is not refused for its
// form: the command reaches the server listening there.
func TestEndpointSocketNotUTF8(t *testing.T) {
	skipUnixEndpoint(t)
	socket := filepath.Join(testtemp.SocketDirectory(t), "\xff.sock")
	listener, err := net.Listen("unix", socket)
	if errors.Is(err, syscall.EILSEQ) {
		t.Skipf("filesystem refused the non-UTF-8 socket name: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}

	var received atomic.Bool
	local := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		received.Store(true)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(refusal(http.StatusNotFound, "NOT_FOUND", `{}`).body))
	})}
	go func() { _ = local.Serve(listener) }()
	t.Cleanup(func() { _ = local.Close() })

	_, stderr, exit := runCommand(t, []string{"storage", "list", "--endpoint", "unix://" + socket})
	if !received.Load() {
		t.Errorf("exit %d, stderr %q: the server received no request", exit, stderr)
	}
}

func TestRegistrationTimeSupportsDayDurations(t *testing.T) {
	now := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		value string
		want  time.Time
	}{
		{value: "7d", want: now.Add(-7 * 24 * time.Hour)},
		{value: "1d12h", want: now.Add(-36 * time.Hour)},
		{value: "1h30m", want: now.Add(-90 * time.Minute)},
		{value: "1m30s", want: now.Add(-90 * time.Second)},
		{value: "0d30s1m30s", want: now.Add(-2 * time.Minute)},
	} {
		t.Run(test.value, func(t *testing.T) {
			got, err := parseTime(now, test.value)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Equal(test.want) {
				t.Fatalf("parseTime(%s) = %s, want %s", test.value, got, test.want)
			}
		})
	}

	for _, value := range []string{"0s0h", "1h+30m", "1h30mgarbage", "106751d24h", "9223372037s1m"} {
		if _, err := parseDuration(value); err == nil {
			t.Errorf("parseDuration(%q) accepted an invalid duration", value)
		}
	}
}
