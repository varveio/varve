// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import "testing"

func TestWindowsMountRepresentatives(t *testing.T) {
	const volume = "\\\\?\\Volume{11111111-1111-1111-1111-111111111111}\\"
	drive := windowsMount{point: "D:\\", volume: volume, kind: KindLocal}
	invalidDrive := windowsMount{point: "1:\\", volume: volume, kind: KindLocal}
	folder := windowsMount{point: "C:\\Data", volume: volume, kind: KindLocal}

	for _, tc := range []struct {
		name  string
		table []windowsMount
		want  string
	}{
		{"folder first", []windowsMount{folder, drive}, drive.point},
		{"drive first", []windowsMount{drive, folder}, drive.point},
		{"folder only", []windowsMount{folder}, folder.point},
		{"non-letter drive", []windowsMount{folder, invalidDrive}, folder.point},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := windowsMountRepresentatives(tc.table)[volume]; got != tc.want {
				t.Fatalf("volume representative = %q, want %q", got, tc.want)
			}
		})
	}
}
