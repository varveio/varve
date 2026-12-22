// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
)

// TestUsageRefusesSwathsInvalidRow maps swath's refusal of a negative
// size to INVALID_REQUEST with the re-attach recovery, as an inventory the
// usage report cannot count.
func TestUsageRefusesSwathsInvalidRow(t *testing.T) {
	negative := &reader.SemanticError{Kind: reader.KindRow, Column: "size", Err: errors.New("negative")}
	err := usageFailure(context.Background(), fmt.Errorf("%w: %w", listing.ErrInvalidPage, negative))

	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest || !strings.HasSuffix(err.Error(), "; re-attach a Swath dataset") {
		t.Fatalf("usage report failure = %v, want INVALID_REQUEST with the re-attach recovery", err)
	}
}
