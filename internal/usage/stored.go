// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"fmt"
	"slices"
	"time"
)

// StoredParts are the panels an answer from stored totals can count
// (FromStored): those that the profile of a subtree and the own totals of
// its registered paths hold. A timeline is one of them at a resolution of
// a month or coarser only.
const StoredParts = PartSizes | PartAges | PartTimeline | PartTypes | PartTags | PartDescribed | PartKinds

// Stored is what the record keeps for the root of a Bucket or one of its
// registered paths, from one count of the inventory in use
// (AnalyzeInventory): the profile of its whole subtree, and the own totals of
// every registered path at or under it, by path.
type Stored struct {
	Profile Profile
	Own     map[string]OwnFigures
}

// Unanswered says why stored totals do not answer a request, which a scan
// of the listing would.
type Unanswered string

const (
	// UnansweredFilter is a filter, which keeps some files and not others.
	UnansweredFilter Unanswered = "filter"
	// UnansweredTree is a tree deeper than the path's immediate children,
	// or every folder at every depth (Request.Largest).
	UnansweredTree Unanswered = "tree"
	// UnansweredFigures is stored totals that do not fit the request:
	// counted at other class minimums or against another listing end, of
	// a registered path missing from them, or of a Filesystem.
	UnansweredFigures Unanswered = "figures"
)

// UnansweredError is a request stored totals cannot answer at all
// (FromStored), for Reason.
type UnansweredError struct {
	Reason Unanswered
	Detail string
}

func (err *UnansweredError) Error() string {
	return "usage: stored totals do not answer this request: " + string(err.Reason) + ": " + err.Detail
}

// FromStored answers request, of the scope whose stored totals are
// stored, as Compute answers it from a scan of the same listing at the
// manifest they were counted from, with the same registered paths: the
// summary, the immediate children, and the panels among StoredParts.
// Missing lists the panels request asks for that it leaves out: the median
// and largest one percent, the largest files, the inspection lists and the
// hints, which need each file, the panel path where the scope holds one
// folder alone, and a timeline finer than a month. It refuses, with an
// UnansweredError, a request no answer from stored totals can give: a
// filter, a tree below the immediate children, the largest view, a
// Filesystem's measures, and figures that do not fit the request.
//
// The child folders are the profile's 256 leading ones; Other and
// OtherChildren hold the rest. A timeline at ResolutionAuto takes the
// finest of a month, a quarter and a year that shows its window in at
// most 60 bins, which a scan would take finer where the window is short.
// No folder or row has an observation time (Folder.ObservedAt,
// Result.RowObservedAt).
func FromStored(request Request, stored Stored) (Result, Parts, error) {
	profile := stored.Profile
	if err := storedRefusal(request, profile); err != nil {
		return Result{}, 0, err
	}

	classes := newClassIndex(request.ClassMinimums)
	total, err := profileSplit(&classes, profile.Classes)
	if err != nil {
		return Result{}, 0, err
	}
	direct, err := profileSplit(&classes, profile.Direct.Classes)
	if err != nil {
		return Result{}, 0, err
	}
	scoped := profileMeasure(profile.Total.ProfileCount)
	result := Result{
		Scope:         request.Scope,
		Scoped:        scoped,
		Total:         scoped,
		ScopedMarkers: profile.FolderMarkers,
		TotalMarkers:  profile.FolderMarkers,
		Direct:        profileMeasure(profile.Direct.ProfileCount),
		DirectClasses: classes.groups(direct),
		Classes:       classes.groups(total),
	}
	if request.ChildDepth > 0 {
		result.Children, err = storedChildren(&classes, profile.Children.Top)
		if err != nil {
			return Result{}, 0, err
		}
		result.Other = profileMeasure(profile.Children.Other)
		result.OtherChildren = int(profile.Children.Folders) - len(profile.Children.Top)
	}

	owners, ownerClasses, inScope, err := storedOwners(request, stored, &classes)
	if err != nil {
		return Result{}, 0, err
	}
	ownRest(request, scoped, total, owners, ownerClasses, inScope)
	storedPanels(request, &result, &classes, owners, ownerClasses, inScope)
	missing := request.Parts &^ StoredParts
	if request.Parts.has(PartSizes) {
		result.Sizes = make([]Group, len(sizeLabels))
		for band, label := range sizeLabels {
			result.Sizes[band] = Group{Label: label, Measure: profileGroupMeasure(profile.Sizes, band, label)}
		}
	}
	if request.Parts.has(PartAges) {
		result.Ages = make([]Group, len(ageLabels))
		for band, label := range ageLabels {
			result.Ages[band] = Group{Label: label, Measure: profileGroupMeasure(profile.Ages, band, label)}
		}
	}
	if request.Parts.has(PartTypes) {
		result.Types = storedTypes(profile.Extensions)
	}
	if request.Parts.has(PartTimeline) {
		timeline, ok := monthTimeline(profile.Months, profile.Reference, request.Resolution)
		if ok {
			result.Timeline = timeline
		} else {
			missing |= PartTimeline
		}
	}
	return result, missing, nil
}

// ChildParts are the panels an answer from the figures of a child folder
// in its parent's profile can count (FromStoredChild): those that follow
// from the registered paths' own totals and their tags.
const ChildParts = PartTags | PartDescribed | PartKinds

// FromStoredChild answers request, of a scope that is not registered and
// that the profile of stored, the nearest registered path above it, names
// as child, one of its immediate child folders, as Compute answers it from
// a scan of the same listing at the manifest it was counted from, with the
// same registered paths: the summary of the whole scope, by storage class,
// with its folder markers, the registered paths, the unregistered and
// described objects and the tags. The figures do not tell the objects
// directly in the scope from those in its child folders: Undivided is
// set, Direct is empty and no child is listed, whatever the depth.
// Missing lists the panels request asks for beyond ChildParts. It refuses,
// with an UnansweredError, what FromStored refuses.
func FromStoredChild(request Request, stored Stored, child ProfileChild) (Result, Parts, error) {
	profile := stored.Profile
	if err := storedRefusal(request, profile); err != nil {
		return Result{}, 0, err
	}

	classes := newClassIndex(request.ClassMinimums)
	total, err := profileSplit(&classes, child.Classes)
	if err != nil {
		return Result{}, 0, err
	}
	scoped := profileMeasure(child.ProfileCount)
	result := Result{
		Scope:         request.Scope,
		Scoped:        scoped,
		Total:         scoped,
		ScopedMarkers: child.FolderMarkers,
		TotalMarkers:  child.FolderMarkers,
		Classes:       classes.groups(total),
		Undivided:     true,
	}

	owners, ownerClasses, inScope, err := storedOwners(request, stored, &classes)
	if err != nil {
		return Result{}, 0, err
	}
	ownRest(request, scoped, total, owners, ownerClasses, inScope)
	storedPanels(request, &result, &classes, owners, ownerClasses, inScope)
	return result, request.Parts &^ ChildParts, nil
}

// ownRest gives the nearest registered path above the scope what no
// registered path in the scope owns of scoped, as a scan's tally gives it
// to that path: nothing in a registered scope, whose own totals and those
// of the paths under it hold all of it, and in a scope that is not
// registered, the objects under no registered path in it.
func ownRest(request Request, scoped Measure, total classSplit, owners []Measure, ownerClasses []classSplit, inScope []bool) {
	rest, restClasses := scoped, slices.Clone(total)
	for slot := range owners {
		if inScope[slot] {
			rest.remove(owners[slot])
			restClasses.remove(ownerClasses[slot])
		}
	}
	if rest == (Measure{}) {
		return
	}
	records := newRegistry(request.Registrations, false, request.DescribeRoot)
	above := records.nearestAbove(request.Scope)
	owners[above].merge(rest)
	ownerClasses[above].merge(restClasses, nil)
}

// AddOwn is the own totals of two paths as one path's: counts and
// classes added, the newest time the newer, with the objects that have it,
// or none when either has an object and no newest time, as OwnFigures
// states.
func AddOwn(own, other OwnFigures) OwnFigures {
	switch {
	case other.Objects == 0 && len(other.Classes) == 0:
		return own
	case own.Objects == 0 && len(own.Classes) == 0:
		return other
	}
	sum := OwnFigures{Measure: own.Measure}
	sum.Measure.merge(other.Measure)
	if own.Newest != nil && other.Newest != nil {
		newest, files := *own.Newest, own.NewestFiles
		switch {
		case other.Newest.After(newest):
			newest, files = *other.Newest, other.NewestFiles
		case other.Newest.Equal(newest):
			files += other.NewestFiles
		}
		sum.Newest, sum.NewestFiles = &newest, files
	}
	sum.Classes = slices.Clone(own.Classes)
	for _, class := range other.Classes {
		at := slices.IndexFunc(sum.Classes, func(kept OwnClass) bool { return kept.Label == class.Label && kept.Minimum == class.Minimum })
		if at < 0 {
			sum.Classes = append(sum.Classes, class)
			continue
		}
		kept := &sum.Classes[at]
		kept.Measure.merge(class.Measure)
		kept.Billable += class.Billable
		kept.AtMinimum += class.AtMinimum
	}
	return sum
}

// FoldOwn is AddOwn for figures stored with one row for each class: false
// where a class of the two was counted at another minimum.
func FoldOwn(held, own OwnFigures) (OwnFigures, bool) {
	sum := AddOwn(held, own)
	labels := map[string]bool{}
	for _, class := range sum.Classes {
		if labels[class.Label] {
			return OwnFigures{}, false
		}
		labels[class.Label] = true
	}
	return sum, true
}

// ClassesAtMinimums reports whether every class of classes was counted at
// the minimum that minimums, a rate card's class minimums, has for it now;
// a class the card does not name has a minimum of 0. Billable bytes
// counted at another minimum, as after a change of the Bucket's settings,
// which clears nothing, are not priced and not read against.
func ClassesAtMinimums(classes []OwnClass, minimums map[string]int64) bool {
	for _, class := range classes {
		if class.Minimum != minimums[class.Label] {
			return false
		}
	}
	return true
}

// OwnChange is how taking some of a path's own objects away from its own
// totals came out (SubtractOwn).
type OwnChange int

const (
	// OwnExact is the own totals of the objects left.
	OwnExact OwnChange = iota
	// OwnUnknown is objects left whose figures the two cannot tell: the
	// objects taken away hold every one modified at the newest time, or
	// one with no time beside the objects left, or a class counted at
	// another minimum.
	OwnUnknown
	// OwnInconsistent is objects taken away that are not among own's: a
	// figure would fall below zero, or they hold a class, a time or a
	// newer object own does not.
	OwnInconsistent
)

// SubtractOwn is own's figures with part's objects, some of own's, taken
// away, and whether those are exact (OwnChange): counts and classes less
// part's, a class with no object left dropped, and the newest time own's
// unless part holds every own object modified then.
func SubtractOwn(own, part OwnFigures) (OwnFigures, OwnChange) {
	left, known, change := subtractOwn(own, part)
	if change == OwnExact && !known {
		return OwnFigures{}, OwnUnknown
	}
	return left, change
}

// ReplaceOwn is own's figures with part's objects, some of own's, replaced
// by with's: SubtractOwn, then AddOwn. Where what is left of own cannot
// tell its newest time, with's tells the sum's: an object of with's with
// no time, or with's newest time at or after own's, which was newer than
// every object left.
func ReplaceOwn(own, part, with OwnFigures) (OwnFigures, OwnChange) {
	left, known, change := subtractOwn(own, part)
	if change != OwnExact {
		return OwnFigures{}, change
	}
	sum, ok := FoldOwn(left, with)
	if !ok {
		return OwnFigures{}, OwnUnknown
	}
	switch {
	case known:
		return sum, OwnExact
	case with.Objects > 0 && with.Newest == nil:
		return sum, OwnExact
	case own.Newest != nil && with.Newest != nil && !with.Newest.Before(*own.Newest):
		sum.Newest, sum.NewestFiles = with.Newest, with.NewestFiles
		return sum, OwnExact
	}
	return OwnFigures{}, OwnUnknown
}

// subtractOwn is SubtractOwn with the counts and classes of what is left
// also where its newest time is not known, which known says: change is
// OwnUnknown only for a class counted at another minimum.
func subtractOwn(own, part OwnFigures) (left OwnFigures, known bool, change OwnChange) {
	left = OwnFigures{Measure: own.Measure, Classes: slices.Clone(own.Classes)}
	left.Measure.remove(part.Measure)
	if left.Objects < 0 || left.Bytes < 0 || left.Unsized < 0 || left.Unsized > left.Objects {
		return OwnFigures{}, false, OwnInconsistent
	}
	for _, class := range part.Classes {
		at := slices.IndexFunc(left.Classes, func(kept OwnClass) bool { return kept.Label == class.Label })
		if at < 0 {
			return OwnFigures{}, false, OwnInconsistent
		}
		kept := &left.Classes[at]
		if kept.Minimum != class.Minimum {
			return OwnFigures{}, false, OwnUnknown
		}
		kept.Measure.remove(class.Measure)
		kept.Billable -= class.Billable
		kept.AtMinimum -= class.AtMinimum
		if kept.Objects < 0 || kept.Bytes < 0 || kept.Unsized < 0 || kept.Billable < kept.Bytes || kept.AtMinimum < 0 ||
			kept.Unsized > kept.Objects || kept.AtMinimum > kept.Objects-kept.Unsized || kept.Objects == 0 && kept.Billable > 0 {
			return OwnFigures{}, false, OwnInconsistent
		}
	}
	left.Classes = slices.DeleteFunc(left.Classes, func(class OwnClass) bool { return class.Objects == 0 })
	slices.SortFunc(left.Classes, func(a, b OwnClass) int { return compareGroups(a.Group, b.Group, RankByBytes) })

	switch {
	case left.Objects == 0:
		return left, true, OwnExact
	case part.Objects == 0:
		left.Newest, left.NewestFiles = own.Newest, own.NewestFiles
		return left, true, OwnExact
	case own.Newest == nil && part.Newest != nil:
		// The objects own has with no time, or every one of them, stay.
		return left, true, OwnExact
	case own.Newest == nil:
		return left, false, OwnExact
	case part.Newest == nil || part.Newest.After(*own.Newest):
		return OwnFigures{}, false, OwnInconsistent
	case part.Newest.Before(*own.Newest):
		left.Newest, left.NewestFiles = own.Newest, own.NewestFiles
		return left, true, OwnExact
	case part.NewestFiles < own.NewestFiles:
		left.Newest, left.NewestFiles = own.Newest, own.NewestFiles-part.NewestFiles
		return left, true, OwnExact
	case part.NewestFiles == own.NewestFiles:
		return left, false, OwnExact
	}
	return OwnFigures{}, false, OwnInconsistent
}

// storedRefusal is the UnansweredError of a request that the stored
// totals of profile do not answer at all (FromStored), nil if none.
func storedRefusal(request Request, profile Profile) error {
	switch {
	case request.FilesystemMeasures || request.Components:
		return &UnansweredError{Reason: UnansweredFigures, Detail: "a Filesystem has no stored totals"}
	case !request.Filter.IsEmpty():
		return &UnansweredError{Reason: UnansweredFilter, Detail: "a filter needs each file"}
	case request.Largest || request.ChildDepth > 1:
		return &UnansweredError{Reason: UnansweredTree, Detail: "stored totals hold the immediate children alone"}
	case !request.Reference.IsZero() && !request.Reference.Equal(profile.Reference):
		return &UnansweredError{Reason: UnansweredFigures, Detail: "the profile was counted against another listing end"}
	}
	return nil
}

// profileSplit is rows by the indexes of classes, refused where a class
// was counted at another minimum than the request's.
func profileSplit(classes *classIndex, rows []ProfileClass) (classSplit, error) {
	var split classSplit
	for _, row := range rows {
		slot := classes.of([]byte(row.StorageClass))
		if slot.minimum != row.MinimumBytes {
			return nil, &UnansweredError{Reason: UnansweredFigures, Detail: fmt.Sprintf("class %q was counted at a minimum of %d bytes, not %d", row.StorageClass, row.MinimumBytes, slot.minimum)}
		}
		split.grow(slot.index + 1)
		split[slot.index].merge(classMeasure{
			Measure:   Measure{Objects: row.Files, Bytes: row.Bytes, Unsized: row.UnsizedFiles},
			billable:  row.BillableBytes,
			atMinimum: row.FilesAtMinimum,
		})
	}
	return split, nil
}

// storedPanels sets in result what follows from what each slot of
// request's registrations owns in the scope (storedOwners): the
// registered paths, the unregistered objects, and the described objects
// and tags where asked for.
func storedPanels(request Request, result *Result, classes *classIndex, owners []Measure, ownerClasses []classSplit, inScope []bool) {
	records := newRegistry(request.Registrations, false, request.DescribeRoot)
	var partition ownerPartition
	result.Registered = records.registeredPaths(owners, request.Ranking, nil, partition, inScope)
	var unregistered Measure
	for slot, share := range owners {
		if !inScope[slot] {
			unregistered.merge(share)
		}
	}
	result.Unregistered = partition.own(noRegistration, unregistered)
	if request.Parts.has(PartDescribed) {
		result.Described = records.describedTotal(owners, nil)
	}
	if request.Parts.has(PartTags) {
		result.Tags = records.tagBreakdowns(owners, ownerClasses, classes, result.Scoped, nil)
	}
}

// StoredChildren are the child folders a profile names (ProfileChildren.Top),
// each with its whole figures, as FromStored gives them, with their objects
// by storage class counted at classMinimums. A folder holding only the
// object at its own key is no child folder (ProfileChildren), and Exact
// marks one that holds that object and more. It refuses, with an
// UnansweredError, class rows counted at other minimums than
// classMinimums, whose costs would differ.
func StoredChildren(profile Profile, classMinimums map[string]int64) ([]Folder, error) {
	classes := newClassIndex(classMinimums)
	return storedChildren(&classes, profile.Children.Top)
}

func storedChildren(classes *classIndex, top []ProfileChild) ([]Folder, error) {
	var children []Folder
	for _, child := range top {
		split, err := profileSplit(classes, child.Classes)
		if err != nil {
			return nil, err
		}
		children = append(children, Folder{
			Group:   Group{Label: child.Key(), Measure: profileMeasure(child.ProfileCount)},
			Newest:  child.LastModifiedAt,
			Classes: classes.groups(split),
			Exact:   child.Exact,
		})
	}
	return children, nil
}

// storedOwners gives each slot of request's registrations what it owns in
// the scope, with its split by storage class, and says which slots are at
// or under the scope, as a scan's tally does (newScanPlan): every object
// in the scope of a registered path is owned by it or one below it, so a
// slot above or beside the scope owns nothing in it.
func storedOwners(request Request, stored Stored, classes *classIndex) ([]Measure, []classSplit, []bool, error) {
	rows := request.Registrations
	owners := make([]Measure, len(rows)+1)
	ownerClasses := make([]classSplit, len(rows)+1)
	inScope := make([]bool, len(rows)+1)
	for index, row := range rows {
		slot := index + 1
		if len(row.Path) < len(request.Scope) || row.Path[:len(request.Scope)] != request.Scope {
			continue
		}
		inScope[slot] = true
		own, ok := stored.Own[row.Path]
		if !ok {
			return nil, nil, nil, &UnansweredError{Reason: UnansweredFigures, Detail: fmt.Sprintf("no own totals for %q", row.Path)}
		}
		owners[slot] = own.Measure
		for _, class := range own.Classes {
			at := classes.of([]byte(class.Label))
			if at.minimum != class.Minimum {
				return nil, nil, nil, &UnansweredError{Reason: UnansweredFigures, Detail: fmt.Sprintf("class %q was counted at another minimum", class.Label)}
			}
			ownerClasses[slot].grow(at.index + 1)
			ownerClasses[slot][at.index].merge(classMeasure{Measure: class.Measure, billable: class.Billable, atMinimum: class.AtMinimum})
		}
	}
	return owners, ownerClasses, inScope, nil
}

func profileMeasure(count ProfileCount) Measure {
	return Measure{Objects: count.Files, Bytes: count.Bytes, Unsized: count.UnsizedFiles}
}

// profileGroupMeasure is the measure of the band at index of groups, which
// a profile lists in the order of labels; none where it lacks the band.
func profileGroupMeasure(groups []ProfileGroup, index int, label string) Measure {
	if index >= len(groups) || groups[index].Label != label {
		return Measure{}
	}
	group := groups[index]
	return Measure{Objects: group.Files, Bytes: group.Bytes, Unsized: group.UnsizedFiles}
}

// storedTypes is a profile's extensions as a scan's rollup gives them:
// its leading rollupRows, and the rest in Other.
func storedTypes(extensions ProfileRollup) Rollup {
	rollup := Rollup{Other: profileMeasure(extensions.Other), Distinct: extensions.Distinct, Capped: extensions.Capped}
	for index, group := range extensions.Top {
		measure := Measure{Objects: group.Files, Bytes: group.Bytes, Unsized: group.UnsizedFiles}
		if index < rollupRows {
			rollup.Top = append(rollup.Top, Group{Label: group.Label, Measure: measure})
			continue
		}
		rollup.Other.merge(measure)
	}
	if rollup.Top == nil {
		rollup.Top = []Group{}
	}
	return rollup
}

// monthTimeline is the timeline of the objects counted by calendar month,
// each at or before reference, as a scan's would be at requested: false
// for a resolution finer than a month. At ResolutionAuto it chooses among
// a month, a quarter and a year alone (modifiedCounts.timeline).
func monthTimeline(months []ProfileGroup, reference time.Time, requested Resolution) (Timeline, bool) {
	if requested != ResolutionAuto && requested < ResolutionMonth {
		return Timeline{}, false
	}
	reference = reference.UTC()
	referenceDay := floorDiv(reference.UnixMicro(), microsecondsPerDay)
	var counts modifiedCounts
	for _, month := range months {
		start, err := time.Parse("2006-01", month.Label)
		if err != nil {
			return Timeline{}, false
		}
		measure := Measure{Objects: month.Files, Bytes: month.Bytes, Unsized: month.UnsizedFiles}
		counts.dated.merge(measure)
		offset := referenceDay - floorDiv(start.UnixMicro(), microsecondsPerDay)
		if offset < 0 || offset > maxDayOffset {
			continue
		}
		if int(offset) >= len(counts.days) {
			counts.days = append(counts.days, make([]Measure, int(offset)+1-len(counts.days))...)
		}
		counts.days[offset].merge(measure)
	}
	return counts.timelineFrom(reference, Filter{}, requested, ResolutionMonth), true
}

// SameOwn reports whether two own totals are the same: their counts, their
// newest time and the objects modified then, and their classes, in any
// order.
func SameOwn(a, b OwnFigures) bool {
	if a.Measure != b.Measure || a.NewestFiles != b.NewestFiles || (a.Newest == nil) != (b.Newest == nil) ||
		a.Newest != nil && !a.Newest.Equal(*b.Newest) || len(a.Classes) != len(b.Classes) {
		return false
	}
	for _, class := range a.Classes {
		if !slices.Contains(b.Classes, class) {
			return false
		}
	}
	return true
}
