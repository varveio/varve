// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strconv"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/objprice"
)

// The mark of an assumed cost and the note for grouped totals.
const (
	assumedMark        = "*"
	assumedGroupedNote = "* includes amounts estimated using a fallback price list or an assumed tariff; actual prices may differ"
)

func priceListNote(pricing *apiv1.StoragePricing) string {
	if pricing == nil {
		return ""
	}

	return objprice.PriceListNote(pricing.Service, pricing.PriceBasis == apiv1.PriceBasisAssumed)
}

// bucketCostNote renders the price list alongside du's monthly estimate.
func bucketCostNote(pricing *apiv1.StoragePricing, marked bool) string {
	note := priceListNote(pricing)
	if note == "" {
		return ""
	}
	if marked {
		return assumedMark + " estimated " + note
	}
	if pricing.PriceBasis == apiv1.PriceBasisAssumed {
		return ""
	}

	return "Estimated " + note
}

// The words beside every estimate (api/v1/spec/cli/output-cost.md#cost-rendering, *Text for
// people*): what deleting saves where no price table is named, what ≥
// covers, the mark of an amount that has Intelligent-Tiering bytes priced
// at Frequent Access with its note and its sentence in a line, and the
// namespace Azure rates assume.
const (
	savingLine = "Deleting these objects may save less."
	boundNote  = "≥ covers only the priced part at the rates used."
	tierMark   = "†"
	tierNote   = "† Intelligent-Tiering uses Frequent Access. A colder tier costs less."
	tierLine   = "Intelligent-Tiering uses Frequent Access. A colder tier costs less."
	azureLine  = "Azure rates assume a flat namespace."
)

// tierMovable is the least size of an Intelligent-Tiering object that
// can move to a colder access tier; a smaller one stays at Frequent Access.
const tierMovable = 128 << 10

// tierAssumed reports that classes price at Frequent Access the bytes of
// at least one Intelligent-Tiering object able to move to a colder tier,
// which the listing does not say. It knows each class's objects and bytes
// alone, so it tells such an object only where the priced objects average
// tierMovable or more: one large object among many small ones is missed.
func tierAssumed(classes []apiv1.UsageClass) bool {
	for _, class := range classes {
		cost := class.EstimatedStorageCost
		if class.StorageClass == nil || *class.StorageClass != "INTELLIGENT_TIERING" || !hasAmount(&cost) {
			continue
		}

		if class.Subtree.FileCount == nil {
			continue
		}
		priced := *class.Subtree.FileCount - cost.UnpricedObjects
		if priced > 0 && cost.BillableBytes/priced >= tierMovable {
			return true
		}
	}

	return false
}

// tieringNote is the note of the Intelligent-Tiering objects that the
// classes of usage report price at Frequent Access, whether or not an amount
// has the mark of tierAssumed; empty when no such class has an amount.
func tieringNote(usage apiv1.PathUsage) string {
	for _, class := range usage.Classes {
		cost := class.EstimatedStorageCost
		if class.StorageClass == nil || *class.StorageClass != "INTELLIGENT_TIERING" || !hasAmount(&cost) {
			continue
		}

		truncated := usage.Coverage == apiv1.CoverageTruncated && usage.UnreadEntriesOnly == nil
		objects := "an unknown number of objects"
		if class.Subtree.FileCount != nil {
			objects = cellBound(plural(*class.Subtree.FileCount, "object"), truncated)
		}
		return "this Bucket holds " + objects + " (" + sizeCell(class.Subtree.SizeBytes, truncated) + ") in S3 Intelligent-Tiering, priced here at the Frequent Access rate, the highest tier; an amount that includes them, and what deleting them saves, can be lower."
	}

	return ""
}

// estimateNote is the one note of the estimate: its currency, that it uses
// list prices, the day of the price table (the oldest one's where several
// were read), and that bills and savings may differ. The full caveats are
// in the cost help topic.
func estimateNote(fetched time.Time, several bool) string {
	day := fetched.Format(time.DateOnly)
	if several {
		return "Estimated at list prices (oldest " + day + "), in USD; bills and savings may differ."
	}

	return "Estimated at " + day + " list prices, in USD; bills and savings may differ."
}

// costMarks says which marks the cells of COST/MO have, each of which a
// note says once.
type costMarks struct {
	bounded, tiered, assumed bool
}

// markedCells is the marks that cells of COST/MO have.
func markedCells(cells []string) costMarks {
	var marks costMarks
	for _, cell := range cells {
		marks.bounded = marks.bounded || strings.HasPrefix(cell, "≥")
		marks.tiered = marks.tiered || strings.Contains(cell, tierMark)
		marks.assumed = marks.assumed || strings.HasSuffix(cell, assumedMark)
	}

	return marks
}

// columnCells are the cells of rows under the column headed header, none
// when no column is.
func columnCells[T any](columns []column[T], header string, rows []T) []string {
	var cells []string
	for _, c := range columns {
		if c.header != header {
			continue
		}
		for _, row := range rows {
			cells = append(cells, c.text(row))
		}
	}

	return cells
}

// noteCosts writes the notes of a table's estimates: the estimate, then
// the note of each mark the cells have, the single Bucket's price list
// when named, and Azure's namespace where its table was read.
func (s *session) noteCosts(estimate string, marks costMarks, priceNote string, azure bool) {
	s.app.note(s.command, estimate)
	if marks.tiered {
		s.app.note(s.command, tierNote)
	}
	if priceNote != "" && (marks.assumed || priceNote != assumedGroupedNote) {
		s.app.note(s.command, priceNote)
	}
	if azure {
		s.app.note(s.command, azureLine)
	}
	if marks.bounded {
		s.app.note(s.command, boundNote)
	}
}

// isAzure reports that pricing is of Azure's table.
func isAzure(pricing *apiv1.StoragePricing) bool {
	return pricing != nil && pricing.Service == "azure-blob"
}

func hasAmount(cost *apiv1.EstimatedStorageCost) bool {
	return cost != nil && cost.MonthlyUsd != nil
}

// isAssumed reports that a part of cost's amount, or all, is at the list
// assumed for a Bucket at an S3-compatible endpoint.
func isAssumed(cost *apiv1.EstimatedStorageCost) bool {
	return hasAmount(cost) && cost.PriceBasis != nil && *cost.PriceBasis == apiv1.PriceBasisAssumed
}

// costCell is a cost in a cell: costLabel, with ≥ before a lower bound,
// the mark of tiered after it, and the mark of an assumed amount last.
func costCell(cost *apiv1.EstimatedStorageCost, bounded, tiered bool) string {
	cell := cellBound(costLabel(cost, bounded), bounded)
	if tiered && hasAmount(cost) {
		cell += tierMark
	}
	if isAssumed(cost) {
		cell += assumedMark
	}

	return cell
}

// priceBasisTSV is the tsv cell of cost's price_basis, null where there is
// no amount.
func priceBasisTSV(cost *apiv1.EstimatedStorageCost) string {
	if !hasAmount(cost) || cost.PriceBasis == nil {
		return tsvNull
	}

	return tsvValue(string(*cost.PriceBasis))
}

// costLabel rounds the wire's six-place amount using integer arithmetic:
// halves up, and a lower bound down from a millionth less, since the wire
// may have rounded it up by half of one, so that it bounds what was priced.
func costLabel(cost *apiv1.EstimatedStorageCost, bounded bool) string {
	if !hasAmount(cost) {
		return unknownCell
	}

	whole, fraction, _ := strings.Cut(*cost.MonthlyUsd, ".")
	dollars, _ := strconv.ParseInt(whole, 10, 64)
	if dollars == 0 && (fraction != "000000" || cost.BillableBytes > 0) {
		if bounded {
			return "$0"
		}
		return "<$1"
	}
	if bounded && fraction == "000000" && dollars > 0 {
		dollars--
	}
	if fraction >= "500000" && !bounded {
		dollars++
	}

	return "$" + costGroupedDigits(dollars)
}

// costGroupedDigits groups counts here until the shared numeric formatter lands.
func costGroupedDigits(n int64) string {
	digits := strconv.FormatInt(n, 10)
	var grouped strings.Builder
	for i, digit := range digits {
		if i != 0 && (len(digits)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(digit)
	}

	return grouped.String()
}

func unpricedCostLabel(cost *apiv1.EstimatedStorageCost) string {
	if cost == nil || cost.UnpricedObjects == 0 {
		return ""
	}

	unit := " files"
	if cost.UnpricedObjects == 1 {
		unit = " file"
	}

	return costGroupedDigits(cost.UnpricedObjects) + unit + ", " + sizeCell(cost.UnpricedBytes, false)
}
