// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

func TestPlainHTTPEndpointNote(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := func(t *testing.T, args ...string) (string, string) {
		t.Helper()
		stdout, stderr, status := noteSession(t, home)(args...)
		if status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, stderr)
		}
		return stdout, stderr
	}

	const note = "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n" +
		"  endpoint: http://minio.lab.example:9000\n"
	add := []string{"storage", "add", "s3://example-archive", "--slug", "archive-http", "--s3-region", "us-east-1", "--endpoint-url", "http://minio.lab.example:9000", "--s3-path-style", "--no-live-listing"}

	stdout, stderr := run(t, add...)
	details, _ := run(t, "storage", "show", "archive-http")
	if stdout != "Added Bucket archive-http\n"+details || stderr != note+registrationNote("archive-http") {
		t.Errorf("storage add http: stdout %q, stderr %q", stdout, stderr)
	}

	stdout, stderr = run(t, add...)
	if stdout != "Bucket archive-http is already added\n"+details || stderr != note {
		t.Errorf("storage add http again: stdout %q, stderr %q", stdout, stderr)
	}

	stdout, stderr = run(t, "storage", "show", "archive-http")
	if !bytes.Contains([]byte(stdout), []byte("http://minio.lab.example:9000")) || stderr != note {
		t.Errorf("storage show http: stdout %q, stderr %q", stdout, stderr)
	}

	if _, stderr = run(t, "storage", "show", "archive-http", "-o", "json"); stderr != "" {
		t.Errorf("storage show http -o json: stderr %q", stderr)
	}
	if _, stderr = run(t, append(add[:len(add):len(add)], "-o", "json")...); stderr != "" {
		t.Errorf("storage add http -o json: stderr %q", stderr)
	}

	stdout, stderr = run(t, "storage", "add", "s3://example-archive", "--slug", "archive-https", "--s3-region", "us-east-1", "--endpoint-url", "https://minio.lab.example:9000", "--s3-path-style", "--no-live-listing")
	details, _ = run(t, "storage", "show", "archive-https")
	if stdout != "Added Bucket archive-https\n"+details || stderr != registrationNote("archive-https") {
		t.Errorf("storage add https: stdout %q, stderr %q", stdout, stderr)
	}
	if _, stderr = run(t, "storage", "show", "archive-https"); stderr != "" {
		t.Errorf("storage show https: stderr %q", stderr)
	}
}

// registrationNote adapts TestStorageAddNudgesTowardPathRegistration's
// expected suffix to the v1 command names and stderr.
func registrationNote(slug string) string {
	return "note: no paths registered yet\n" +
		"  to take an inventory: varve inventory create " + slug + "\n" +
		"  to register a path: varve register <" + slug + ":PATH>\n"
}

// TestPlainHTTPEndpointNoteOnCredentialedUse reads a Bucket at an http
// endpoint, a loopback handler that refuses every request with 403, with
// fixture credentials: a command prints the note when it sent a request
// that carries them, once in a run of varve, and never when it asked the
// Bucket nothing, sent no credentials, or wrote json. A second Bucket at
// the same endpoint is answered 400 InvalidArgument, a failed provider
// request rather than an unreachable Bucket, and gets the note as well.
func TestPlainHTTPEndpointNoteOnCredentialedUse(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_ACCESS_KEY_ID", "note-test-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "note-test-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	home := service.Home(filepath.Join(t.TempDir(), "home"))

	// The handler counts the unsigned requests, and the signed ones by the
	// access key they carry, which check sets for each command: a request
	// that the command before canceled can reach the handler after that
	// command has returned.
	var unsigned atomic.Int64
	var signedMutex sync.Mutex
	signedBy := map[string]int64{}
	refusing := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if authorization := request.Header.Get("Authorization"); authorization == "" {
			unsigned.Add(1)
		} else {
			_, credential, _ := strings.Cut(authorization, "Credential=")
			key, _, _ := strings.Cut(credential, "/")
			signedMutex.Lock()
			signedBy[key]++
			signedMutex.Unlock()
		}
		if strings.HasPrefix(request.URL.Path, "/example-invalid") {
			writer.WriteHeader(http.StatusBadRequest)
			io.WriteString(writer, `<Error><Code>InvalidArgument</Code><Message>invalid</Message></Error>`)
			return
		}
		writer.WriteHeader(http.StatusForbidden)
		io.WriteString(writer, `<Error><Code>AccessDenied</Code><Message>denied</Message></Error>`)
	}))
	t.Cleanup(refusing.Close)
	note := "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n" +
		"  endpoint: " + refusing.URL + "\n"

	if _, stderr, status := noteSession(t, home)("storage", "add", "s3://example-archive", "--slug", "archive-http", "--s3-region", "us-east-1", "--endpoint-url", refusing.URL, "--s3-path-style", "--live-listing"); status != 0 {
		t.Fatalf("storage add exited %d: %s", status, stderr)
	}
	if _, stderr, status := noteSession(t, home)("storage", "add", "s3://example-invalid", "--slug", "invalid-http", "--s3-region", "us-east-1", "--endpoint-url", refusing.URL, "--s3-path-style", "--live-listing"); status != 0 {
		t.Fatalf("storage add exited %d: %s", status, stderr)
	}

	// check runs args in run, with an access key of its own, and compares
	// what it wrote on standard error and sent the handler: sends is
	// nothing, unsigned or signed.
	checks := 0
	check := func(run func(...string) (string, string, int), wantNote bool, sends string, args ...string) {
		t.Helper()
		checks++
		key := fmt.Sprintf("note-test-key-%d", checks)
		t.Setenv("AWS_ACCESS_KEY_ID", key)
		unsignedBefore := unsigned.Load()
		_, stderr, _ := run(args...)

		notes := strings.Count(stderr, note)
		if wantNote && notes != 1 || !wantNote && strings.Contains(stderr, "unencrypted") {
			t.Errorf("%v: stderr %q, want the note: %t", args, stderr, wantNote)
		}
		signedMutex.Lock()
		sentSigned := signedBy[key]
		signedMutex.Unlock()
		sent := unsigned.Load() - unsignedBefore + sentSigned
		switch {
		case sends == "nothing" && sent != 0,
			sends == "unsigned" && (sent == 0 || sentSigned != 0),
			sends == "signed" && sentSigned == 0:
			t.Errorf("%v: the handler saw %d requests, %d of them signed; want %s", args, sent, sentSigned, sends)
		}
	}

	run := noteSession(t, home)
	check(run, true, "signed", "du", "archive-http:")
	check(run, false, "nothing", "paths", "archive-http:")
	check(run, false, "nothing", "paths", "--nearest", "archive-http:")
	check(run, false, "signed", "ls", "archive-http:")
	check(run, false, "signed", "ls", "--live", "archive-http:atlas/", "-o", "json")
	check(noteSession(t, home), true, "signed", "ls", "--live", "archive-http:atlas/", "-o", "table")
	check(run, false, "signed", "ls", "--live", "archive-http:atlas/")
	check(run, false, "signed", "inventory", "create", "archive-http")

	run = noteSession(t, home)
	check(run, false, "nothing", "register", "archive-http:atlas/", "--no-refresh")
	check(run, true, "signed", "refresh", "archive-http:atlas/")

	check(noteSession(t, home), true, "signed", "refresh", "archive-http:")
	check(noteSession(t, home), true, "signed", "register", "archive-http:other/")
	check(noteSession(t, home), true, "signed", "tag", "archive-http:third/", "team=atlas")
	check(noteSession(t, home), true, "signed", "inventory", "create", "archive-http")

	check(noteSession(t, home), true, "signed", "ls", "--live", "invalid-http:atlas/", "-o", "table")
	check(noteSession(t, home), false, "nothing", "register", "invalid-http:atlas/", "--no-refresh")
	check(noteSession(t, home), true, "signed", "refresh", "invalid-http:atlas/")

	// The anonymous commands come last, and the refresh last of them. An
	// unsigned request carries no key to count it by, and the probe that a
	// refresh canceled can reach the handler after the refresh has
	// returned: no other window may follow it.
	check(noteSession(t, home), false, "unsigned", "ls", "--live", "--anonymous", "archive-http:atlas/", "-o", "table")
	check(noteSession(t, home), false, "unsigned", "inventory", "create", "archive-http", "--anonymous")
	check(noteSession(t, home), false, "unsigned", "refresh", "archive-http:atlas/", "--anonymous")
}

// noteSession is one run of varve over the record at home: a root command
// that runs one command after another, as a session does, and returns
// each one's stdout, stderr and exit status.
func noteSession(t *testing.T, home service.Home) func(args ...string) (string, string, int) {
	connect := func(open func(context.Context, service.Home, string) (server.Backend, func() error, error)) cli.Connect {
		return func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			backend, closeRecord, err := open(ctx, home, "test")
			if err != nil {
				return nil, nil, err
			}
			client, err := apiclient.Local(service.NewAPIHandler(backend))
			if err != nil {
				return nil, nil, errors.Join(err, closeRecord())
			}
			return client, closeRecord, nil
		}
	}
	var stdout, stderr bytes.Buffer
	root := cli.New(connect(service.OpenReadBackend), connect(service.OpenBackend), &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})

	return func(args ...string) (string, string, int) {
		stdout.Reset()
		stderr.Reset()
		status := cli.Run(t.Context(), root, args)
		return stdout.String(), stderr.String(), status
	}
}

func TestStorageAddLookupReceipts(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "lookup-fixture-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "lookup-fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if r.Header.Values("Authorization") != nil {
				t.Error("anonymous region lookup sent an Authorization header")
			}
			w.Header().Set("X-Amz-Bucket-Region", "eu-west-1")
		case http.MethodGet:
			_, _ = io.WriteString(w, `{"name":"results","location":"US","locationType":"multi-region"}`)
		default:
			t.Errorf("unexpected provider request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	t.Setenv("STORAGE_EMULATOR_HOST", provider.URL)

	for _, tc := range []struct {
		slug, address, stated, lookedUp string
		settings                        []string
	}{
		{"archive", "s3://archive", "Region:               us-east-1", "Region:               eu-west-1",
			[]string{"--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style", "--anonymous"}},
		{"results", "gs://results", "Location:             eu (multi-region)", "Location:             us (multi-region)",
			[]string{"--gcs-location", "eu", "--gcs-location-type", "multi-region"}},
		{"media", "az://mediastore/media", "", "", nil},
	} {
		t.Run(tc.slug, func(t *testing.T) {
			for _, lookup := range []bool{false, true} {
				run := noteSession(t, service.Home(filepath.Join(t.TempDir(), "home")))
				args := append([]string{"storage", "add", tc.address}, tc.settings...)
				wantPlacement := tc.stated
				wantNote := strings.Replace(registrationNote(tc.slug), "to take an inventory: varve inventory create "+tc.slug, "to list this folder live: varve ls "+tc.slug+": --live", 1)
				if lookup {
					args = append(args, "--lookup-location")
					wantPlacement = tc.lookedUp
				}
				add, stderr, status := run(args...)
				t.Logf("%v\n%s%s", args, add, stderr)
				if status != 0 || stderr != wantNote || !strings.Contains(add, wantPlacement) {
					t.Errorf("add exit = %d, placement wanted %q, stderr = %q, want %q", status, wantPlacement, stderr, wantNote)
				}
				if skipped := strings.Contains(add, "Location lookup skipped\n"); skipped != (lookup && tc.slug == "media") {
					t.Errorf("add skipped receipt = %t, want %t", skipped, lookup && tc.slug == "media")
				}

				show, stderr, status := run("storage", "show", tc.slug)
				t.Logf("storage show %s\n%s%s", tc.slug, show, stderr)
				if status != 0 || stderr != "" || !strings.Contains(show, wantPlacement) {
					t.Errorf("show exit = %d, placement wanted %q, stderr = %q", status, wantPlacement, stderr)
				}
			}
		})
	}
}
