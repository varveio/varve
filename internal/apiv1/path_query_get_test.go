// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"reflect"
	"testing"
)

// TestQueryPathsGetParamsReadBackTheBody writes bodies as the parameters
// of queryPathsGet and reads them back: each is the body it was, an empty
// list included.
func TestQueryPathsGetParamsReadBackTheBody(t *testing.T) {
	for name, body := range map[string]PathQuery{
		"nothing": {},
		"every member": {
			Filter: &PathFilter{
				StorageIds:    &[]StorageID{"bk_d6jc2u0fctc5g3p2m7hg"},
				UnderPath:     new(""),
				StrictlyUnder: new(true),
				IncludeVarve:  new(false),
				Query:         new("project:sigma, my-core"),
			},
			Include:             &[]PathQueryInclude{PathQueryIncludeItems, PathQueryIncludeGroups},
			Sort:                new("size"),
			Direction:           new(DirectionDesc),
			Limit:               new(50),
			Cursor:              new("eyJhZnRlciI6IiJ9"),
			ItemAttributes:      &[]Key{},
			GroupBy:             &[]Key{"project", "area"},
			GroupSort:           new(PathQueryGroupSortFiles),
			GroupLimit:          new(5),
			GroupUnfilteredKeys: new(true),
			GroupAttributes:     &[]Key{"cpu-hours"},
			GroupFigures:        new(PathQueryGroupFiguresRecord),
			GroupColumns:        new("area"),
		},
		"a machine": {Filter: &PathFilter{Machine: &MachineScope{ID: "mch_d6jc2rofctc5g3p2m7f0", Path: new("/srv")}}},
	} {
		if got := QueryPathsGetParamsOf(body).Body(); !reflect.DeepEqual(got, body) {
			t.Errorf("%s: read back %+v, want %+v", name, got, body)
		}
	}
}
