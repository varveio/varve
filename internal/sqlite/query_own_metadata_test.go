package sqlite

import (
	"testing"
	"time"

	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

// A filter that requires a tag or an attribute on the path itself, under
// a key of its own, matches no automatic registration; a tag it inherits,
// a key of Varve's own or a test it can miss leaves the count to a read.
func TestNeedsOwnMetadata(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for text, want := range map[string]bool{
		"@nextflow.started:*":                  true,
		"@duration:>60":                        true,
		"folder.kind:task @peak:*":             true,
		"direct:team:keep":                     true,
		"(a:1 OR b:2) @started:*":              true,
		"team:keep":                            false,
		"@a:* OR @b:*":                         false,
		"-@note:*":                             false,
		"@varve.inventory_id:*":                false,
		"direct:varve.source:x":                false,
		"path:rnasplice/results-dev/":          false,
		"data.kind:*":                          false,
		"(direct:k:a OR direct:k:b) team:keep": false,
	} {
		query, err := pathquery.Parse(text, now)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		filter := storage.PathFilter{DirectTags: query.Direct}
		if query.Condition != nil { // as the server sets it: a nil *Condition in the interface would not be nil
			filter.Condition = query.Condition
		}
		if got := needsOwnMetadata(filter); got != want {
			t.Errorf("needsOwnMetadata(%q) = %t, want %t", text, got, want)
		}
	}
}
