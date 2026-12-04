// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	swath "github.com/varveio/swath/command"
)

func TestResumeMatchesCommandLine(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "entry"), []byte("entry"), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "inventory")
	if _, err := swath.List(ctx, swath.ListOptions{Source: source, Output: output}); err != nil {
		t.Fatal(err)
	}

	report := filepath.Join(dir, "resume.json")
	wantCode := swath.Main(ctx, "varve", []string{"resume", output, "--report", report}, io.Discard, os.Stderr)
	if wantCode != 0 {
		t.Fatalf("command-line resume exit code = %d, want 0", wantCode)
	}

	want := readResumeReport(t, report)
	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}

	var lines bytes.Buffer
	code := RunListing(ctx, Listing{Resume: true, Output: output, Report: report}, &lines, io.Discard)
	if code != wantCode {
		t.Fatalf("typed resume exit code = %d, command-line exit code = %d", code, wantCode)
	}
	end, err := readEnd(&lines, true)
	if err != nil || !end.ByCommandLine || end.Result.ExitCode != wantCode {
		t.Fatalf("typed resume end = (%+v, %v), want report-based settlement with exit code %d", end, err, wantCode)
	}

	got := readResumeReport(t, report)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("typed resume report = %v, command-line report = %v", got, want)
	}
}

func readResumeReport(t *testing.T, path string) map[string]any {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report map[string]any
	if err := json.Unmarshal(content, &report); err != nil {
		t.Fatal(err)
	}
	// These fields describe the identity and timing of this invocation.
	delete(report, "attempt")
	delete(report, "timings")
	return report
}
