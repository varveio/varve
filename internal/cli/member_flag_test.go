// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/service"
)

// TestRefusedMemberNamedAsFlag runs commands the server refuses for one
// member against a real record: the text names the flag that gave the
// member, and JSON keeps the member as the server named it.
func TestRefusedMemberNamedAsFlag(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	home := service.Home(filepath.Join(t.TempDir(), "home"))

	for _, tc := range []struct {
		name   string
		args   []string
		stderr string
		member string
	}{
		{
			name:   "a quoted member",
			args:   []string{"inventory", "import", "media", "/data/listings/media", "--expected-digest", "bad"},
			stderr: "error: --expected-digest is not sha256: and 64 lowercase hexadecimal digits\n",
			member: `"\"expected_manifest_digest\" is not sha256:`,
		},
		{
			name:   "a member the server leaves unquoted",
			args:   []string{"cloud-account", "add", "Lab AWS", "--provider", "aws", "--account-id", "1234"},
			stderr: "error: --account-id is not this provider's: an AWS account ID is 12 digits\n",
			member: `"provider_account_id is not this provider's:`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, exit := noteSession(t, home)(tc.args...)
			if stdout != "" || stderr != tc.stderr || exit != 1 {
				t.Errorf("stdout %q, stderr %q, exit %d; want stderr %q, exit 1", stdout, stderr, exit, tc.stderr)
			}

			_, stderr, exit = noteSession(t, home)(append(tc.args, "-o", "json")...)
			if exit != 1 || !strings.Contains(stderr, tc.member) {
				t.Errorf("JSON stderr %q, exit %d; want the member as the server named it", stderr, exit)
			}
		})
	}
}

// TestRefusedMemberWordNotFlag sends a refusal whose first word is a
// member's name used as a plain word, not as the member: the text keeps
// the server's message.
func TestRefusedMemberWordNotFlag(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error": {"code": "INVALID_REQUEST", "message": "anonymous access is disabled", "details": {"field": "anonymous"}, "request_id": null}}`))
	}))
	t.Cleanup(refusing.Close)
	t.Setenv("VARVE_ENDPOINT", refusing.URL)
	t.Setenv("VARVE_OUTPUT", "")
	home := service.Home(filepath.Join(t.TempDir(), "home"))

	stdout, stderr, exit := noteSession(t, home)("storage", "add", "s3://example-public", "--s3-region", "us-east-1", "--anonymous")
	if want := "error: anonymous access is disabled\n"; stdout != "" || stderr != want || exit != 1 {
		t.Errorf("stdout %q, stderr %q, exit %d; want stderr %q, exit 1", stdout, stderr, exit, want)
	}
}
