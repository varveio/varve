// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"

	"github.com/varveio/varve/internal/apiv1"
)

// writeInventoryListRow uses the list projection and header handling for one row.
func (s *session) writeInventoryListRow(ctx context.Context, writer io.Writer, item apiv1.Inventory) error {
	return writeTSV(writer, s.app.listOptions(), inventoryColumns(ctx, s, listFigures{}), []apiv1.Inventory{item})
}
