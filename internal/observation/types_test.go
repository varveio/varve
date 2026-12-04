// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
)

func TestKindValidFor(t *testing.T) {
	tests := []struct {
		name     string
		resource extid.Type
		kind     Kind
		want     bool
	}{
		{name: "filesystem absent", resource: extid.Filesystem, kind: KindAbsent, want: true},
		{name: "filesystem file", resource: extid.Filesystem, kind: KindFile, want: true},
		{name: "filesystem directory", resource: extid.Filesystem, kind: KindDirectory, want: true},
		{name: "filesystem symlink", resource: extid.Filesystem, kind: KindSymlink, want: true},
		{name: "filesystem other", resource: extid.Filesystem, kind: KindOther, want: true},
		{name: "filesystem object", resource: extid.Filesystem, kind: KindObject},
		{name: "bucket absent", resource: extid.Bucket, kind: KindAbsent, want: true},
		{name: "bucket object", resource: extid.Bucket, kind: KindObject, want: true},
		{name: "bucket prefix", resource: extid.Bucket, kind: KindPrefix, want: true},
		{name: "bucket object and prefix", resource: extid.Bucket, kind: KindObjectAndPrefix, want: true},
		{name: "bucket directory", resource: extid.Bucket, kind: KindDirectory},
		{name: "unknown resource", resource: extid.Type("unknown"), kind: KindAbsent},
		{name: "unknown kind", resource: extid.Filesystem, kind: Kind("unknown")},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := KindValidFor(test.resource, test.kind); got != test.want {
				t.Fatalf("KindValidFor(%v, %q) = %v, want %v", test.resource, test.kind, got, test.want)
			}
		})
	}
}
