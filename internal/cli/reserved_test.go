// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

func TestDataWord(t *testing.T) {
	for _, tc := range []struct {
		args string
		want string
	}{
		{"--no-color mv old new", "error: varve does not move data at this time: it keeps a record of where data is\n  move it with a tool such as aws s3 mv, gsutil mv, rclone or rsync, then point the record at the new place: varve relink SRC DST\n"},
		{"cat", "error: varve does not read file contents: it keeps a record of where data is\n  read the file with a tool of your own; to see what the record has of a registered path: varve show TARGET\n"},
		{"rm -rf old", "error: varve has no command that deletes data: it keeps a record of where data is\n  to take a path out of the record, which deletes nothing in storage: varve unregister TARGET\n"},
		{"delete --help", "error: varve has no command that deletes data: it keeps a record of where data is\n  to take a path out of the record, which deletes nothing in storage: varve unregister TARGET\n"},
		{"add /mnt/work/atlas --slug work", "error: varve has no command add: a disk or a bucket is added by storage add, and a path in it by register\n  to add a disk or a bucket: varve storage add PATH|URI; to register a path in it: varve register TARGET\n"},
		{"help add", "error: varve has no command add: a disk or a bucket is added by storage add, and a path in it by register\n  to add a disk or a bucket: varve storage add PATH|URI; to register a path in it: varve register TARGET\n"},
		{"help cat", "error: varve does not read file contents: it keeps a record of where data is\n  read the file with a tool of your own; to see what the record has of a registered path: varve show TARGET\n"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			stdout, stderr, exit := runCommand(t, strings.Fields(tc.args))
			if stdout != "" || stderr != tc.want || exit != 2 {
				t.Fatalf("stdout %q, stderr %q, exit %d; want empty stdout, stderr %q, exit 2", stdout, stderr, exit, tc.want)
			}
		})
	}
}

func TestDataWordJSON(t *testing.T) {
	const want = `{"error":{"code":"NOT_A_DATA_TOOL","message":"varve does not download data at this time: it keeps a record of where data is","details":{"word":"get"},"request_id":null}}`
	for _, args := range []string{"-o json get", "get -o json"} {
		stdout, stderr, exit := runCommand(t, strings.Fields(args))
		if stdout != "" || !sameJSON(t, stderr, want) || exit != 2 {
			t.Errorf("%s: stdout %q, stderr %q, exit %d", args, stdout, stderr, exit)
		}
	}
}
