// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// TestTextThatIsNotUTF8IsRefused gives a tag value and a description bytes
// that are not UTF-8, which no JSON request carries.
func TestTextThatIsNotUTF8IsRefused(t *testing.T) {
	_, err := storage.CleanTagValue("owner", "a\xffb")
	wantRefusal(t, "a tag value", err, apierr.CodeInvalidRequest, map[string]any{"field": "tags.owner"})
	_, err = storage.CleanDescription("a\xffb")
	wantRefusal(t, "a description", err, apierr.CodeInvalidRequest, map[string]any{"field": "description"})
}

// TestEditedTags applies patches to a thing's tags: clearing them leaves
// Varve's own, and the tags given are not changed.
func TestEditedTags(t *testing.T) {
	base := map[string]string{"env": "prod", "team": "core"}
	for _, test := range []struct {
		name     string
		tags     map[string]string
		clearAll bool
		patch    map[string]*string
		want     map[string]string
	}{
		{"nil tags and patch", nil, false, nil, map[string]string{}},
		{"set on nil tags", nil, false, map[string]*string{"env": stringPointer("dev")}, map[string]string{"env": "dev"}},
		{"merge update add and delete", base, false, map[string]*string{"env": stringPointer("stage"), "owner": stringPointer("ops"), "team": nil, "missing": nil}, map[string]string{"env": "stage", "owner": "ops"}},
		{"clear all removes existing", base, true, nil, map[string]string{}},
		{"clear all keeps Varve's own", map[string]string{"env": "prod", "varve.contents": "inventories"}, true, nil, map[string]string{"varve.contents": "inventories"}},
		{"clear all then apply patch", base, true, map[string]*string{"owner": stringPointer("ops"), "env": nil}, map[string]string{"owner": "ops"}},
	} {
		got := storage.EditedTags(test.tags, test.clearAll, test.patch)
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: EditedTags = %v, want %v", test.name, got, test.want)
		}
	}
	if !reflect.DeepEqual(base, map[string]string{"env": "prod", "team": "core"}) {
		t.Errorf("input tags mutated to %v", base)
	}
}
