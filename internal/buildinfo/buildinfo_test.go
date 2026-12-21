// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package buildinfo

import (
	"os"
	"runtime/debug"
	"testing"
	"time"
)

// A settled build time is to the microsecond, whether the stamp, the
// commit or the executable's modification time gave it.
func TestSettledBuildTimeIsToTheMicrosecond(t *testing.T) {
	const given, want = "2026-12-01T10:00:00.123456789Z", "2026-12-01T10:00:00.123456000Z"

	if got := (Stamp{Date: given}).Settled(nil).Date; got != want {
		t.Errorf("stamped build time = %s, want %s", got, want)
	}
	committed := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.time", Value: given}}}
	if got := (Stamp{}).Settled(committed).Date; got != want {
		t.Errorf("committed build time = %s, want %s", got, want)
	}

	path, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := (Stamp{}).Settled(nil).Date, info.ModTime().UTC().Truncate(time.Microsecond).Format("2006-01-02T15:04:05.000000000Z"); got != want {
		t.Errorf("written build time = %s, want %s", got, want)
	}
}
