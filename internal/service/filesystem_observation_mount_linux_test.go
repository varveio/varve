// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package service

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/observation"
	"golang.org/x/sys/unix"
)

func TestFilesystemObservationStopsCascadeAtNestedMountThroughLocalClient(t *testing.T) {
	fixture := newFilesystemObservationFixture(t)
	mountPoint := filepath.Join(fixture.root, "parent", "mount")
	mustObservationMkdir(t, filepath.Dir(mountPoint))
	mustObservationMkdir(t, mountPoint)
	mustObservationMkdir(t, filepath.Join(mountPoint, "child"))
	fixture.register("parent")
	fixture.register("parent/mount")
	fixture.register("parent/mount/child")
	fixture.refresh("parent")
	priorChild := fixture.readRecord("parent/mount/child").Observation
	if priorChild == nil || priorChild.Kind != observation.KindDirectory {
		t.Fatalf("prior child = %#v", priorChild)
	}

	if err := unix.Mount("tmpfs", mountPoint, "tmpfs", 0, "size=1m"); err != nil {
		t.Skipf("test host cannot create a nested different-device mount: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(mountPoint, 0); err != nil {
			t.Errorf("unmount nested fixture: %v", err)
		}
	})
	mustObservationMkdir(t, filepath.Join(mountPoint, "child"))

	fixture.refresh("parent")
	mount := fixture.readRecord("parent/mount").Observation
	if mount == nil || mount.Kind != observation.KindDirectory || mount.NestedMountCount != 1 || mount.Stats == nil {
		t.Fatalf("mount observation = %#v", mount)
	}
	if child := fixture.readRecord("parent/mount/child").Observation; !reflect.DeepEqual(child, priorChild) {
		t.Fatalf("child beneath mount changed: prior %#v current %#v", priorChild, child)
	}
}
