// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestParseFirmlinkFileReadsBothColumnsStrictly(t *testing.T) {
	firmlinks, err := ParseFirmlinkFile("/Users\tUsers\n/usr/local\tusr/local\n\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []Firmlink{{Source: "/Users", Target: "Users"}, {Source: "/usr/local", Target: "usr/local"}}
	if !reflect.DeepEqual(firmlinks, want) {
		t.Fatalf("firmlinks = %v, want %v", firmlinks, want)
	}

	for _, text := range []string{"/Users", "Users\tUsers", "/Users\t/Users", "/Users\tUsers/", "/a/../b\tx", "/\tx", "/Users\tUsers\n/Users\tOther", "/Users\tUsers\textra"} {
		var failure *FirmlinkError
		if _, err := ParseFirmlinkFile(text); !errors.As(err, &failure) || failure.Conflict {
			t.Errorf("ParseFirmlinkFile(%q) = %v, want an inspection failure", text, err)
		}
	}
}

// directories is a fake machine: each spelling's lookup.
type directories map[string]DirectoryLookup

func (found directories) lookup(firmlink Firmlink) (DirectoryLookup, DirectoryLookup) {
	return found[firmlink.Source], found["data:"+firmlink.Target]
}

func directory(inode uint64, volume string) DirectoryLookup {
	return DirectoryLookup{Device: 1, Inode: inode, Volume: volume}
}

func TestVerifyFirmlinksKeepsOneDirectoryOnTheDataVolume(t *testing.T) {
	found := directories{
		"/Users":             directory(10, "data"),
		"data:Users":         directory(10, "data"),
		"/usr/local":         directory(20, "data"),
		"data:usr/local":     directory(20, "data"),
		"/Volumes":           directory(30, "backup"),
		"data:Volumes":       directory(31, "data"),
		"/AppleInternal":     {Absent: true},
		"data:AppleInternal": {Absent: true},
		"/opt":               directory(40, "other"),
		"data:opt":           directory(40, "other"),
	}
	firmlinks := []Firmlink{
		{Source: "/usr/local", Target: "usr/local"},
		{Source: "/Users", Target: "Users"},
		{Source: "/Volumes", Target: "Volumes"},
		{Source: "/AppleInternal", Target: "AppleInternal"},
		{Source: "/opt", Target: "opt"},
	}

	kept, err := VerifyFirmlinks(firmlinks, "data", found.lookup)
	if err != nil {
		t.Fatal(err)
	}
	want := []Firmlink{{Source: "/Users", Target: "Users"}, {Source: "/usr/local", Target: "usr/local"}}
	if !reflect.DeepEqual(kept, want) {
		t.Fatalf("kept = %v, want %v: a volume over /Volumes, an absent path and a directory off the Data volume are left out", kept, want)
	}
}

func TestVerifyFirmlinksRefusesAMismatchAKeptPairHides(t *testing.T) {
	found := directories{
		"/a":       directory(10, "data"),
		"data:a":   directory(10, "data"),
		"/a/b":     directory(11, "other"),
		"data:a/b": directory(12, "data"),
	}
	_, err := VerifyFirmlinks([]Firmlink{{Source: "/a", Target: "a"}, {Source: "/a/b", Target: "a/b"}}, "data", found.lookup)
	var failure *FirmlinkError
	if !errors.As(err, &failure) || !failure.Conflict || failure.MachinePath != "/a/b" {
		t.Fatalf("err = %v, want a conflict naming /a/b", err)
	}
}

func TestVerifyFirmlinksRefusesPairsThatDisagree(t *testing.T) {
	found := directories{
		"/a":       directory(10, "data"),
		"data:a":   directory(10, "data"),
		"/a/b":     directory(11, "data"),
		"data:x/b": directory(11, "data"),
	}
	_, err := VerifyFirmlinks([]Firmlink{{Source: "/a", Target: "a"}, {Source: "/a/b", Target: "x/b"}}, "data", found.lookup)
	var failure *FirmlinkError
	if !errors.As(err, &failure) || !failure.Conflict {
		t.Fatalf("err = %v, want a conflict", err)
	}
}

func TestVerifyFirmlinksRefusesALookupThatFailed(t *testing.T) {
	found := directories{
		"/Users":     {Err: syscall.EACCES},
		"data:Users": directory(10, "data"),
	}
	_, err := VerifyFirmlinks([]Firmlink{{Source: "/Users", Target: "Users"}}, "data", found.lookup)
	var failure *FirmlinkError
	if !errors.As(err, &failure) || failure.Conflict || !errors.Is(err, syscall.EACCES) {
		t.Fatalf("err = %v, want an inspection failure", err)
	}
}

func TestBootDataVolumeNeedsASealedRoot(t *testing.T) {
	split := []Volume{
		{Point: "/", Flags: VolumeFlags{Root: true, ReadOnly: true}},
		{Point: "/System/Volumes/Data", ID: "1000005:1a", Flags: VolumeFlags{Data: true}},
		{Point: "/Volumes/Backup"},
	}
	if got := bootDataVolume(split); got != (DataVolume{Point: "/System/Volumes/Data", ID: "1000005:1a"}) {
		t.Fatalf("bootDataVolume = %+v, want the Data volume", got)
	}
	if got := bootDataVolume(split[1:]); got != (DataVolume{}) {
		t.Fatalf("without a volume at /, bootDataVolume = %+v, want none", got)
	}
	if got := bootDataVolume([]Volume{{Point: "/", Flags: VolumeFlags{Root: true}}}); got != (DataVolume{}) {
		t.Fatalf("without a Data volume, bootDataVolume = %+v, want none", got)
	}
}

func TestOnlyTheListedDataVolumeIsVerifiedAgainst(t *testing.T) {
	listed := DataVolume{Point: "/System/Volumes/Data", ID: "1000005:1a"}
	if err := confirmDataVolume(listed, listed.Point, listed.ID); err != nil {
		t.Fatalf("the listed volume: %v", err)
	}
	for _, opened := range []DataVolume{{Point: listed.Point, ID: "1000009:1a"}, {Point: "/", ID: listed.ID}} {
		var failure *FirmlinkError
		if err := confirmDataVolume(listed, opened.Point, opened.ID); !errors.As(err, &failure) || failure.Conflict {
			t.Errorf("opened %+v: err = %v, want an inspection failure", opened, err)
		}
	}
	if err := confirmDataVolume(DataVolume{Point: listed.Point}, listed.Point, ""); err == nil {
		t.Error("a volume listed without an ID was verified against")
	}
}

// TestTheCapturedMacHasABootGroupOfEveryFirmlink reads the real Mac's mount
// table and firmlinks file: its Data volume is found, the file parses, and
// with every spelling one directory every pair is kept.
func TestTheCapturedMacHasABootGroupOfEveryFirmlink(t *testing.T) {
	data, err := os.ReadFile("testdata/getfsstat.macos.json")
	if err != nil {
		t.Fatal(err)
	}
	var capture macCapture
	if err := json.Unmarshal(data, &capture); err != nil {
		t.Fatal(err)
	}
	var table []Volume
	for _, item := range capture.Mounts {
		table = append(table, Volume{Point: item.On, Flags: VolumeFlags{Root: slices.Contains(item.Flags, "ROOTFS"), Data: item.ExtRootDataVol}})
	}
	if got := bootDataVolume(table); got.Point != "/System/Volumes/Data" {
		t.Fatalf("bootDataVolume = %+v, want /System/Volumes/Data", got)
	}

	firmlinks, err := ParseFirmlinkFile(strings.Join(capture.Firmlinks, "\n") + "\n")
	if err != nil || len(firmlinks) != len(capture.Firmlinks) {
		t.Fatalf("ParseFirmlinkFile = (%d, %v), want all %d", len(firmlinks), err, len(capture.Firmlinks))
	}
	inode := map[string]uint64{}
	everyOne := func(firmlink Firmlink) (DirectoryLookup, DirectoryLookup) {
		if inode[firmlink.Target] == 0 {
			inode[firmlink.Target] = uint64(len(inode) + 1)
		}
		found := directory(inode[firmlink.Target], "data")
		return found, found
	}
	kept, err := VerifyFirmlinks(firmlinks, "data", everyOne)
	if err != nil || len(kept) != len(firmlinks) {
		t.Fatalf("VerifyFirmlinks = (%d, %v), want every pair kept", len(kept), err)
	}
}
