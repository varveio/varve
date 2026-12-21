// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package buildinfo settles what an executable knows of its own build,
// for varve version and for the server's build in getRecord.
package buildinfo

import (
	"os"
	"runtime/debug"
	"time"

	"github.com/varveio/varve/internal/wire"
)

// DevelopmentVersion matches the unstamped version in cmd/varve/main.go.
const DevelopmentVersion = "0.4.0-dev"

// Stamp identifies the executable built by the release target. Date is
// when it was built, as a wire timestamp once the stamp is settled.
type Stamp struct {
	Version string
	Commit  string
	Date    string
}

// ModuleVersion is the version Go recorded for an unstamped build, such as
// one made by go install, and the stamped version otherwise. A build that
// stamps its commit stamps its version too, the development one included.
func (s Stamp) ModuleVersion(info *debug.BuildInfo) string {
	if (s.Version == "" || s.Version == DevelopmentVersion) &&
		(s.Commit == "" || s.Commit == "unknown") &&
		info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}

	return s.Version
}

// Settled fills what a build left unknown from info, what the Go toolchain
// recorded, which is nil when the executable holds none. It writes the
// build time as a wire timestamp: the time given when it is an RFC 3339
// instant, else the commit's time, else the time the executable was
// written.
func (s Stamp) Settled(info *debug.BuildInfo) Stamp {
	var commit, committed string
	if info != nil {
		s.Version = s.ModuleVersion(info)
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				commit = setting.Value
			case "vcs.time":
				committed = setting.Value
			}
		}
	}
	if (s.Commit == "" || s.Commit == "unknown") && commit != "" {
		s.Commit = commit
	}

	for _, candidate := range []string{s.Date, committed} {
		if at, err := time.Parse(time.RFC3339Nano, candidate); err == nil {
			s.Date = wireText(at)
			return s
		}
	}
	if path, err := os.Executable(); err == nil {
		if info, err := os.Stat(path); err == nil {
			s.Date = wireText(info.ModTime())
		}
	}

	return s
}

// wireText is at as an answer gives an instant: cut to the microsecond, as
// storage.Instant cuts every instant Varve answers.
func wireText(at time.Time) string {
	at = at.UTC().Truncate(time.Microsecond)
	text, err := wire.Time{Time: at}.MarshalText()
	if err != nil {
		return at.UTC().Format(time.RFC3339Nano)
	}

	return string(text)
}
