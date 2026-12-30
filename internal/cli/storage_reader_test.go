// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
)

// TestStorageReaderFlags checks the reader storage add and storage edit send,
// and the one storage show and storage list print. An unknown reader, and one
// for a disk, are usage errors before any write.
func TestStorageReaderFlags(t *testing.T) {
	bucket := func(reader string) string {
		return strings.Replace(standInArchive, `"reader": "server"`, `"reader": "`+reader+`"`, 1)
	}
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage":          {{http.StatusCreated, `{"created":true,"storage":` + bucket("client") + `}`}},
		"GET /api/v1/storage/archive":   {ok(bucket("client"))},
		"PATCH /api/v1/storage/archive": {ok(bucket("server"))},
		"GET /api/v1/storage":           {ok(`{"items":[` + bucket("server") + `],"next_cursor":null,"total":1}`)},
	})

	if added := runAgainst(t, server, "storage", "add", "s3://example-archive", "--slug", "archive", "--s3-region", "us-east-1", "--reader", "client"); added.exit != 0 || !strings.Contains(added.stdout, "\nReader:               client\n") {
		t.Errorf("storage add --reader client = %+v, want the line Reader: client", added)
	}
	if shown := runAgainst(t, server, "storage", "show", "archive"); shown.exit != 0 || !strings.Contains(shown.stdout, "\nReader:               client\n") {
		t.Errorf("storage show = %+v, want the line Reader: client", shown)
	}
	runAgainst(t, server, "storage", "edit", "archive", "--reader", "server").check(t, commandRun{stdout: "Updated archive\n"})
	runAgainst(t, server, "storage", "list", "-o", "tsv", "--fields", "slug,reader", "--no-header").check(t, commandRun{stdout: "archive\tserver\n"})

	for _, args := range [][]string{
		{"storage", "add", "s3://other", "--s3-region", "us-east-1", "--reader", "machine:lab"},
		{"storage", "edit", "archive", "--reader", "here"},
		{"storage", "add", t.TempDir(), "--reader", "client"},
	} {
		if run := runAgainst(t, server, args...); run.exit != exitUsage {
			t.Errorf("%v = %+v, want a mistake of the command line", args, run)
		}
	}
	sameWrites(t, stand,
		`POST /api/v1/storage {"options":{"region":"us-east-1"},"reader":"client","slug":"archive","uri":"s3://example-archive"}`,
		`PATCH /api/v1/storage/archive {"reader":"server"}`,
	)
}

// TestServeDefaultBucketReader starts varve serve with the reader a Bucket
// added without one takes, server unless the flag says client. An unknown one
// is refused before anything is served.
func TestServeDefaultBucketReader(t *testing.T) {
	for _, test := range []struct {
		args []string
		exit int
		want string
	}{
		{[]string{"serve"}, 0, "server"},
		{[]string{"serve", "--default-bucket-reader", "client"}, 0, "client"},
		{[]string{"serve", "--default-bucket-reader", "server"}, 0, "server"},
		{[]string{"serve", "--default-bucket-reader", "machine:lab"}, 2, ""},
	} {
		var got *ServeOptions
		serve := func(_ context.Context, options ServeOptions) error {
			got = &options
			return nil
		}
		var stdout, stderr bytes.Buffer
		root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{Serve: serve})
		if exit := Run(t.Context(), root, test.args); exit != test.exit {
			t.Errorf("%v: exit %d, stderr %q, want %d", test.args, exit, stderr.String(), test.exit)
		}
		switch {
		case test.want == "" && got != nil:
			t.Errorf("%v served with %+v", test.args, *got)
		case test.want != "" && (got == nil || got.DefaultBucketReader != test.want):
			t.Errorf("%v served with %+v, want the default reader %s", test.args, got, test.want)
		}
	}
}

// TestServeAllowImportFrom starts varve serve with each form of the prefix
// under which clients may name a listing. Any other is refused before anything
// is served.
func TestServeAllowImportFrom(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string // The prefix served with, when it is taken.
		exit int
	}{
		{[]string{"serve"}, "", 0},
		{[]string{"serve", "--allow-import-from", "s3://example-inventories"}, "s3://example-inventories", 0},
		{[]string{"serve", "--allow-import-from", "gs://example-inventories/a/b"}, "gs://example-inventories/a/b", 0},
		{[]string{"serve", "--allow-import-from", "az://account/container/a/"}, "az://account/container/a/", 0},
		{[]string{"serve", "--allow-import-from", "bq://my-project.insights_ds"}, "bq://my-project.insights_ds", 0},
		{[]string{"serve", "--allow-import-from", "bq://my-project"}, "bq://my-project", 0},
		{[]string{"serve", "--allow-import-from", "bq://"}, "", 2},
		{[]string{"serve", "--allow-import-from", "az://account"}, "", 2},
		{[]string{"serve", "--allow-import-from", "/data/listings"}, "", 2},
		{[]string{"serve", "--allow-import-from", "https://example.com/listings"}, "", 2},
		{[]string{"serve", "--allow-import-from", ""}, "", 2},
		{[]string{"serve", "--allow-import-from", "s3://example-inventories/?X-Amz-Signature=sentinel"}, "", 2},
		{[]string{"serve", "--allow-import-from", "s3://example-inventories", "--read-only"}, "", 2},
	} {
		var got *ServeOptions
		serve := func(_ context.Context, options ServeOptions) error {
			got = &options
			return nil
		}
		var stdout, stderr bytes.Buffer
		root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{Serve: serve})
		if exit := Run(t.Context(), root, test.args); exit != test.exit || strings.Contains(stderr.String(), "sentinel") {
			t.Errorf("%v: exit %d, stderr %q, want %d", test.args, exit, stderr.String(), test.exit)
		}
		if served := got != nil; served != (test.exit == 0) || served && got.AllowImportFrom != test.want {
			t.Errorf("%v served with %+v, want the prefix %q", test.args, got, test.want)
		}
	}
}
