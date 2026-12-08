// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

func TestAncestorFilterAcrossStorages(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: slug, Slug: &slug, Region: &region})
	for _, path := range []string{"atlas", "atlas-old"} {
		record.register(t, "work", path, `,"refresh":false`)
		record.register(t, slug, path+"/", "")
	}

	result := record.query(t, `{"filter":{"under_path":"atlas"}}`)
	if got := paths(result); got != "atlas/,atlas" || result.Total != 2 {
		t.Fatalf("mixed ancestor = %q, total %d", got, result.Total)
	}
	result = record.query(t, `{"filter":{"under_path":"atlas/"}}`)
	if got := paths(result); got != "atlas/" || result.Total != 1 {
		t.Fatalf("Bucket-only ancestor = %q, total %d", got, result.Total)
	}
}

func TestFilteredKeyIncludesSiblingValueCounts(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"refresh":false,"tags":{"project":"alpha","team":"core"}`)
	record.register(t, "work", "atlas/runs/42", `,"refresh":false,"tags":{"project":"beta"}`)
	record.register(t, "work", "atlas/drafts", `,"refresh":false,"tags":{"project":"gamma","team":"other"}`)

	for _, include := range []string{`"items","groups"`, `"groups"`} {
		result := record.query(t, `{"filter":{"query":"project:alpha team:core"},"include":[`+include+`],"group_by":["project","team"],"group_sort":"paths","group_unfiltered_keys":true}`)
		if result.Total != 1 || (len(result.Items) != 0 && paths(result) != "atlas") {
			t.Fatalf("filtered items = %q, total %d", paths(result), result.Total)
		}
		project := result.Groups["project"]
		if project.TotalValues != 2 || len(project.Values) != 2 || *project.Values[0].Value != "alpha" || *project.Values[1].Value != "beta" || project.Values[0].PathCount != 1 || project.Values[1].PathCount != 1 {
			t.Fatalf("project = %+v", project)
		}
		team := result.Groups["team"]
		if team.TotalValues != 1 || len(team.Values) != 1 || *team.Values[0].Value != "core" || team.Values[0].PathCount != 1 {
			t.Fatalf("team = %+v", team)
		}
	}
}

func TestGroupUnfilteredKeysIgnoresSameKeyConditions(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"refresh":false,"tags":{"project":"alpha"}`)
	record.register(t, "work", "atlas/runs/42", `,"refresh":false,"tags":{"project":"beta"}`)

	for _, test := range []struct {
		name     string
		filter   string
		filtered []string
	}{
		{"direct_tag", `"query":"direct:project:alpha"`, []string{"alpha"}},
		{"missing_tag", `"query":"-project:*"`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, mode := range []struct {
				option string
				want   []string
			}{
				{"", test.filtered},
				{`,"group_unfiltered_keys":true`, []string{"alpha", "beta"}},
			} {
				result := record.query(t, `{"filter":{"under_path":"atlas",`+test.filter+`},"include":["groups"],"group_by":["project"],"group_sort":"paths"`+mode.option+`}`)
				project, ok := result.Groups["project"]
				if !ok || project.TotalValues != int64(len(mode.want)) || len(project.Values) != len(mode.want) {
					t.Fatalf("project group has %d total values and %d returned, want %d of each (option %q)", project.TotalValues, len(project.Values), len(mode.want), mode.option)
				}
				for i, want := range mode.want {
					value := project.Values[i]
					if value.Value == nil || *value.Value != want || value.PathCount != 1 {
						t.Fatalf("project value %d = %+v, want %q with path count 1 (option %q)", i, value, want, mode.option)
					}
				}
			}
		})
	}
}

// TestGroupUnfilteredKeysLeavesOutEveryConditionOnTheKey leaves out of a
// key's group each condition at the top level that reads that key alone,
// however it is written, and keeps the rest; conditions on the key that
// cannot all hold empty the other groups and the items, not its own.
func TestGroupUnfilteredKeysLeavesOutEveryConditionOnTheKey(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"refresh":false,"tags":{"project":"alpha","team":"core"}`)
	record.register(t, "work", "atlas/runs/42", `,"refresh":false,"tags":{"project":"beta"}`)
	record.register(t, "work", "atlas/drafts", `,"refresh":false,"tags":{"project":"gamma","team":"other"}`)

	for _, own := range []string{
		"project:alpha",
		"project:alpha,zeta",
		"project:al*",
		"-project:beta",
		"project:*",
		"-project:*",
		"project:>b",
		"project:a..alz",
		"(project:alpha OR project:zeta)",
		"-(project:beta OR project:gamma)",
		"project:alpha project:beta",
		"project:al* -project:alpha",
		"direct:project:alpha",
		"direct:project:al*",
		"(project:alpha OR direct:project:beta)",
		"(project:alpha team:core)",
		"(project:alpha AND (team:core))",
		"((project:al* team:core) -project:beta)",
	} {
		query := own + " team:core"
		result := record.query(t, `{"filter":{"under_path":"atlas","query":`+strconv.Quote(query)+`},"include":["items","groups"],"group_by":["project","team"],"group_sort":"paths","group_unfiltered_keys":true}`)
		var values []string
		for _, value := range result.Groups["project"].Values {
			values = append(values, fmt.Sprintf("%s=%d", *value.Value, value.PathCount))
		}
		if got := strings.Join(values, ","); got != "alpha=1,beta=1" {
			t.Errorf("%s: project = %s, want alpha=1,beta=1", query, got)
		}

		filtered := record.query(t, `{"filter":{"under_path":"atlas","query":`+strconv.Quote(query)+`},"include":["groups"],"group_by":["team"],"group_sort":"paths"}`)
		var teamPaths, filteredPaths int64
		for _, value := range result.Groups["team"].Values {
			teamPaths += value.PathCount
		}
		for _, value := range filtered.Groups["team"].Values {
			filteredPaths += value.PathCount
		}
		if teamPaths < filteredPaths || paths(result) != paths(record.query(t, `{"filter":{"under_path":"atlas","query":`+strconv.Quote(query)+`}}`)) {
			t.Errorf("%s: team counts %d paths, items %q; the filter alone counts %d", query, teamPaths, paths(result), filteredPaths)
		}
	}

	// project's own conditions cannot all hold: only project's group has paths.
	result := record.query(t, `{"filter":{"under_path":"atlas","query":"project:alpha project:beta team:core"},"include":["items","groups"],"group_by":["project","team"],"group_unfiltered_keys":true}`)
	if len(result.Items) != 0 || result.Total != 0 || len(result.Groups["team"].Values) != 0 || len(result.Groups["project"].Values) != 2 {
		t.Errorf("a contradiction on project: items %q (%d), groups %+v", paths(result), result.Total, result.Groups)
	}
}

func TestQueryFiltersByAllocatedBytes(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas/README.md", "")
	record.register(t, "work", "atlas/drafts", `,"refresh":false`)

	result := record.query(t, `{"filter":{"query":"on_disk:>=13"}}`)
	if got := paths(result); got != "atlas/README.md" || result.Total != 1 {
		t.Fatalf("allocated match = %q, total %d", got, result.Total)
	}
}

func TestSearchReturnsStorageSlug(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"refresh":false`)
	result := record.query(t, `{"filter":{"query":"atlas"}}`)
	if len(result.Items) != 1 || result.Items[0].Path != "atlas" || result.Items[0].StorageSlug == nil || *result.Items[0].StorageSlug != "work" {
		t.Fatalf("search matches = %+v", result.Items)
	}
}

func TestQuerySortsAllocatedBytes(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", "")
	record.register(t, "work", "atlas/README.md", "")
	record.register(t, "work", "atlas/drafts", `,"refresh":false`)

	for _, test := range []struct {
		direction string
		want      string
	}{
		{"asc", "atlas/README.md,atlas,atlas/drafts"},
		{"desc", "atlas,atlas/README.md,atlas/drafts"},
	} {
		base := fmt.Sprintf(`{"filter":{"under_path":"atlas"},"sort":"on_disk","direction":%q,"limit":1`, test.direction)
		if got := queryPathsAcrossPages(t, record, base); got != test.want {
			t.Errorf("allocated order %s = %q, want %q", test.direction, got, test.want)
		}
	}
}

// TestSearchIsInPathOrder reads free text with no sort in path order,
// storage ID and then path, as every query without one is: a match is
// not ordered by its storage's slug.
func TestSearchIsInPathOrder(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "z-archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: slug, Slug: &slug, Region: &region})
	unnamed, err := record.backend.Service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	record.register(t, unnamed.Resource.ID().String(), "atlas-unnamed", `,"refresh":false`)
	record.register(t, "work", "atlas", `,"refresh":false`)
	record.register(t, "work", "atlas-old", `,"refresh":false`)
	record.register(t, slug, "atlas-archive/", "")

	const base = `{"filter":{"query":"atlas"},"limit":1`
	explicit := queryPathsAcrossPages(t, record, base+`,"sort":"path"`)
	if !strings.HasPrefix(explicit, "atlas-archive/,") || strings.Count(explicit, ",") != 3 {
		t.Fatalf("explicit path search = %q, want the Bucket ID first", explicit)
	}
	if got := queryPathsAcrossPages(t, record, base); got != explicit {
		t.Errorf("search with no sort = %q, want %q", got, explicit)
	}
	reversed := strings.Split(explicit, ",")
	slices.Reverse(reversed)
	if got := queryPathsAcrossPages(t, record, base+`,"direction":"desc"`); got != strings.Join(reversed, ",") {
		t.Errorf("search with no sort, descending = %q, want %q", got, reversed)
	}
}

func queryPathsAcrossPages(t *testing.T, record queryRecord, base string) string {
	t.Helper()
	var listed []string
	query := base + "}"
	for range 5 {
		page := record.query(t, query)
		listed = append(listed, paths(page))
		if page.NextCursor == nil {
			return strings.Join(listed, ",")
		}
		query = fmt.Sprintf(`%s,"cursor":%q}`, base, *page.NextCursor)
	}
	t.Fatalf("query did not finish paging: %v", listed)
	return ""
}
