// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// SearchPaths searches direct retained path text and projects effective tags
// from one SQLite read snapshot.
func (store *Store) SearchPaths(ctx context.Context, request storage.PathSearch) (storage.PathSearchResult, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.PathSearchResult{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	if err := guardSearchableText(ctx, queries); err != nil {
		return storage.PathSearchResult{}, err
	}

	selected, err := selectSearchPaths(ctx, queries, request)
	if err != nil {
		return storage.PathSearchResult{}, err
	}
	pageRecords, err := refetchPathRecords(ctx, tx, selected.pairs())
	if err != nil {
		return storage.PathSearchResult{}, err
	}
	matchedKeys, err := searchMatchedAttributeKeys(ctx, tx, selected.pairs(), request.Terms)
	if err != nil {
		return storage.PathSearchResult{}, err
	}
	tags, err := pageAncestorTags(ctx, tx, pageRecords)
	if err != nil {
		return storage.PathSearchResult{}, err
	}

	result := storage.PathSearchResult{
		Records: make([]storage.PathSearchMatch, len(pageRecords)),
		Tags:    tags,
		Total:   selected.Total,
	}
	for index, page := range pageRecords {
		match := selected.Matches[index]
		result.Records[index] = storage.PathSearchMatch{
			PathRecord:    page.Record,
			StorageSlug:   match.StorageSlug,
			MatchedFields: match.MatchedFields,
			MatchedKeys:   matchedKeys[match.Pair],
		}
	}

	if err := tx.Commit(); err != nil {
		return storage.PathSearchResult{}, classify(err)
	}

	return result, nil
}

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

type searchMatch struct {
	Pair          pathPair
	StorageSlug   *string
	MatchedFields []storage.SearchMatchedField
}

type searchSelection struct {
	Matches []searchMatch
	Total   int64
}

func (selection searchSelection) pairs() []pathPair {
	result := make([]pathPair, len(selection.Matches))
	for index, match := range selection.Matches {
		result[index] = match.Pair
	}

	return result
}

type searchFilterPair struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func selectSearchPaths(ctx context.Context, queries *sqlcgen.Queries, request storage.PathSearch) (searchSelection, error) {
	patterns := make([]string, len(request.Terms))
	for index, term := range request.Terms {
		patterns[index] = escapedLikePattern(term)
	}

	patternsJSON, err := json.Marshal(patterns)
	if err != nil {
		return searchSelection{}, err
	}

	filterKeys := make([]string, 0, len(request.Tags))
	for key := range request.Tags {
		filterKeys = append(filterKeys, key)
	}
	sort.Strings(filterKeys)
	filterPairs := []searchFilterPair{}
	for _, key := range filterKeys {
		for _, value := range request.Tags[key] {
			filterPairs = append(filterPairs, searchFilterPair{Key: key, Value: value})
		}
	}

	filtersJSON, err := json.Marshal(filterPairs)
	if err != nil {
		return searchSelection{}, err
	}

	rows, err := queries.SearchPathCandidates(ctx, sqlcgen.SearchPathCandidatesParams{
		ResultLimit:  int64(request.Limit),
		PatternsJson: string(patternsJSON),
		FiltersJson:  string(filtersJSON),
	})
	if err != nil {
		return searchSelection{}, classify(err)
	}

	return selectSearchCandidates(rows), nil
}

func escapedLikePattern(term string) string {
	term = strings.ReplaceAll(term, `\`, `\\`)
	term = strings.ReplaceAll(term, `%`, `\%`)
	term = strings.ReplaceAll(term, `_`, `\_`)
	return "%" + term + "%"
}

// nullableSlug is a stored slug, nil for a Filesystem without an alias.
func nullableSlug(value any) *string {
	slug, ok := nullableString(value)
	if !ok {
		return nil
	}
	return &slug
}

func selectSearchCandidates(rows []sqlcgen.SearchPathCandidatesRow) (selection searchSelection) {
	for index, row := range rows {
		match := searchMatch{
			Pair:        pathPair{StoragePK: row.StoragePk, Path: row.Path},
			StorageSlug: nullableSlug(row.Slug),
		}
		if index == 0 {
			selection.Total = row.Total
		}
		if row.PathMatched != 0 {
			match.MatchedFields = append(match.MatchedFields, storage.SearchMatchedPath)
		}
		if row.DescriptionMatched != 0 {
			match.MatchedFields = append(match.MatchedFields, storage.SearchMatchedDescription)
		}
		if row.TagMatched != 0 {
			match.MatchedFields = append(match.MatchedFields, storage.SearchMatchedTagValue)
		}
		if row.AttributeMatched != 0 {
			match.MatchedFields = append(match.MatchedFields, storage.SearchMatchedAttribute)
		}
		selection.Matches = append(selection.Matches, match)
	}

	return selection
}

func searchMatchedAttributeKeys(ctx context.Context, tx *sql.Tx, pairs []pathPair, terms []string) (map[pathPair][]string, error) {
	result := make(map[pathPair][]string)
	if len(pairs) == 0 {
		return result, nil
	}

	patterns := make([]string, len(terms))
	for index, term := range terms {
		patterns[index] = escapedLikePattern(term)
	}
	patternsJSON, err := json.Marshal(patterns)
	if err != nil {
		return nil, err
	}

	// sqlc cannot express the dynamically composed requested-path tuple list.
	var statement strings.Builder
	statement.WriteString(`WITH requested(storage_pk, path) AS (VALUES `)
	arguments := make([]any, 0, len(pairs)*2+1)
	for index, pair := range pairs {
		if index > 0 {
			statement.WriteString(", ")
		}
		statement.WriteString("(?, ?)")
		arguments = append(arguments, pair.StoragePK, pair.Path)
	}
	statement.WriteString(`), terms AS (
  SELECT CAST(value AS TEXT) AS pattern
  FROM json_each(CAST(? AS TEXT))
)
SELECT a.storage_pk, a.path, a.key
FROM requested AS r
JOIN path_attributes AS a ON a.storage_pk = r.storage_pk
  AND a.path = r.path
WHERE EXISTS (
  SELECT 1
  FROM terms
  WHERE a.key LIKE terms.pattern ESCAPE char(92)
    OR (
      json_valid(a.value_json) = 1
      AND json_type(a.value_json) = 'text'
      AND like(terms.pattern, CAST(json_extract(a.value_json, '$') AS TEXT), char(92))
    )
)
ORDER BY a.storage_pk, a.path, a.key COLLATE BINARY`)
	arguments = append(arguments, string(patternsJSON))

	rows, err := tx.QueryContext(ctx, statement.String(), arguments...)
	if err != nil {
		return nil, classify(err)
	}
	defer rows.Close()
	for rows.Next() {
		var pair pathPair
		var key string
		if err := rows.Scan(&pair.StoragePK, &pair.Path, &key); err != nil {
			return nil, classify(err)
		}
		result[pair] = append(result[pair], key)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}

	return result, nil
}
