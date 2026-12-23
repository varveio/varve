// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathlist

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestRunFilesAreReadOnlyAsSmallRegularFiles puts in a run folder, in
// place of the report, progress sample and manifest a listing child
// writes, a link to a well-formed file, a named pipe that nothing writes
// to, and a well-formed file larger than is read of it. Each read fails
// at once, and none reads what the link names or waits on the pipe.
func TestRunFilesAreReadOnlyAsSmallRegularFiles(t *testing.T) {
	report := `{"outcome":{"class":"ok"}}`
	progress := `{"state":"listing","rows_fetched":1}`
	manifest := `{"parts":[]}`
	reads := []struct {
		kind    string
		name    string
		content string
		limit   int
		read    func(folder string) error
	}{
		{"report", "inv.1.report.json", report, reportLimit, func(folder string) error {
			_, err := ReadReport(filepath.Join(folder, "inv.1.report.json"))
			return err
		}},
		{"progress", filepath.Join(swathWorkspace, progressName), progress, progressLimit, func(folder string) error {
			_, err := ReadProgress(folder)
			return err
		}},
		{"manifest", manifestName, manifest, manifestLimit, func(folder string) error {
			_, err := ReadManifest(t.Context(), folder, ListedSource{Kind: "s3", Container: "b"}, nil)
			return err
		}},
	}
	for _, read := range reads {
		for _, replace := range []struct {
			name string
			put  func(t *testing.T, path, content string, limit int)
		}{
			{"a link", func(t *testing.T, path, content string, _ int) {
				writeFile(t, path+".real", content)
				if err := os.Symlink(filepath.Base(path)+".real", path); err != nil {
					t.Fatal(err)
				}
			}},
			{"a named pipe", func(t *testing.T, path, _ string, _ int) {
				if err := unix.Mkfifo(path, 0o600); err != nil {
					t.Fatal(err)
				}
			}},
			{"a file too large", func(t *testing.T, path, content string, limit int) {
				writeFile(t, path, content+strings.Repeat(" ", limit))
			}},
		} {
			t.Run(read.kind+" as "+replace.name, func(t *testing.T) {
				folder := t.TempDir()
				if err := os.MkdirAll(filepath.Join(folder, swathWorkspace), 0o700); err != nil {
					t.Fatal(err)
				}
				replace.put(t, filepath.Join(folder, read.name), read.content, read.limit)

				done := make(chan error, 1)
				go func() { done <- read.read(folder) }()
				select {
				case err := <-done:
					if err == nil {
						t.Fatal("the read succeeded, want an error")
					}
				case <-time.After(waitLimit):
					t.Fatalf("the read did not return within %s", waitLimit)
				}
			})
		}
	}
}
