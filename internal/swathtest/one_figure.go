// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// Figures is what one reader reports for one path. Every reader of the
// path, read at the same inventory, gives the same figures, a null apart
// from a 0; nil is no figures at all, a null subtree or no row.
type Figures struct {
	Files, Size, Allocated *int64
	Unsized, Unmeasured    int64
}

// OfMeasure is the figures of a measure.
func OfMeasure(m apiv1.Measure) *Figures {
	return &Figures{m.FileCount, m.SizeBytes, m.AllocatedBytes, m.UnsizedFiles, m.UnmeasuredEntries}
}

// OfFacts is the figures of a subtree's facts, nil for nil.
func OfFacts(s *apiv1.SubtreeFacts) *Figures {
	if s == nil {
		return nil
	}
	return &Figures{&s.FileCount, s.SizeBytes, s.AllocatedBytes, s.UnsizedFiles, s.UnmeasuredEntries}
}

// ParentOf is the folder or key prefix directly above path.
func ParentOf(path string) string {
	trimmed := strings.TrimSuffix(path, "/")
	end := strings.LastIndex(trimmed, "/")
	switch {
	case end < 0:
		return ""
	case trimmed != path:
		return path[:end+1]
	}
	return path[:end]
}

// String names each figure, "no figures" for nil.
func (f *Figures) String() string {
	if f == nil {
		return "no figures"
	}
	text := func(value *int64) string {
		if value == nil {
			return "null"
		}
		return strconv.FormatInt(*value, 10)
	}
	return fmt.Sprintf("files=%s size=%s allocated=%s unsized=%d unmeasured=%d",
		text(f.Files), text(f.Size), text(f.Allocated), f.Unsized, f.Unmeasured)
}

// FigureProbe is a fixture's record with its inventory in use, used to compare
// every v1 operation that reports a path's figures.
type FigureProbe struct {
	*Record
	Storage       string
	Root, Machine string
	Receipt       *apiv1.InventoryResult
}

// UsageAt reads getUsage with the largest view at path.
func (p *FigureProbe) UsageAt(t *testing.T, path string) apiv1.PathUsage {
	t.Helper()
	got, err := p.Usage(t.Context(), p.Storage, apiv1.GetUsageParams{Path: &path, View: new(apiv1.UsageViewLargest)})
	if err != nil {
		t.Fatalf("getUsage at %q: %v", path, err)
	}
	return got
}

// SummaryAt reads getUsage with no view at path.
func (p *FigureProbe) SummaryAt(t *testing.T, path string) apiv1.PathUsage {
	t.Helper()
	got, err := p.Usage(t.Context(), p.Storage, apiv1.GetUsageParams{Path: &path})
	if err != nil {
		t.Fatalf("getUsage summary at %q: %v", path, err)
	}
	return got
}

// MachineUsage reads getMachineUsage at path, or of the whole machine when
// path is nil.
func (p *FigureProbe) MachineUsage(t *testing.T, path *string) *Figures {
	t.Helper()
	response, err := p.Client.GetMachineUsageWithResponse(t.Context(), p.Machine, &apiv1.GetMachineUsageParams{Path: path})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("getMachineUsage at %v = %v, %s", Deref(path), err, response.Body)
	}
	return OfMeasure(response.JSON200.Subtree)
}

// FigureReader is one reader of a path's figures, named by its operation and
// the part of the answer read.
type FigureReader struct {
	Name string
	Read func(t *testing.T, p *FigureProbe, path string) *Figures
}

// FigureReaders returns the readers of a path's figures, with getUsage first
// as the baseline and refreshPath last. receiptName names the inventory result
// reader ("getInventory result" or "commitInventory result").
func FigureReaders(receiptName string) []FigureReader {
	return []FigureReader{
		{"getUsage", func(t *testing.T, p *FigureProbe, path string) *Figures {
			return OfMeasure(p.UsageAt(t, path).Subtree)
		}},
		{"getUsage summary", func(t *testing.T, p *FigureProbe, path string) *Figures {
			return OfMeasure(p.SummaryAt(t, path).Subtree)
		}},
		{"getUsage summary registered", func(t *testing.T, p *FigureProbe, path string) *Figures {
			items := p.SummaryAt(t, path).Registered
			if at := slices.IndexFunc(items, func(item apiv1.UsageRegisteredPath) bool { return item.Path == path }); at >= 0 {
				return OfMeasure(items[at].Subtree)
			}
			return nil
		}},
		{"getUsage registered", func(t *testing.T, p *FigureProbe, path string) *Figures {
			items := p.UsageAt(t, path).Registered
			if at := slices.IndexFunc(items, func(item apiv1.UsageRegisteredPath) bool { return item.Path == path }); at >= 0 {
				return OfMeasure(items[at].Subtree)
			}
			return nil
		}},
		{"getUsage largest", func(t *testing.T, p *FigureProbe, path string) *Figures {
			if largest := p.UsageAt(t, path).Largest; largest != nil && len(*largest) > 0 && (*largest)[0].Path == path {
				return OfMeasure((*largest)[0].Subtree)
			}
			return nil
		}},
		{"getUsage child of parent", func(t *testing.T, p *FigureProbe, path string) *Figures {
			children := p.UsageAt(t, ParentOf(path)).Children
			if at := slices.IndexFunc(children, func(child apiv1.UsageChild) bool { return child.Path != nil && *child.Path == path }); at >= 0 {
				return OfMeasure(children[at].Subtree)
			}
			return nil
		}},
		{"listEntries of parent", func(t *testing.T, p *FigureProbe, path string) *Figures {
			page, err := p.Entries(t.Context(), p.Storage, apiv1.ListEntriesParams{Path: new(ParentOf(path)), Limit: new(1000)})
			if err != nil {
				t.Fatal(err)
			}
			if at := slices.IndexFunc(page.Items, func(item apiv1.Entry) bool { return item.Path != nil && *item.Path == path }); at >= 0 {
				return OfFacts(page.Items[at].Subtree)
			}
			return nil
		}},
		{"getPath", func(t *testing.T, p *FigureProbe, path string) *Figures {
			registered, err := p.Path(t.Context(), p.Storage, path)
			if err != nil || registered.Observation == nil {
				t.Fatalf("getPath %q = %+v, %v, want an observation", path, registered, err)
			}
			return OfFacts(registered.Observation.Subtree)
		}},
		{"getPathPatterns", func(t *testing.T, p *FigureProbe, path string) *Figures {
			response, err := p.Client.GetPathPatternsWithResponse(t.Context(), p.Storage, &apiv1.GetPathPatternsParams{Path: &path})
			if err != nil || response.JSON200 == nil {
				t.Fatalf("getPathPatterns at %q = %v, %v", path, err, string(response.Body))
			}
			return OfMeasure(response.JSON200.Subtree)
		}},
		{"queryPaths group", func(t *testing.T, p *FigureProbe, path string) *Figures {
			result, err := p.Query(t.Context(), apiv1.PathQuery{Filter: &apiv1.PathFilter{StorageIds: new([]string{p.Storage})},
				GroupBy: new([]apiv1.Key{"probe"}), Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups})})
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range result.Groups["probe"].Values {
				if row.Value != nil && *row.Value == "p:"+path {
					return &Figures{Files: row.FileCount, Size: row.SizeBytes, Allocated: row.AllocatedBytes, Unsized: row.UnsizedFiles, Unmeasured: row.UnmeasuredEntries}
				}
			}
			return nil
		}},
		{receiptName, func(t *testing.T, p *FigureProbe, path string) *Figures {
			r := p.Receipt
			return &Figures{Files: &r.FileCount, Size: r.SizeBytes, Allocated: r.AllocatedBytes, Unsized: *r.UnsizedFiles, Unmeasured: r.UnmeasuredEntries}
		}},
		{"getMachineUsage", func(t *testing.T, p *FigureProbe, path string) *Figures {
			return p.MachineUsage(t, new(filepath.Join(p.Root, filepath.FromSlash(path))))
		}},
		{"getMachineUsage of the machine", func(t *testing.T, p *FigureProbe, _ string) *Figures {
			return p.MachineUsage(t, nil)
		}},
		{"refreshPath", func(t *testing.T, p *FigureProbe, path string) *Figures {
			result, err := p.Refresh(t.Context(), p.Storage, path, apiv1.RefreshRequest{Source: new(apiv1.SourceInventory), RequireFull: new(false)})
			if err != nil || result.Registration == nil || result.Registration.Observation == nil {
				t.Fatalf("refreshPath %q = %+v, %v, want the registered path's observation", path, result, err)
			}
			return OfFacts(result.Registration.Observation.Subtree)
		}},
	}
}
