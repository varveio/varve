// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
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
// needs only the error, the command that was typed and the slug of a cloud
// account the error names.
func TestContractSteps(t *testing.T) {
	const notListable = "Varve cannot list this level of media: Azure does not give it in order"
	myDisk := `'/mnt/my disk'`
	if runtime.GOOS == "windows" {
		myDisk = `"/mnt/my disk"`
	}
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/cloud-accounts/ca_d6jc2u0fctc5g3p2m7k0": {ok(`{"id": "ca_d6jc2u0fctc5g3p2m7k0", "slug": "lab-aws", "provider": "aws"}`)},
	})
	client, err := apiclient.Remote(server.URL+"/api/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		protocol string
		operand  string // fxlink when empty
		command  *cobra.Command
		failure  *apierr.Error
		want     string
	}{
		{
			name:    "a cloud account in use by an unknown number of Buckets",
			command: commandAt(t, "cloud-account remove", nil),
			failure: apierr.New(apierr.CodeCloudAccountInUse, "in use", map[string]any{"cloud_account_id": "ca_d6jc2u0fctc5g3p2m7k0", "bucket_count": nil}),
			want: "error: Buckets belong to lab-aws\n" +
				"  to unlink one: varve storage edit BUCKET --remove-cloud-account\n",
		},
		{
			name:    "a folder that cannot be added",
			command: commandAt(t, "storage add", nil),
			failure: apierr.New(apierr.CodeInvalidRequest, `"filesystem.path" is not an existing folder, or is a symbolic link`, map[string]any{"field": "filesystem.path"}),
			want: "error: \"fxlink\" is not an existing folder, or is a symbolic link\n" +
				"  to add a folder: choose an existing folder that is not a symbolic link\n",
		},
		{
			name:    "a folder that cannot be added, of a name that may hold a credential",
			operand: "KEY:SECRET@bucket",
			command: commandAt(t, "storage add", nil),
			failure: apierr.New(apierr.CodeInvalidRequest, `"filesystem.path" is not an existing folder, or is a symbolic link`, map[string]any{"field": "filesystem.path"}),
			want: "error: \"[redacted]@bucket\" is not an existing folder, or is a symbolic link\n" +
				"  to add a folder: choose an existing folder that is not a symbolic link\n",
		},
		{
			name:     "a member storage add gives by a flag",
			protocol: "s3",
			command:  commandAt(t, "storage add", map[string]string{"s3-region": "us-east-1"}),
			failure:  apierr.New(apierr.CodeInvalidRequest, `"options.region" is in another AWS partition, where the name is another bucket`, map[string]any{"field": "options.region"}),
			want:     "error: --s3-region is in another AWS partition, where the name is another bucket\n",
		},
		{
			name:    "a member storage add with VARVE_MACHINE gives by a flag",
			command: commandAt(t, "storage add", map[string]string{"no-refresh": "true"}),
			failure: apierr.New(apierr.CodeInvalidRequest, `"refresh" is not taken by a Filesystem of another machine, which registers nothing when it is added`, map[string]any{"field": "refresh"}),
			want:    "error: --no-refresh is not taken by a Filesystem of another machine, which registers nothing when it is added\n",
		},
		{
			name:     "a GCS location without its type",
			protocol: "gcs",
			command:  commandAt(t, "storage add", map[string]string{"gcs-location": "us", "gcs-location-type": ""}),
			failure:  apierr.New(apierr.CodeInvalidRequest, `"pricing_settings.location_type" is needed with "pricing_settings.location": region, dual-region or multi-region`, map[string]any{"field": "pricing_settings.location_type"}),
			want:     "error: --gcs-location-type is needed with --gcs-location: region, dual-region or multi-region\n",
		},
		{
			name:     "a GCS location type without its location",
			protocol: "gcs",
			command:  commandAt(t, "storage add", map[string]string{"gcs-location-type": "region"}),
			failure:  apierr.New(apierr.CodeInvalidRequest, `"pricing_settings.location_type" needs "pricing_settings.location"`, map[string]any{"field": "pricing_settings.location_type"}),
			want:     "error: --gcs-location-type needs --gcs-location\n",
		},
		{
			name:     "a value that is the name of a member",
			protocol: "gcs",
			command:  commandAt(t, "storage add", map[string]string{"slug": "pricing_settings.location", "gcs-location": "us"}),
			failure:  apierr.New(apierr.CodeInvalidRequest, `"slug" "pricing_settings.location" is invalid`, map[string]any{"field": "slug"}),
			want:     "error: --slug \"pricing_settings.location\" is invalid\n",
		},
		{
			name:    "a folder storage edit moves to",
			command: commandAt(t, "storage edit", map[string]string{"path": "/mnt/work"}),
			failure: apierr.New(apierr.CodeInvalidRequest, `"filesystem.path" is reached through a symbolic link`, map[string]any{"field": "filesystem.path"}),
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
				"  no disk is mounted at /mnt/work/atlas\n",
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
		{
			name:    "a key of Varve's own",
			command: commandAt(t, "tag", nil),
			failure: apierr.New(apierr.CodeInvalidKey, "reserved key", map[string]any{"key": "varve.contents", "reason": "reserved"}),
			want: "error: \"varve.contents\" is one of Varve's own keys\n" +
				"  keys that begin varve. are set by Varve\n",
		},
		{
			name:    "storage ls cannot list",
			command: commandAt(t, "ls", nil),
			failure: apierr.New(apierr.Code(apiv1.ErrorCodeSTORAGENOTLISTABLE), notListable, map[string]any{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "protocol": "azure_blob"}),
			want:    "error: " + notListable + "\n  to read it from its inventory: leave out --live\n",
		},
		{
			name:    "storage refresh cannot list",
			command: commandAt(t, "refresh", nil),
			failure: apierr.New(apierr.Code(apiv1.ErrorCodeSTORAGENOTLISTABLE), notListable, map[string]any{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "protocol": "azure_blob"}),
			want:    "error: " + notListable + "\n",
		},
		{
			name:    "a path with metadata",
			command: commandAt(t, "unregister", nil),
			failure: apierr.New(apierr.CodePathHasMetadata, "the path has metadata", map[string]any{"path": "atlas", "description": true, "tag_keys": []any{"team", "project"}, "attribute_keys": []any{}}),
			want: "error: atlas has a description and 2 tags\n" +
				"  to unregister it and delete them: varve unregister atlas --force\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.command.ParseFlags([]string{cmp.Or(c.operand, "fxlink")}); err != nil {
				t.Fatal(err)
			}
			s := session{app: &app{host: thisHost()}, command: c.command, client: client, storageProtocol: c.protocol}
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
		{"patterns", "path-patterns"},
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

// TestPublicBucketWithoutARegion names the flag that gives the region of an
// unrecorded Bucket, which the server's message names as its own option.
func TestPublicBucketWithoutARegion(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage":               {ok(`{"items":[],"next_cursor":null,"total":0}`)},
		"GET /api/v1/public-bucket/entries": {refusal(http.StatusConflict, "STORAGE_UNREACHABLE", `{"uri":"s3://example-public","reason":"region_redirect"}`)},
	})
	runAgainst(t, server, "ls", "--anonymous", "s3://example-public/").check(t, commandRun{
		exit: 1,
		stderr: "error: S3 region discovery failed for s3://example-public\n" +
			"  to name its region: repeat the command with --s3-region REGION\n",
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
			bucket: `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "reader": "server", "protocol":"s3", "uri": "s3://archive", "options": {"region": "us-east1"}}`,
			host:   "s3.us-east1.amazonaws.com",
			want:   "error: archive cannot be reached: the host s3.us-east1.amazonaws.com was not found; its region or endpoint is likely wrong\n  to change its region: varve storage edit archive --s3-region REGION\n",
		},
		{
			name:   "endpoint",
			bucket: `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "reader": "server", "protocol":"s3", "uri": "s3://archive", "options": {"region": "lab", "endpoint_url": "https://minio.nonexistent.invalid:9000", "path_style": true}}`,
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
			s := session{app: &app{host: thisHost()}, command: commandAt(t, "ls", nil), client: client, storages: map[string]apiv1.Storage{}}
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
		results    = `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "results", "kind": "bucket", "reader": "server", "protocol": "gcs"}`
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
		if got.exit != 1 || got.stdout != "" || !sameJSON(t, got.stderr, mismatch) {
			t.Errorf("JSON = %+v, want the server's error %s", got, mismatch)
		}
	})
}

// TestNotRegisteredSteps prints PATH_NOT_REGISTERED for a path whose name
// holds [redacted] as typed, the server having redacted nothing, with the
// step to register it on a server that is not read-only; JSON, by -o or
// VARVE_OUTPUT, is the server's error.
func TestNotRegisteredSteps(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const body = `{"error":{"code":"PATH_NOT_REGISTERED","message":"atlas[redacted] is not registered in ` + id + `","details":{"storage_id":"` + id + `","path":"atlas[redacted]","nearest_registered_path":null},"request_id":null}}`
	routes := unnamedWorkRoutes(t)
	routes["GET /api/v1/storage/"+id+"/path"] = []standInAnswer{{http.StatusNotFound, body}}
	server, _ := serveRoutes(t, routes)

	for _, tc := range []struct {
		name, env string
		args      []string
	}{
		{"text", "", nil},
		{"-o json", "", []string{"-o", "json"}},
		{"VARVE_OUTPUT=json", "json", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VARVE_OUTPUT", tc.env)
			got := runAgainstOn(t, posixHost(), server, append([]string{"show", "file:///work/atlas[redacted]"}, tc.args...)...)
			if tc.name == "text" {
				got.check(t, commandRun{
					exit: 1,
					stderr: "error: devbox:/work/atlas[redacted] is not registered\n" +
						"  to register it: varve register 'devbox:/work/atlas[redacted]'\n",
				})
				return
			}
			if got.exit != 1 || got.stdout != "" || !sameJSON(t, got.stderr, body) {
				t.Errorf("show = %+v, want exit 1 and %s", got, body)
			}
		})
	}
}

// A request the stored totals of a large path do not answer is told to
// read what they hold, `varve du TARGET`, which answers it, and never to
// register a folder and count, which answers no filter or deeper tree.
// Where the refused request was that plain du already, the step is the
// count that replaces the figures, and none on a read-only server.
func TestNeedsFilesStepsLeadToAnAnswer(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	needsFiles := refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "`+id+`", "path": "big/", "reason": "detail_not_stored", "file_count": 200000000, "file_count_exact": true, "limit_files": 100000000}`)
	sentence := "error: archive:big/ holds more than 100,000,000 files, and its stored totals do not answer this: a filter, a deeper tree, the largest items and some orders need each file\n"
	for _, readOnly := range []bool{false, true} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":          {ok(bucket)},
			"GET /api/v1/storage/" + id:            {ok(bucket)},
			"GET /api/v1/storage/" + id + "/usage": {needsFiles},
			"GET /api/v1/record":                   {ok(fmt.Sprintf(`{"server": {"read_only": %t, "features": []}}`, readOnly))},
		})
		for _, args := range [][]string{{"-d", "2"}, {"-q", "ext:bam"}, {"-t", "area=work"}, {"--sort", "name"}} {
			runAgainst(t, server, append([]string{"du", "archive:big/"}, args...)...).check(t, commandRun{
				stderr: sentence + "  to see what its stored totals hold: varve du archive:big/\n",
				exit:   1,
			})
		}
		want := sentence
		if !readOnly {
			want += "  to store them again: varve inventory analyze archive\n"
		}
		runAgainst(t, server, "du", "archive:big/", "-o", "tsv").check(t, commandRun{stderr: want, exit: 1})
	}
}

// A large path while an imported listing of one prefix is in use, which no
// count reads: du says it in the server's words with no step, and show
// leaves its Cost line out with the warning, never advising a count.
func TestPrefixListingRefusalAdvisesNoCount(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	limited := refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "`+id+`", "path": "big/", "reason": "prefix_listing", "file_count": 200000000, "file_count_exact": true, "limit_files": 100000000}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":          {ok(bucket)},
		"GET /api/v1/storage/" + id:            {ok(bucket)},
		"GET /api/v1/storage/" + id + "/usage": {limited},
		"GET /api/v1/storage/" + id + "/path":  {ok(`{"storage_id": "` + id + `", "path": "big/", "registered_at": "2026-11-01T00:00:00Z", "updated_at": "2026-11-01T00:00:00Z", "registration_method": "manual", "tags": {}, "effective_tags": {}, "attributes": {}, "description": null, "observation": null}`)},
		"GET /api/v1/record":                   {ok(`{"server": {"read_only": false, "features": []}}`)},
	})
	runAgainst(t, server, "du", "archive:big/").check(t, commandRun{stderr: "error: the server's own words\n", exit: 1})
	shown := runAgainst(t, server, "show", "archive:big/")
	if strings.Contains(shown.stdout, "Cost") || !strings.Contains(shown.stderr, "the cost of archive:big/ could not be read: the server's own words") || strings.Contains(shown.stderr, "inventory analyze") {
		t.Errorf("show = %+v", shown)
	}
}

// hintLine is a step the CLI prints under an error, a warning or a note
// that names a varve command: "  to do this: varve …".
var hintLine = regexp.MustCompile(`(?m)^  [a-z][^:\n]*: (varve [^\n]*)$`)

// costStep is the step show's Cost line ends with where it has none:
// "Cost:  not known: …; run varve …".
var costStep = regexp.MustCompile(`(?m)^Cost: .*; run (varve [^\n]*)$`)

// TestEveryHintOfAUsageReadWorks runs du, ls --sort, show and find
// --group-by on a Bucket in each state that made them refuse or leave
// figures out, and every step they print that names a varve command,
// pasted as printed, under a message or at the end of show's Cost line:
// each step must succeed, and on a read-only server none may write. The
// states are those of an upgraded record whose inventory the record
// counts above the limit a count registers folders by, with and without
// stored totals counted, of a read above the limit of a request, and of
// a read-only server, which prints no step that writes; and, on a
// read-only server, of a folder of more folders than a read holds, not
// registered, and registered and counted.
//
// It opens a record through the local client: whether a step works is the
// server's answer to it, which a stand-in could only restate. The text of
// each refusal is held by the stand-in tests above and those of du and ls.
func TestEveryHintOfAUsageReadWorks(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	record := newTestRecord(t)
	home, connect := record.home, record.connect
	var limits service.ReadLimits
	openRead := func(ctx context.Context, home service.Home, version string) (server.Backend, func() error, error) {
		return service.OpenReadBackendWithLimits(ctx, home, version, limits)
	}
	openWrite := func(ctx context.Context, home service.Home, version string) (server.Backend, func() error, error) {
		return service.OpenBackendWithLimits(ctx, home, version, limits)
	}
	readRecord, writeRecord := connect(openRead), connect(openWrite)
	runOn := func(h host, args ...string) (int, string, string) {
		got := runConnectedOn(t, h, "", readRecord, writeRecord, args...)
		return got.exit, got.stdout, got.stderr
	}
	run := func(args ...string) (int, string, string) {
		return runOn(thisHost(), args...)
	}
	must := func(args ...string) string {
		t.Helper()
		status, stdout, stderr := run(args...)
		if status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, stderr)
		}
		return stdout
	}

	var added apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(must("storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "--no-live-listing", "-o", "json")), &added); err != nil {
		t.Fatal(err)
	}
	id, err := extid.Parse(added.Storage.ID)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := filepath.Abs("../swathtest/testdata/s3-classes")
	if err != nil {
		t.Fatal(err)
	}
	if err := useFixture(t.Context(), home, extid.StorageID{ID: id}, fixture); err != nil {
		t.Fatal(err)
	}
	must("register", "archive:mixed/", "--tag", "team=a")
	// later/ is registered after the imported listing, which lists
	// nothing there: find --group-by has no figure for it.
	must("register", "archive:later/", "--tag", "team=b", "--no-refresh")

	// The reads whose steps write come last, as a step that runs changes
	// the state the reads after it see.
	reads := [][]string{
		{"ls", "archive:", "--sort", "size"},
		{"ls", "archive:", "--sort", "files"},
		{"du", "archive:", "-d", "2"},
		{"du", "archive:", "-q", "ext:csv"},
		{"du", "archive:", "--sort", "name"},
		{"du", "archive:nope/"},
		{"du", "archive:", "-o", "tsv"},
		{"show", "archive:mixed/"},
		{"show", "archive:ia/"},
		{"show", "archive:later/"},
		{"find", "archive:", "--group-by", "team"},
		{"du", "archive:mixed/"},
		{"du", "archive:"},
	}
	// readOnly serves the record read-only, as varve serve --read-only
	// does, for the flags that read through it.
	readOnly := func() []string {
		t.Helper()
		backend, closeRecord, err := openRead(t.Context(), home, "test")
		if err != nil {
			t.Fatal(err)
		}
		backend.ReadOnly = true
		endpoint := httptest.NewServer(service.NewAPIHandler(backend))
		t.Cleanup(func() {
			endpoint.Close()
			_ = closeRecord()
		})
		return []string{"--endpoint", endpoint.URL}
	}
	// A step printed through a read-only server names that server
	// (--endpoint), which refuses any write with READ_ONLY. show's Cost
	// line ends with its step: "; run varve …".
	walkReads := func(state string, reads [][]string, flags ...string) {
		t.Helper()
		for _, args := range reads {
			_, stdout, stderr := run(append(slices.Clone(flags), args...)...)
			for _, hint := range append(hintLine.FindAllStringSubmatch(stderr, -1), costStep.FindAllStringSubmatch(stdout, -1)...) {
				words := strings.Fields(hint[1])[1:]
				for _, word := range words {
					if word == strings.ToUpper(word) && strings.Trim(word, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_") == "" {
						t.Errorf("%s: %v prints %q, which names %s, no value to paste", state, args, hint[1], word)
					}
				}
				if len(flags) > 0 && !slices.Contains(words, flags[len(flags)-1]) {
					t.Errorf("%s: %v prints %q, which does not name the read-only server it was printed through", state, args, hint[1])
				}
				status, _, out := run(words...)
				if strings.Contains(out, "READ_ONLY") || strings.Contains(out, "read-only") {
					t.Errorf("%s: %v prints %q, a step that writes, through a read-only server: %s", state, args, hint[1], out)
				} else if status != 0 {
					t.Errorf("%s: %v prints %q, which exits %d: %s", state, args, hint[1], status, out)
				}
			}
		}
	}

	walk := func(state string, flags ...string) {
		t.Helper()
		walkReads(state, reads, flags...)
	}

	// The record counts every path above the limit a count registers by,
	// and has no stored totals: each read is of a few objects.
	limits.ScanFileLimit = new(int64(1))
	walk("uncounted, read-only", readOnly()...)
	walk("uncounted")

	// A request reads less than the path holds: refused, on a read-only
	// server with no step that writes.
	limits.Usage = &explore.UsageLimits{Rows: 1, Folders: explore.UsageFolderLimit}
	walk("uncounted, read-only, above a read", readOnly()...)
	walk("uncounted, above a read")

	// Putting the inventory out of use and back clears the stored totals:
	// show's Cost line of a path above a read gives the count as its step,
	// which a step of the reads above ran first.
	var inUse apiv1.Storage
	if err := json.Unmarshal([]byte(must("storage", "show", "archive", "-o", "json")), &inUse); err != nil || inUse.InventoryID == nil {
		t.Fatalf("storage show: %v, %v", inUse.InventoryID, err)
	}
	must("storage", "edit", "archive", "--no-inventory")
	must("inventory", "use", string(*inUse.InventoryID))
	if _, stdout, _ := run("show", "archive:mixed/"); !costStep.MatchString(stdout) {
		t.Errorf("show archive:mixed/ prints no step on its Cost line for the walk to run: %s", stdout)
	}
	walkReads("uncounted again, above a read", [][]string{{"show", "archive:mixed/"}})

	must("inventory", "analyze", "archive")
	limits.Usage = nil
	walk("counted")
	limits.Usage = &explore.UsageLimits{Rows: 1, Folders: explore.UsageFolderLimit}
	walk("counted, above a read")
	walk("counted, read-only, above a read", readOnly()...)

	// A Bucket whose many/ and counted/ hold more folders than a read
	// holds, each of one object, counted/ registered and counted: on a
	// read-only server every step works, and no message advises what the
	// walk shows refused.
	limits = service.ReadLimits{}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := r.URL.Query().Get("prefix")
		fmt.Fprintf(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>fixture-bucket</Name><Prefix>%s</Prefix><IsTruncated>false</IsTruncated>`, prefix)
		for _, top := range []string{"counted", "many"} {
			for folder := range 300 {
				if key := fmt.Sprintf("%s/f%03d/x.dat", top, folder); strings.HasPrefix(key, prefix) {
					fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>2025-01-01T00:00:00Z</LastModified><ETag>"e"</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`, key, 1+folder*37%300)
				}
			}
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	t.Cleanup(provider.Close)
	must("storage", "add", "s3://fixture-bucket", "--slug", "wide", "--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style", "--anonymous")
	must("inventory", "create", "wide")
	must("register", "wide:counted/", "--no-refresh")
	must("inventory", "analyze", "wide")
	limits.Usage = &explore.UsageLimits{Rows: explore.UsageReadLimit, Folders: 20}

	// advice is what a refusal may advise in its sentence, with the read
	// that would show it works.
	advice := map[string]func(args []string) []string{
		"fewer levels": func(args []string) []string { return []string{"du", args[1], "--depth", "0"} },
		"ask by depth": func(args []string) []string { return []string{"du", args[1], "--depth", "1"} },
	}
	server := readOnly()
	readFolders := func(state string, terminal bool, reads [][]string, check func(args []string, status int, stderr string)) {
		t.Helper()
		h := thisHost()
		if terminal {
			// A step is pasted on the terminal it was printed on.
			h = terminalHost(100, 40)
		}
		for _, args := range reads {
			status, _, stderr := runOn(h, append(slices.Clone(server), args...)...)
			check(args, status, stderr)
			for _, hint := range hintLine.FindAllStringSubmatch(stderr, -1) {
				if status, _, out := runOn(h, strings.Fields(hint[1])[1:]...); status != 0 {
					t.Errorf("%s: %v prints %q, which exits %d: %s", state, args, hint[1], status, out)
				}
			}
			for words, read := range advice {
				if !strings.Contains(stderr, words) {
					continue
				}
				if status, _, out := runOn(h, append(slices.Clone(server), read(args)...)...); status != 0 {
					t.Errorf("%s: %v advises %q, and %v exits %d: %s", state, args, words, read(args), status, out)
				}
			}
		}
	}
	readFolders("more folders than a read holds, not registered, read-only", false, [][]string{
		{"du", "wide:many/"},
		{"du", "wide:many/", "-d", "0"},
		{"du", "wide:many/", "-d", "2"},
		{"du", "wide:many/", "-o", "tsv"},
		{"du", "wide:many/", "-o", "json"},
	}, func(args []string, status int, stderr string) {
		if answers := slices.Contains(args, "0"); answers != (status == 0) {
			t.Errorf("%v exits %d: %s", args, status, stderr)
		}
	})
	readFolders("more folders than a read holds, not registered, read-only, the largest view", true, [][]string{
		{"du", "wide:many/"},
	}, func(args []string, status int, stderr string) {
		if status == 0 || !strings.Contains(stderr, "has more folders than a read holds") {
			t.Errorf("%v on a terminal exits %d: %s", args, status, stderr)
		}
	})

	// Its stored totals name the 256 largest folders of counted/: what
	// they do not answer is refused for what it is.
	readFolders("more folders than a read holds, registered and counted, read-only", false, [][]string{
		{"du", "wide:counted/"},
		{"du", "wide:counted/", "--sort", "name"},
		{"du", "wide:counted/", "-d", "2"},
		{"du", "wide:counted/", "-o", "tsv"},
	}, func(args []string, status int, stderr string) {
		switch {
		case len(args) == 2 && status != 0:
			t.Errorf("%v exits %d: %s", args, status, stderr)
		case slices.Contains(args, "name") && (status == 0 || !strings.Contains(stderr, "has more folders than a read holds")):
			t.Errorf("%v exits %d, and does not say it has more folders than a read holds: %s", args, status, stderr)
		}
	})
	readFolders("more folders than a read holds, registered and counted, read-only, the largest view", true, [][]string{
		{"du", "wide:counted/"},
	}, func(args []string, status int, stderr string) {
		if status != 0 || !strings.Contains(stderr, "note: 44 more folders hold 44 files") {
			t.Errorf("%v on a terminal exits %d: %s", args, status, stderr)
		}
	})
}
