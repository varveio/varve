// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/varveio/swath/reader/du/tree"

	"github.com/varveio/varve/internal/apiv1"
)

// The adaptive view's rows, fold rows and the total's included, as swath
// du chooses them: duViewRows when the terminal's height is unknown, else
// what fits with duViewAround lines left for the source line, the header
// and the prompt, and the lines of the notes under it, and never fewer
// than duViewLeast, the total and the largest few.
const (
	duViewRows   = 20
	duViewAround = 3
	duViewLeast  = 7
)

// duViewFits is how many rows the adaptive view has at most on this
// terminal with notes lines of notes under it.
func (a *app) duViewFits(notes int) int {
	if a.screen.height <= 0 {
		return duViewRows
	}

	return max(duViewLeast, a.screen.height-duViewAround-notes)
}

// drawsDuView reports whether du asks for the adaptive view
// (api/v1/spec/cli/commands/du.md, *Two forms*).
func (a *app) drawsDuView(depth, by string, sorted bool) bool {
	return (a.format == formatTable || a.format == formatWide) && depth == "" && by == "" && !sorted && a.screen.outTerminal
}

// writeDuView draws the adaptive view of usage report's largest, whose first
// item is TARGET: Swath's rows and renderer, with COST/MO and the mark of
// a registered path beside each row. It has as many rows as leave the
// notes under it on the terminal, those of after included, which du
// prints once the view is written.
func (s *session) writeDuView(now time.Time, at resolved, usage apiv1.PathUsage, largest []apiv1.UsageLargestEntry, after func() error) error {
	afterLines, err := s.noteLines(after)
	if err != nil {
		return err
	}
	limit := s.app.duViewFits(0)
	drawing, err := s.drawDuView(at, usage, largest, limit)
	for err == nil {
		var lines int
		if lines, err = s.noteLines(drawing.notes); err != nil || s.app.duViewFits(lines+afterLines) >= limit {
			break
		}
		limit = s.app.duViewFits(lines + afterLines)
		drawing, err = s.drawDuView(at, usage, largest, limit)
	}
	if err != nil {
		return err
	}

	if err := s.writeDuSource(now, usage, drawing.newer); err != nil {
		return err
	}
	if _, err := s.command.OutOrStdout().Write(drawing.body); err != nil {
		return err
	}
	s.app.screen.rowsPrinted()

	return drawing.notes()
}

// duViewDrawing is the adaptive view drawn with at most some rows: what it
// prints on standard output, whether a row draws on a newer read than the
// listing, and the notes that go under it.
type duViewDrawing struct {
	body  []byte
	newer bool
	notes func() error
}

// drawDuView draws the view of largest with at most limit rows.
func (s *session) drawDuView(at resolved, usage apiv1.PathUsage, largest []apiv1.UsageLargestEntry, limit int) (duViewDrawing, error) {
	filesystem, disk := at.storage.Kind == apiv1.StorageKindFilesystem, at.storage.ShownOnDisk()
	bounded := usage.Coverage == apiv1.CoverageTruncated && usage.UnreadEntriesOnly == nil
	view := newDuView(largest, filesystem, disk)
	rows, keys, held := view.rows(limit)
	hasCost := slices.ContainsFunc(largest, func(item apiv1.UsageLargestEntry) bool { return hasAmount(item.EstimatedStorageCost) })

	var columns []tree.Column
	var marks costMarks
	if hasCost {
		costs := view.costCells(rows, keys, held, tierAssumed(usage.Classes), bounded)
		marks = markedCells(costs)
		columns = append(columns, tree.Column{Heading: "COST/MO", Align: tree.Right, Cells: costs})
	}
	columns = append(columns, tree.Column{Heading: "REG", Align: tree.Left, Cells: view.markCells(rows, keys)})

	for index := range rows {
		rows[index].Name = printablePath(rows[index].Name)
	}

	label := printableTarget(at.shown(usage.Path))
	layout := tree.Layout{
		Label:        label,
		Width:        s.app.screen.width,
		Color:        s.app.color(),
		Loc:          time.UTC,
		CountHeading: "files",
		Unknown:      unknownCell,
		FoldBlank:    true,
	}
	if disk {
		layout.SizeHeading = "on disk"
	}
	if bounded {
		layout.Bound = "≥"
	}
	if s.app.flags.noTruncate {
		layout.Width = math.MaxInt32
	}
	body, costShown, err := s.renderDuView(layout, rows, columns)
	notes := func() error {
		s.noteDuLeftOut(at, usage)
		s.noteDuFolderMarkers(at, usage)
		if usage.NestedMountCount != nil {
			s.app.noteOtherDisks(s.command, *usage.NestedMountCount)
		}
		s.noteDu(at, usage, hasCost && costShown, marks, false)
		return nil
	}

	return duViewDrawing{body: body, newer: view.showsNewerRead(keys, usage), notes: notes}, err
}

// noteLines is how many lines of the terminal what write prints on
// standard error takes at its width, with the empty line before them.
func (s *session) noteLines(write func() error) (int, error) {
	stderr := s.command.ErrOrStderr()
	var notes bytes.Buffer
	s.command.SetErr(&notes)
	err := write()
	s.command.SetErr(stderr)
	if err != nil || notes.Len() == 0 {
		return 0, err
	}

	lines := 1
	for line := range strings.Lines(notes.String()) {
		lines++
		if width := s.app.screen.width; width > 0 {
			lines += max(0, cells(strings.TrimSuffix(line, "\n"))-1) / width
		}
	}

	return lines, nil
}

// showsNewerRead checks the item whose figures each shown row carries.
func (view duView) showsNewerRead(keys [][]string, usage apiv1.PathUsage) bool {
	for i, rowKeys := range keys {
		if len(rowKeys) == 0 {
			continue
		}
		observed := view.items[rowKeys[0]].ObservedAt
		if observed == nil && i == 0 {
			observed = usage.RowObservedAt
		}
		if observed != nil && observed.After(usage.ObservedAt.Time) {
			return true
		}
	}

	return false
}

// renderDuView draws Swath's view, without its first line, the heading,
// under --no-header. It reports whether the view has COST/MO, which Swath
// leaves out of a view too narrow for it.
func (s *session) renderDuView(layout tree.Layout, rows []tree.Row, columns []tree.Column) ([]byte, bool, error) {
	var drawn bytes.Buffer
	if err := tree.Render(&drawn, layout, rows, columns...); err != nil {
		return nil, false, err
	}

	heading, body, _ := bytes.Cut(drawn.Bytes(), []byte("\n"))
	if !s.app.flags.noHeader {
		body = drawn.Bytes()
	}

	return body, bytes.Contains(heading, []byte("COST/MO")), nil
}

// color reports whether standard output may be colored: it is a
// terminal, and neither --no-color, NO_COLOR nor TERM=dumb stops it.
func (a *app) color() bool {
	return a.screen.outTerminal && !a.flags.noColor && a.env("NO_COLOR") == "" && a.env("TERM") != "dumb"
}

// duView is the largest items of a usage report as Swath's tree, which keys
// a prefix with a trailing "/", the items by those keys, and the keys of
// the items directly inside each.
type duView struct {
	tree     *tree.Tree
	items    map[string]apiv1.UsageLargestEntry
	children map[string][]string
}

// newDuView is the view of largest. filesystem says that a folder's path has
// no trailing "/", and disk that the figure of an item is its space on disk,
// in which the items of a level can overlap.
func newDuView(largest []apiv1.UsageLargestEntry, filesystem, disk bool) duView {
	view := duView{
		tree:     &tree.Tree{Overlap: disk},
		items:    make(map[string]apiv1.UsageLargestEntry, len(largest)),
		children: make(map[string][]string),
	}
	for index, item := range largest {
		node := tree.Node{
			Key:      item.Path,
			Children: item.EntryCount,
		}
		if filesystem && node.Key != "" && item.Kind == apiv1.EntryKindDirectory {
			node.Key += "/"
		}
		if item.Subtree.FileCount != nil {
			node.Objects = *item.Subtree.FileCount
		}
		if item.Kind == apiv1.EntryKindObjectAndPrefix {
			// The object at its key is one more of what its row holds, so
			// that Select never shares the row with its one child.
			node.Children++
		}
		size := item.Subtree.SizeBytes
		if disk && item.Subtree.AllocatedBytes != nil {
			size = item.Subtree.AllocatedBytes
		}
		if size != nil {
			node.Bytes = *size
		}
		if item.LastModifiedAt != nil {
			newest := item.LastModifiedAt.Time
			node.Newest = &newest
		}
		view.items[node.Key] = item
		if index == 0 {
			view.tree.Total = node
			continue
		}
		view.tree.Nodes = append(view.tree.Nodes, node)
		parent := duViewParent(node.Key)
		view.children[parent] = append(view.children[parent], node.Key)
	}

	return view
}

// duViewParent is the key of the prefix a key below the origin is directly
// inside.
func duViewParent(key string) string {
	return key[:strings.LastIndexByte(key[:len(key)-1], '/')+1]
}

// duViewRowKeys rebuilds the keys Select's rows stand for, which a row
// gives only below its parent's: for each row, the keys of the nodes it
// shows, the first whose sums it carries, and more than one when a prefix
// shares its row with its one child ("api/2025/"). A fold row has none.
func duViewRowKeys(rows []tree.Row) [][]string {
	keys := make([][]string, len(rows))
	var above []string
	for index, row := range rows {
		if row.Fold {
			continue
		}
		if row.Level == 0 {
			keys[index] = []string{row.Name}
			above = []string{row.Name}
			continue
		}

		// Below an origin with no trailing /, a name follows the origin's
		// own parent.
		parent := above[row.Level-1]
		parent = parent[:strings.LastIndexByte(parent, '/')+1]
		name := row.Name
		for name != "" {
			end := strings.IndexByte(name, '/') + 1
			if end == 0 || end == len(name) {
				end = len(name)
			}
			parent += name[:end]
			keys[index] = append(keys[index], parent)
			name = name[end:]
		}
		above = append(above[:row.Level], parent)
	}

	return keys
}

// rows is Swath's selection of at most limit rows with cells taken from
// each row's owner. Selection uses space on disk where known for a
// Filesystem and file length otherwise. The third result identifies the
// children of folds whose figures can be read directly from the answer.
func (view duView) rows(limit int) ([]tree.Row, [][]string, [][]string) {
	rows := tree.Select(view.tree, limit)
	keys := duViewRowKeys(rows)
	kept := make([]tree.Row, 0, len(rows))
	keptKeys := make([][]string, 0, len(rows))
	held := make([][]string, 0, len(rows))
	keep := func(row tree.Row, rowKeys, rowHeld []string) {
		kept = append(kept, row)
		keptKeys = append(keptKeys, rowKeys)
		held = append(held, rowHeld)
	}

	var owners []string
	var shown [][]string
	for index, row := range rows {
		if !row.Fold {
			if row.Level > 0 {
				shown[row.Level-1] = append(shown[row.Level-1], keys[index][0])
			}
			owners = append(owners[:row.Level], keys[index][len(keys[index])-1])
			shown = append(shown[:row.Level], nil)
			view.measureRow(&row, keys[index][0])
			keep(row, keys[index], nil)
			continue
		}

		parent := owners[row.Level-1]
		visible := shown[row.Level-1]
		hidden, ok := view.hiddenChildren(parent, visible)
		switch {
		case view.tree.Overlap:
			if ok && len(hidden) == 1 {
				view.measureRow(&row, hidden[0])
			}
			keep(row, nil, nil)
		case !ok:
			// A residual is unknown if any operand is unknown.
			view.markUnknown(&row, parent)
			for _, key := range visible {
				view.markUnknown(&row, key)
			}
			keep(row, nil, nil)
		case len(hidden) > 0:
			// Exclude the object at the prefix's own key.
			keep(view.foldOf(row.Level, hidden), nil, hidden)
		}
	}

	return kept, keptKeys, held
}

// measureRow uses the row owner's figures, including its own disk blocks
// when it shares a row with a child.
func (view duView) measureRow(row *tree.Row, key string) {
	measure := view.items[key].Subtree
	row.ObjectsUnknown = measure.FileCount == nil
	if !row.ObjectsUnknown {
		row.Objects = *measure.FileCount
	}
	size := measure.SizeBytes
	if view.tree.Overlap {
		size = measure.AllocatedBytes
	}
	row.BytesUnknown = size == nil
	if !row.BytesUnknown {
		row.Bytes = *size
	}
}

// markUnknown propagates missing operands into a Bucket fold.
func (view duView) markUnknown(row *tree.Row, key string) {
	measure := view.items[key].Subtree
	row.BytesUnknown = row.BytesUnknown || measure.SizeBytes == nil
	row.ObjectsUnknown = row.ObjectsUnknown || measure.FileCount == nil
}

// hiddenChildren are the children omitted from shown when the answer
// lists all children of a disk folder or an object sharing a prefix.
func (view duView) hiddenChildren(owner string, shown []string) ([]string, bool) {
	item := view.items[owner]
	children := view.children[owner]
	if (!view.tree.Overlap && item.Kind != apiv1.EntryKindObjectAndPrefix) || int64(len(children)) != item.EntryCount {
		return nil, false
	}

	var hidden []string
	for _, key := range children {
		if !slices.Contains(shown, key) {
			hidden = append(hidden, key)
		}
	}

	return hidden, true
}

// foldOf is the fold row, at level, of the items of keys: their sums, and
// the newest of their times, unknown when one is.
func (view duView) foldOf(level int, keys []string) tree.Row {
	fold := tree.Row{Level: level, Fold: true, More: int64(len(keys))}
	dated := true
	for _, key := range keys {
		item := view.items[key]
		if item.Subtree.SizeBytes != nil {
			fold.Bytes += *item.Subtree.SizeBytes
		}
		if item.Subtree.FileCount != nil {
			fold.Objects += *item.Subtree.FileCount
		}
		view.markUnknown(&fold, key)
		switch {
		case item.LastModifiedAt == nil:
			dated = false
		case fold.Newest == nil || item.LastModifiedAt.After(*fold.Newest):
			newest := item.LastModifiedAt.Time
			fold.Newest = &newest
		}
	}
	if !dated {
		fold.Newest = nil
	}

	return fold
}

// costCells are COST/MO for each row: a node's cost, and a fold's the
// cost of the items it holds, or else of its parent's row without that of
// the rows shown under it. The first row, TARGET's, has the mark of
// Intelligent-Tiering when tiered; no other row can (duRows).
func (view duView) costCells(rows []tree.Row, keys, held [][]string, tiered, bounded bool) []string {
	cells := make([]string, len(rows))
	var parents []*apiv1.EstimatedStorageCost
	var shown [][]*apiv1.EstimatedStorageCost
	for index, row := range rows {
		switch {
		case row.Fold && held[index] != nil:
			var costs []*apiv1.EstimatedStorageCost
			for _, key := range held[index] {
				costs = append(costs, view.items[key].EstimatedStorageCost)
			}
			cells[index] = foldCostCell(costs, nil, row.Objects, bounded)
			continue
		case row.Fold:
			cells[index] = foldCostCell(parents[row.Level-1:row.Level], shown[row.Level-1], row.Objects, bounded)
			continue
		}

		cost := view.items[keys[index][0]].EstimatedStorageCost
		cells[index] = unknownCell
		if hasAmount(cost) {
			cells[index] = costCell(cost, bounded || cost.UnpricedObjects > 0, tiered && row.Level == 0)
		}
		if row.Level > 0 {
			shown[row.Level-1] = append(shown[row.Level-1], cost)
		}
		parents = append(parents[:row.Level], cost)
		shown = append(shown[:row.Level], nil)
	}

	return cells
}

// markCells are the mark of a row that shows a registered path.
func (view duView) markCells(rows []tree.Row, keys [][]string) []string {
	cells := make([]string, len(rows))
	for index := range rows {
		for _, key := range keys[index] {
			if view.items[key].Registered {
				cells[index] = "yes"
			}
		}
	}

	return cells
}

// foldCostCell is the cost of what a fold of objects holds: the costs of
// held without those of shown. It is unknownCell when none of those
// objects has a price, and empty when a cost is missing or does not add up.
func foldCostCell(held, shown []*apiv1.EstimatedStorageCost, objects int64, bounded bool) string {
	var sum costSum
	for _, cost := range held {
		if !sum.add(cost, 1) {
			return ""
		}
	}
	for _, cost := range shown {
		if !sum.add(cost, -1) {
			return ""
		}
	}
	// Each cost is rounded to the millionth on its own, by up to half of
	// one, so what is left of a parent without its rows can come out below
	// zero, and above what was priced by half a millionth a cost. A lower
	// bound takes off that half a cost, rounded up, less the one millionth
	// costLabel takes off itself.
	bounded = bounded || sum.unpriced > 0
	if bounded {
		sum.amount -= int64(len(held)+len(shown)+1)/2 - 1
	}
	sum.amount = max(sum.amount, 0)
	if objects > 0 && sum.unpriced >= objects {
		return unknownCell
	}

	rest := apiv1.EstimatedStorageCost{
		BillableBytes:   sum.billable,
		MonthlyUsd:      new(fmt.Sprintf("%d.%06d", sum.amount/1_000_000, sum.amount%1_000_000)),
		UnpricedObjects: sum.unpriced,
	}
	if sum.assumed {
		rest.PriceBasis = new(apiv1.PriceBasisAssumed)
	}
	return costCell(&rest, bounded, false)
}

// costSum adds up costs: the amount in millionths of a dollar, the
// billable bytes, the objects without a price, and whether a cost it
// added is assumed.
type costSum struct {
	amount, billable, unpriced int64
	assumed                    bool
}

// add adds cost, or takes it away for a sign of -1; a cost without an
// amount is of objects none of which has a price. It reports false for
// no cost, or an amount that does not parse.
func (sum *costSum) add(cost *apiv1.EstimatedStorageCost, sign int64) bool {
	if cost == nil {
		return false
	}
	if cost.MonthlyUsd != nil {
		part, ok := microDollars(*cost.MonthlyUsd)
		if !ok {
			return false
		}
		sum.amount += sign * part
	}
	sum.billable += sign * cost.BillableBytes
	sum.unpriced += sign * cost.UnpricedObjects
	sum.assumed = sum.assumed || (sign > 0 && isAssumed(cost))

	return true
}

// microDollars is a wire amount, a decimal with six places, in millionths
// of a dollar.
func microDollars(amount string) (int64, bool) {
	whole, fraction, ok := strings.Cut(amount, ".")
	if !ok || len(fraction) != 6 {
		return 0, false
	}
	dollars, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || dollars < 0 || dollars > math.MaxInt64/1_000_000-1 {
		return 0, false
	}
	millionths, err := strconv.ParseInt(fraction, 10, 64)
	if err != nil || millionths < 0 {
		return 0, false
	}

	return dollars*1_000_000 + millionths, true
}
