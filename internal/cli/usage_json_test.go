// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

// Before a command is known, VARVE_OUTPUT=json prints the mistake as the
// error object, as -o json does (api/v1/spec/cli/errors.md).
func TestUsageBeforeCommandUnderVarveOutputJSON(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "json")

	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"root", []string{"bogus"}, `{"error": {"code": "INVALID_REQUEST", "message": "unknown command \"bogus\"", "details": {}, "request_id": null}}`},
		{"group", []string{"storage", "bogus"}, `{"error": {"code": "INVALID_REQUEST", "message": "unknown command \"bogus\"", "details": {}, "request_id": null}}`},
		{"data word", []string{"rm", "x"}, `{"error": {"code": "NOT_A_DATA_TOOL", "message": "varve has no command that deletes data: it keeps a record of where data is", "details": {"word": "rm"}, "request_id": null}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, exit := runCommand(t, tt.args)
			if exit != exitUsage || stdout != "" {
				t.Fatalf("exit %d, stdout %q; want exit 2 and no stdout", exit, stdout)
			}
			if !sameJSON(t, stderr, tt.want) {
				t.Errorf("stderr = %q, want %s", stderr, tt.want)
			}
		})
	}
}

// An explicit -o table keeps the text a person reads.
func TestUsageBeforeCommandOutputTableOverridesVarveOutput(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "json")

	stdout, stderr, exit := runCommand(t, []string{"-o", "table", "bogus"})
	want := "error: unknown command \"bogus\"\n  see: varve --help\n"
	if exit != exitUsage || stdout != "" || stderr != want {
		t.Errorf("exit %d, stdout %q, stderr %q; want exit 2, no stdout, stderr %q", exit, stdout, stderr, want)
	}
}
