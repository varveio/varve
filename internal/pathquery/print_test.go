// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// printed is the condition in a canonical form, for the tests and for
// the golden table of queries.
func printed(condition *Condition) string {
	var text strings.Builder
	writeNode(condition.root, &text)

	return text.String()
}

func writeNode(n node, to *strings.Builder) {
	switch n := n.(type) {
	case *junction:
		for index, child := range n.items {
			if index > 0 {
				if n.or {
					to.WriteString(" OR ")
				} else {
					to.WriteString(" AND ")
				}
			}
			writeInner(child, to)
		}
	case *negation:
		to.WriteString("NOT ")
		writeInner(n.of, to)
	case *presence:
		writeField(n.field, to)
		to.WriteString(" exists")
	case *oneOf:
		writeField(n.field, to)
		if len(n.values) == 1 {
			to.WriteString(" = ")
			writeLiteral(n.values[0], to)
			return
		}
		to.WriteString(" in [")
		for index, value := range n.values {
			if index > 0 {
				to.WriteString(", ")
			}
			writeLiteral(value, to)
		}
		to.WriteString("]")
	case *comparison:
		writeField(n.field, to)
		to.WriteString(" " + n.operator + " ")
		writeLiteral(n.bound, to)
	case *between:
		writeField(n.field, to)
		to.WriteString(" >= ")
		writeLiteral(n.low, to)
		to.WriteString(" AND ")
		writeField(n.field, to)
		to.WriteString(" <= ")
		writeLiteral(n.high, to)
	default:
		panic(fmt.Sprintf("pathquery: no printer for a %T node", n))
	}
}

// writeInner writes a node inside another, a junction or range in parentheses.
func writeInner(inner node, to *strings.Builder) {
	switch inner.(type) {
	case *junction, *between:
		to.WriteString("(")
		writeNode(inner, to)
		to.WriteString(")")
		return
	}
	writeNode(inner, to)
}

func writeField(f field, to *strings.Builder) {
	switch f.kind {
	case fieldTag:
		to.WriteString(TagField(f.key))
	case fieldDirectTag:
		to.WriteString("direct:" + TagField(f.key))
	case fieldAttribute:
		to.WriteString("@" + f.key)
	case fieldPath:
		to.WriteString("path")
	default:
		to.WriteString(f.key)
	}
}

// globEscaper writes a glob's text so that a literal * reads apart from
// the wildcard.
var globEscaper = strings.NewReplacer(`\`, `\\`, `*`, `\*`)

func writeLiteral(value any, to *strings.Builder) {
	switch value := value.(type) {
	case string:
		to.WriteString(strconv.Quote(value))
	case float64:
		to.WriteString(strconv.FormatFloat(value, 'g', -1, 64))
	case *big.Rat:
		// A tag's number is compared exactly, so it is printed so too: a
		// decimal, which every number a query reads as one is.
		digits, _ := value.FloatPrec()
		to.WriteString(value.FloatString(digits))
	case bool:
		to.WriteString(strconv.FormatBool(value))
	case int64:
		to.WriteString(strconv.FormatInt(value, 10))
	case time.Time:
		to.WriteString(value.UTC().Format(time.RFC3339Nano))
	case glob:
		parts := make([]string, len(value))
		for index, part := range value {
			parts[index] = globEscaper.Replace(part)
		}
		to.WriteString("glob " + strconv.Quote(strings.Join(parts, "*")))
	default:
		panic(fmt.Sprintf("pathquery: no printer for a %T value", value))
	}
}

// span is where an item of a query's tree was written, in bytes.
func span(it item) (int, int) {
	switch it := it.(type) {
	case *wordNode:
		return it.start, it.end
	case *termNode:
		return it.start, it.end
	case *groupNode:
		return it.start, it.end
	default:
		panic(fmt.Sprintf("pathquery: no span for a %T item", it))
	}
}
