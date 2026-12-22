// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
)

func guardSearchableText(ctx context.Context, queries *sqlcgen.Queries) error {
	invalid, err := queries.SearchableTextHasNUL(ctx)
	if err != nil {
		return classify(err)
	}
	if invalid != 0 {
		return apierr.New(apierr.CodeInternal, "stored searchable text is invalid", nil)
	}

	return nil
}

func escapedLikePattern(term string) string {
	term = strings.ReplaceAll(term, `\`, `\\`)
	term = strings.ReplaceAll(term, `%`, `\%`)
	term = strings.ReplaceAll(term, `_`, `\_`)
	return "%" + term + "%"
}
