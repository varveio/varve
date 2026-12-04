// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
)

// TestSingleRecordTSVAdmission checks the exact single-record TSV output
// with and without --no-header.
func TestSingleRecordTSVAdmission(t *testing.T) {
	for _, test := range []struct {
		name string
		want string
	}{
		{"header", "slug\nwork\n"},
		{"no-header", "work\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var a app
			root := &cobra.Command{Use: "varve"}
			command := &cobra.Command{Use: "one", RunE: func(command *cobra.Command, _ []string) error {
				if err := a.prepare(command); err != nil {
					return err
				}
				var output bytes.Buffer
				columns := []column[string]{
					textColumn("SLUG", "slug", everywhere, func(s string) string { return s }, func(s string) any { return s }),
				}
				if err := writeOneTSV(&a, &output, columns, "work"); err != nil {
					return err
				}
				if got := output.String(); got != test.want {
					t.Errorf("TSV = %q, want %q", got, test.want)
				}
				return nil
			}}
			root.AddCommand(command)
			a.flags.add(root)
			setSingleRecordTSV(command)
			args := []string{"one", "-o", "tsv"}
			if test.name == "no-header" {
				args = append(args, "--no-header")
			}
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
