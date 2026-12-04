// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

func TestListGroupByTagBuildsFacetQueryAndRendersValues(t *testing.T) {
	now := time.Now().UTC()
	observed := func(ago time.Duration) string {
		return now.Add(-ago).Format(time.RFC3339Nano)
	}
	body := fmt.Sprintf(`{"items":[],"total":3,"next_cursor":null,"groups":{"owner":{
		"basis":"subtree","overlaps":false,"storages":[],"total_values":2,"values":[
			{"value":"dana","path_count":2,"oldest_observed_at":%q,"newest_observed_at":%q},
			{"value":"lee","path_count":1,"oldest_observed_at":%q,"newest_observed_at":%q}
		]}}}`, observed(49*time.Hour), observed(150*time.Minute), observed(90*time.Minute), observed(90*time.Minute))
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/paths/query": {ok(body)},
	})

	got := runAgainst(t, server, "find", "--group-by", "owner", "-o", "wide")
	if got.exit != exitDone || len(stand.sent) != 1 {
		t.Fatalf("exit %d, %d requests: %s", got.exit, len(stand.sent), got.stderr)
	}
	for _, want := range []string{`"group_by":["owner"]`, `"include":["groups"]`} {
		if !strings.Contains(stand.sent[0].body, want) {
			t.Errorf("query = %s, want %s", stand.sent[0].body, want)
		}
	}

	lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
	if len(lines) != 4 {
		t.Fatalf("want a basis line, headings and two value rows, got %q", got.stdout)
	}
	for i, want := range []string{
		"KEY VALUE PATHS FILES SIZE ALLOCATED MODIFIED UNREFRESHED TRUNCATED OLDEST NEWEST UNCOSTED UNPRICED",
		"owner dana 2 — — — — 0 0 2d ago 2h ago 0",
		"owner lee 1 — — — — 0 0 1h ago 1h ago 0",
	} {
		line := strings.Join(strings.Fields(lines[i+1]), " ")
		if line != want {
			t.Errorf("line %d = %q, want %q", i+2, line, want)
		}
	}
}

// TestGroupSourceLine dates grouped totals that all add up one storage's
// inventory by when its listing ended, and prints no line for groups that
// add up two storages, a stored observation, a value with no date, or no
// read at all.
func TestGroupSourceLine(t *testing.T) {
	listed := apiv1.Timestamp{Time: time.Date(2026, 12, 2, 11, 55, 0, 0, time.UTC)}
	later := apiv1.Timestamp{Time: listed.Add(time.Minute)}
	group := func(values []apiv1.PathGroupValue, storages ...apiv1.PathGroupStorage) map[string]apiv1.PathGroup {
		return map[string]apiv1.PathGroup{"project": {Basis: apiv1.PathGroupBasisPartition, Storages: storages, Values: values}}
	}
	one := apiv1.PathGroupStorage{StorageID: "bk_d6jc2u0fctc5g3p2m7hg", Basis: apiv1.PathGroupStorageBasisPartition}
	other := apiv1.PathGroupStorage{StorageID: "bk_d6jc2u0fctc5g3p2m7h0", Basis: apiv1.PathGroupStorageBasisPartition}
	stored := apiv1.PathGroupStorage{StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Basis: apiv1.PathGroupStorageBasisSubtree}
	dated := []apiv1.PathGroupValue{{OldestObservedAt: &listed, NewestObservedAt: &listed}, {OldestObservedAt: &listed, NewestObservedAt: &listed}}
	mixed := []apiv1.PathGroupValue{{OldestObservedAt: &listed, NewestObservedAt: &listed}, {}}

	for _, c := range []struct {
		name   string
		groups map[string]apiv1.PathGroup
		want   string
	}{
		{"one inventory", group(dated, one), "Inventory as of 2026-12-02 11:55 UTC · 0s ago\n"},
		{"two inventories", group(dated, one, other), ""},
		{"a stored observation", group(dated, stored), ""},
		{"a value undated", group(mixed, one), ""},
		{"two times", group([]apiv1.PathGroupValue{{OldestObservedAt: &listed, NewestObservedAt: &later}}, one), ""},
		{"no read", group([]apiv1.PathGroupValue{{}}, one), ""},
	} {
		var out strings.Builder
		if err := writeGroupSource(&out, listed.Time, []string{"project"}, c.groups); err != nil || out.String() != c.want {
			t.Errorf("%s: %q, %v, want %q", c.name, out.String(), err, c.want)
		}
	}
}
