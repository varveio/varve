// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

// commandAt is the command at path under a root named varve, with the
// flags given set as typed.
func commandAt(t *testing.T, path string, flags map[string]string) *cobra.Command {
	t.Helper()
	parent := &cobra.Command{Use: "varve"}
	var command *cobra.Command
	for _, name := range strings.Fields(path) {
		command = &cobra.Command{Use: name}
		parent.AddCommand(command)
		parent = command
	}
	for name, value := range flags {
		command.Flags().String(name, "", "")
		if err := command.Flags().Set(name, value); err != nil {
			t.Fatal(err)
		}
	}

	return command
}

func describedText(t *testing.T, s *session, failure *apierr.Error) string {
	t.Helper()
	var stderr strings.Builder
	message := s.describe(t.Context(), failure)
	writeMessage(&stderr, "error", message.sentence, message.steps)

	return stderr.String()
}

// TestContractSteps prints each sentence and step of the errors table that
// needs only the error and the command that was typed.
func TestContractSteps(t *testing.T) {
	myDisk := `'/mnt/my disk'`
	if runtime.GOOS == "windows" {
		myDisk = `"/mnt/my disk"`
	}
	cases := []struct {
		name     string
		provider apiv1.StorageProtocol
		command  *cobra.Command
		failure  *apierr.Error
		want     string
	}{
		{
			name:    "a folder that cannot be added",
			command: commandAt(t, "storage add", nil),
			failure: apierr.New(apierr.CodeInvalidRequest, `"settings.path" is not an existing folder, or is a symbolic link`, map[string]any{"field": "settings.path"}),
			want: "error: \"fxlink\" is not an existing folder, or is a symbolic link\n" +
				"  to add a folder: choose an existing folder that is not a symbolic link\n",
		},
		{
			name:     "a member storage add gives by a flag",
			provider: apiv1.StorageProtocolS3,
			command:  commandAt(t, "storage add", map[string]string{"s3-region": "us-east-1"}),
			failure:  apierr.New(apierr.CodeInvalidRequest, `"settings.region" is in another AWS partition, where the name is another bucket`, map[string]any{"field": "settings.region"}),
			want:     "error: --s3-region is in another AWS partition, where the name is another bucket\n",
		},
		{
			name:     "a GCS location without its type",
			provider: apiv1.StorageProtocolGcs,
			command:  commandAt(t, "storage add", map[string]string{"gcs-location": "us", "gcs-location-type": ""}),
			failure:  apierr.New(apierr.CodeInvalidRequest, `"settings.location_type" is needed with "settings.location": region, dual-region or multi-region`, map[string]any{"field": "settings.location_type"}),
			want:     "error: --gcs-location-type is needed with --gcs-location: region, dual-region or multi-region\n",
		},
		{
			name:     "a GCS location type without its location",
			provider: apiv1.StorageProtocolGcs,
			command:  commandAt(t, "storage add", map[string]string{"gcs-location-type": "region"}),
			failure:  apierr.New(apierr.CodeInvalidRequest, `"settings.location_type" needs "settings.location"`, map[string]any{"field": "settings.location_type"}),
			want:     "error: --gcs-location-type needs --gcs-location\n",
		},
		{
			name:     "a value that is the name of a member",
			provider: apiv1.StorageProtocolGcs,
			command:  commandAt(t, "storage add", map[string]string{"slug": "settings.location", "gcs-location": "us"}),
			failure:  apierr.New(apierr.CodeInvalidRequest, `"slug" "settings.location" is invalid`, map[string]any{"field": "slug"}),
			want:     "error: --slug \"settings.location\" is invalid\n",
		},
		{
			name:    "a folder storage edit moves to",
			command: commandAt(t, "storage edit", map[string]string{"path": "/mnt/work"}),
			failure: apierr.New(apierr.CodeInvalidRequest, `"settings.path" is reached through a symbolic link`, map[string]any{"field": "settings.path"}),
			want:    "error: --path is reached through a symbolic link\n",
		},
		{
			name:    "a body too long from register -f",
			command: commandAt(t, "register", map[string]string{"file": "paths.json"}),
			failure: apierr.New(apierr.CodeInvalidRequest, "the body is longer than 1048576 bytes", map[string]any{"limit_bytes": 1048576.0}),
			want: "error: the body is longer than 1048576 bytes\n" +
				"  to register them all: give the paths in several files, each under 1 MiB\n",
		},
		{
			name:    "a folder below the mount top",
			command: commandAt(t, "storage add", map[string]string{"mount-only": "true"}),
			failure: apierr.New(apierr.CodeNotAMount, "not a mount", map[string]any{"path": "/mnt/work/atlas", "mount_path": "/mnt/work"}),
			want: "error: /mnt/work/atlas is not the top of a mount; its disk is mounted at /mnt/work\n" +
				"  to add that disk and register the folder: leave out --mount-only\n",
		},
		{
			name:    "a disk recorded at another path",
			command: commandAt(t, "storage add", nil),
			failure: apierr.New(apierr.CodeMarkerConflict, "the marker /mnt/my disk/.varveio-fs names the Filesystem archive, which is recorded at /mnt/archive", map[string]any{
				"reason":     "recorded_elsewhere",
				"found_path": "/mnt/my disk",
				"slug":       "archive",
			}),
			want: "error: the marker /mnt/my disk/.varveio-fs names the Filesystem archive, which is recorded at /mnt/archive\n" +
				"  if this is that disk, move it: varve storage edit archive --path " + myDisk + "\n",
		},
		{
			name:    "a fault in varve",
			command: commandAt(t, "ls", nil),
			failure: apierr.New(apierr.CodeInternal, "something broke", nil),
			want:    "error: something broke\n  this is a fault in varve; --verbose shows the request\n  report it with varve version output at https://github.com/varveio/varve/issues\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.command.ParseFlags([]string{"fxlink"}); err != nil {
				t.Fatal(err)
			}
			s := session{command: c.command, storageProvider: c.provider}
			if got := describedText(t, &s, c.failure); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestBucketAccessDenied(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const signed = "access was denied or credentials were unavailable. Check the bucket policy and the credentials available to the Varve server (or the command when no server is used)."
	const anonymous = "anonymous listing was denied, so check that this bucket allows public listing."
	for _, tc := range []struct {
		command string
		route   string
	}{
		{"ls", "entries"},
		{"du", "usage"},
		{"summary", "path-patterns"},
	} {
		for _, mode := range []struct {
			name            string
			bucketAnonymous bool
			flags           []string
			want            string
		}{
			{"signed", false, nil, signed},
			{"anonymous Bucket", true, nil, anonymous},
			{"signed --live", false, []string{"--live"}, signed},
			{"anonymous Bucket --live", true, []string{"--live"}, anonymous},
		} {
			t.Run(tc.command+"/"+mode.name, func(t *testing.T) {
				bucket := strings.TrimSuffix(standInArchive, "}") + `,"live_listing":true,"anonymous":` + strconv.FormatBool(mode.bucketAnonymous) + "}"
				server, _ := serveRoutes(t, map[string][]standInAnswer{
					"GET /api/v1/storage/archive":                {ok(bucket)},
					"GET /api/v1/storage/" + id + "/" + tc.route: {refusal(http.StatusConflict, "STORAGE_UNREACHABLE", `{"storage_id":"`+id+`","reason":"access_denied"}`)},
				})
				args := append([]string{tc.command, "archive:"}, mode.flags...)
				runAgainst(t, server, args...).check(t, commandRun{
					exit:   1,
					stderr: "error: archive cannot be reached: " + mode.want + "\n",
				})
			})
		}
	}

	t.Run("anonymous request", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":            {ok(standInArchive)},
			"GET /api/v1/storage/" + id + "/entries": {refusal(http.StatusConflict, "STORAGE_UNREACHABLE", `{"storage_id":"`+id+`","reason":"access_denied"}`)},
		})
		runAgainst(t, server, "ls", "archive:", "--live", "--anonymous").check(t, commandRun{
			exit:   1,
			stderr: "error: archive cannot be reached: " + anonymous + "\n",
		})
	})
}

func TestStorageAddLookupAccessDenied(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const signed = "access was denied or credentials were unavailable. Check the bucket policy and the credentials available to the Varve server (or the command when no server is used)."
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"signed S3", []string{"s3://archive", "--s3-region", "us-east-1"}, signed},
		{"anonymous S3", []string{"s3://archive", "--s3-region", "us-east-1", "--anonymous"}, "anonymous listing was denied, so check that this bucket allows public listing."},
		{"anonymous GCS", []string{"gs://archive", "--anonymous"}, "anonymous listing was denied, so check that this bucket allows public listing."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"POST /api/v1/storage": {refusal(http.StatusConflict, "STORAGE_UNREACHABLE", `{"storage_id":"`+id+`","reason":"access_denied"}`)},
			})
			args := append([]string{"storage", "add", "--lookup-location"}, tc.args...)
			runAgainst(t, server, args...).check(t, commandRun{
				exit:   1,
				stderr: "error: " + id + " cannot be reached: " + tc.want + "\n",
			})
			if got := stand.queries("GET /api/v1/storage/" + id); len(got) != 0 {
				t.Errorf("refused lookup caused %d getStorage requests, want 0", len(got))
			}
		})
	}
}

// TestHostNotFound names the Bucket's host that did not resolve and the
// setting to change: the region of an S3 Bucket without an endpoint, and
// for one with an endpoint a step that is no command.
func TestHostNotFound(t *testing.T) {
	cases := []struct {
		name   string
		bucket string
		host   string
		want   string
	}{
		{
			name:   "region",
			bucket: `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "protocol":"s3", "settings": {"bucket": "archive", "region": "us-east1", "endpoint_url": null, "path_style": false, "profile": null}}`,
			host:   "s3.us-east1.amazonaws.com",
			want:   "error: archive cannot be reached: the host s3.us-east1.amazonaws.com was not found; its region or endpoint is likely wrong\n  to change its region: varve storage edit archive --s3-region REGION\n",
		},
		{
			name:   "endpoint",
			bucket: `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "protocol":"s3", "settings": {"bucket": "archive", "region": "lab", "endpoint_url": "https://minio.nonexistent.invalid:9000", "path_style": true, "profile": null}}`,
			host:   "minio.nonexistent.invalid",
			want:   "error: archive cannot be reached: the host minio.nonexistent.invalid was not found; its endpoint is likely wrong\n  to use another endpoint: add the Bucket again with --endpoint-url\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg": {ok(c.bucket)},
			})
			client, err := apiclient.Remote(server.URL+"/api/v1", nil)
			if err != nil {
				t.Fatal(err)
			}
			s := session{command: commandAt(t, "ls", nil), client: client, storages: map[string]apiv1.Storage{}}
			failure := apierr.New(apierr.CodeStorageUnreachable, "the Bucket cannot be reached", map[string]any{
				"storage_id": "bk_d6jc2u0fctc5g3p2m7hg",
				"reason":     "host_not_found",
				"host":       c.host,
			})

			if got := describedText(t, &s, failure); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestEndpointSteps prints the step for an endpoint given with the API
// path, and tells a refused token from one never sent.
func TestEndpointSteps(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_TOKEN_FILE", "")
	t.Setenv("VARVE_TOKEN", "")

	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {refusal(http.StatusUnauthorized, "UNAUTHORIZED", `{}`)},
	})
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("an-old-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("the API path in the endpoint", func(t *testing.T) {
		endpoint := server.URL + "/api/v1"
		stdout, stderr, exit := runCommand(t, []string{"storage", "list", "--endpoint", endpoint})
		commandRun{stdout, stderr, exit}.check(t, commandRun{
			stderr: "error: the server at " + endpoint + " has no such operation; it may be another version of varve\n" +
				"  give the server's base address without /api/v1: Varve adds the API path\n",
			exit: 1,
		})
	})
	t.Run("no token sent", func(t *testing.T) {
		runAgainst(t, server, "storage", "list").check(t, commandRun{
			stderr: "error: the server at " + server.URL + " needs a token\n" +
				"  to give it: --token-file FILE, or VARVE_TOKEN_FILE\n",
			exit: 1,
		})
	})
	t.Run("a token refused", func(t *testing.T) {
		runAgainst(t, server, "storage", "list", "--token-file", tokenFile).check(t, commandRun{
			stderr: "error: the server at " + server.URL + " requires a valid token\n" +
				"  to supply its current token: --token-file FILE\n",
			exit: 1,
		})
	})
	t.Run("a token refused after its file went", func(t *testing.T) {
		vanishing := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(vanishing, []byte("an-old-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var received atomic.Bool
		refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received.Store(r.Header.Get("Authorization") == "Bearer an-old-token")
			_ = os.Remove(vanishing)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, refusal(http.StatusUnauthorized, "UNAUTHORIZED", `{}`).body)
		}))
		t.Cleanup(refusing.Close)

		runAgainst(t, refusing, "storage", "list", "--token-file", vanishing).check(t, commandRun{
			stderr: "error: the server at " + refusing.URL + " requires a valid token\n" +
				"  to supply its current token: --token-file FILE\n",
			exit: 1,
		})
		if !received.Load() {
			t.Error("the server did not receive the token")
		}
	})
	t.Run("a socket whose path ends in api/v1", func(t *testing.T) {
		skipUnixEndpoint(t)
		folder := filepath.Join(testtemp.SocketDirectory(t), "api")
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		socket := filepath.Join(folder, "v1")
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		local := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, refusal(http.StatusNotFound, "NOT_FOUND", `{}`).body)
		})}
		go func() { _ = local.Serve(listener) }()
		t.Cleanup(func() { _ = local.Close() })

		endpoint := "unix://" + socket
		stdout, stderr, exit := runCommand(t, []string{"storage", "list", "--endpoint", endpoint})
		commandRun{stdout, stderr, exit}.check(t, commandRun{
			stderr: "error: the server at " + endpoint + " has no such operation; it may be another version of varve\n",
			exit:   1,
		})
	})
}

// TestCloudAccountOfAnotherProvider names the account a Bucket needs, for
// storage add and storage edit, from the providers the command resolved
// for its request: a later lookup of the account or the Bucket would fail.
// It keeps the server's error in JSON and for an account of the Bucket's
// own provider.
func TestCloudAccountOfAnotherProvider(t *testing.T) {
	const (
		awsAccount = `{"id": "ca_d6jc2u0fctc5g3p2m7k0", "slug": "lab-aws", "provider": "aws", "account_id": "123456789012"}`
		gcpAccount = `{"id": "ca_d6jc2u0fctc5g3p2m7kg", "slug": "lab-gcp", "provider": "gcp", "account_id": "lab-project"}`
		results    = `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "results", "kind": "bucket", "protocol": "gcs"}`
		mismatch   = `{"error": {"code": "INVALID_REQUEST", "message": "\"cloud_account_id\" a gcs bucket takes a gcp cloud account, and this one is aws", "details": {"field": "cloud_account_id"}, "request_id": null}}`
		want       = "error: this Google Cloud Storage bucket needs a Google Cloud account\n" +
			"  to link it: choose an account for the same provider\n"
	)
	unavailable := refusal(http.StatusServiceUnavailable, "UNAVAILABLE", `{}`)
	serve := func(t *testing.T) *httptest.Server {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/cloud-accounts/lab-aws": {ok(awsAccount), unavailable},
			"GET /api/v1/cloud-accounts/lab-gcp": {ok(gcpAccount), unavailable},
			"GET /api/v1/storage/results":        {ok(results), unavailable},
			"POST /api/v1/storage":               {{http.StatusBadRequest, mismatch}},
			"PATCH /api/v1/storage/results":      {{http.StatusBadRequest, mismatch}},
		})
		return server
	}

	t.Run("add", func(t *testing.T) {
		runAgainst(t, serve(t), "storage", "add", "gs://example-results", "--cloud-account", "lab-aws").check(t, commandRun{stderr: want, exit: 1})
	})
	t.Run("edit", func(t *testing.T) {
		runAgainst(t, serve(t), "storage", "edit", "results", "--cloud-account", "lab-aws").check(t, commandRun{stderr: want, exit: 1})
	})
	t.Run("an account of the Bucket's provider", func(t *testing.T) {
		runAgainst(t, serve(t), "storage", "add", "gs://example-results", "--cloud-account", "lab-gcp").check(t, commandRun{
			stderr: `error: --cloud-account a gcs bucket takes a gcp cloud account, and this one is aws` + "\n",
			exit:   1,
		})
	})
	t.Run("JSON is the server's error", func(t *testing.T) {
		got := runAgainst(t, serve(t), "storage", "add", "gs://example-results", "--cloud-account", "lab-aws", "-o", "json")
		if got.exit != 1 || !strings.Contains(got.stderr, `a gcs bucket takes a gcp cloud account`) {
			t.Errorf("JSON = %+v, want the server's error", got)
		}
	})
}
