// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// lsField identifies a catalog column and, in TSV, one of its wire names.
type lsField struct {
	column int
	member int
}

type lsProjection struct {
	replace bool
	fields  []lsField
}

// fieldFlags are --fields and --add-field of ls and paths
// (api/v1/spec/cli/output-columns.md#choosing-columns, *Choosing columns*).
type fieldFlags struct {
	fields    string
	addFields []string
}

func (f *fieldFlags) add(command *cobra.Command) {
	stringFlag(command, &f.fields, "fields", "", "NAMES", "Print these columns and no others, in this order")
	arrayFlag(command, &f.addFields, "add-field", "", "NAMES", "Print these columns as well, after the others")
}

// planFields checks the names against the columns of the form asked
// before the record is opened. With -o json either flag is a mistake: the
// answer is printed whole. The cell functions are used only on the
// columns built by the connected session.
func planFields[T any](command *cobra.Command, format outputFormat, f fieldFlags, columns []column[T]) (lsProjection, error) {
	replace := command.Flags().Changed("fields")
	if !replace && len(f.addFields) == 0 {
		return lsProjection{}, nil
	}
	if format == formatJSON {
		for _, name := range []string{"fields", "add-field"} {
			if command.Flags().Changed(name) {
				return lsProjection{}, mistake("--" + name + " cannot be used with -o json")
			}
		}
	}

	selection := columnSelection{replace: replace, fields: f.fields, addFields: f.addFields}
	return planColumnProjection(columns, format, selection)
}

type columnSelection struct {
	replace   bool
	fields    string
	addFields []string
}

// planColumnProjection validates names before opening the record. Its column
// indices also apply when the listing's coverage changes the cell format.
func planColumnProjection[T any](columns []column[T], format outputFormat, selection columnSelection) (lsProjection, error) {
	catalog := make(map[string]lsField)
	var known []string
	shown := make(map[lsField]bool)
	for i, col := range columns {
		for j, name := range col.tsvNames {
			field := lsField{column: i, member: j}
			if format != formatTSV {
				field.member = -1
			}
			catalog[name] = field
			known = append(known, name)
			if !selection.replace && (format == formatTSV || col.show == everywhere || format == formatWide && col.show == wideOnly) {
				shown[field] = true
			}
		}
	}

	projection := lsProjection{replace: selection.replace}
	read := func(names string, replace bool) error {
		seen := make(map[string]bool)
		for _, name := range strings.Split(names, ",") {
			if name == "" {
				return mistake("fields must not be blank")
			}
			field, ok := catalog[name]
			if !ok {
				return mistake(fmt.Sprintf("unknown field %q; the fields are %s", displayOperand(name), strings.Join(known, ", ")))
			}
			if replace && seen[name] {
				return mistake(fmt.Sprintf("duplicate field %q", name))
			}
			seen[name] = true
			if !shown[field] {
				projection.fields = append(projection.fields, field)
				shown[field] = true
			}
		}
		return nil
	}
	if selection.replace {
		if err := read(selection.fields, true); err != nil {
			return lsProjection{}, err
		}
	}
	for _, names := range selection.addFields {
		if err := read(names, false); err != nil {
			return lsProjection{}, err
		}
	}
	return projection, nil
}

func projectLsColumns[T any](columns []column[T], projection lsProjection) []column[T] {
	if !projection.replace && len(projection.fields) == 0 {
		return columns
	}

	var selected []column[T]
	if !projection.replace {
		selected = append(selected, columns...)
	}
	for _, field := range projection.fields {
		col := columns[field.column]
		col.show = everywhere
		if field.member >= 0 && len(col.tsvNames) > 1 {
			values := col.tsv
			col.tsvNames = []string{col.tsvNames[field.member]}
			col.tsv = func(item T) []string { return []string{values(item)[field.member]} }
		}
		selected = append(selected, col)
	}
	return selected
}
