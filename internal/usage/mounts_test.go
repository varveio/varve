// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"testing"
)

func TestMountedCountsAnEmptyMount(t *testing.T) {
	active := writeRun(t, []testRow{entryRow("f", "file", 4096, 0)})
	run := writeRun(t, []testRow{entryRow("pair/", "dir", 0, 0)})
	empty := writeRun(t, nil)
	run.Objects = Mounted([]Mount{
		{Path: "", Objects: run.Objects},
		{Path: "pair/active/", Objects: active.Objects},
		{Path: "pair/empty/", Objects: empty.Objects},
	})

	request := Request{Parts: AllParts, Scope: "pair/", Components: true, FilesystemMeasures: true}
	result, err := Compute(context.Background(), run, request)
	if err != nil {
		t.Fatal(err)
	}
	var directories int64
	for _, group := range result.Kinds {
		if group.Label == "dir" {
			directories = group.Objects
		}
	}
	if directories != 2 {
		t.Fatalf("directories = %d, want both mount roots", directories)
	}
	if result.Scope != "pair/" || len(result.Children) != 2 || result.Children[1].Label != "empty/" || result.Children[1].Measure != (Measure{Allocation: Allocation{Missing: 1}}) {
		t.Fatalf("scope %q, children %+v, want pair with active and an empty empty with unknown allocation", result.Scope, result.Children)
	}

	request.CollapseSingleChild = true
	analysis, err := Compute(context.Background(), run, request)
	if err != nil {
		t.Fatal(err)
	}
	if analysis.Scope != "pair/" {
		t.Fatalf("analysis scope = %q, want %q with both mount roots", analysis.Scope, "pair/")
	}
}
