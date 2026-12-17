// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import "time"

// Resolution is the calendar unit of a Timeline's bins. ResolutionAuto, the zero
// value, lets the timeline choose one from the dates it holds.
type Resolution int

// The resolutions, finest first.
const (
	ResolutionAuto Resolution = iota
	ResolutionHour
	ResolutionDay
	ResolutionWeek
	ResolutionMonth
	ResolutionQuarter
	ResolutionYear
)

const (
	microsecondsPerHour = 60 * 60 * 1_000_000

	// hourSlots is how many hours, the run's own included, are counted by the
	// hour. An hourly timeline reaches no further back.
	hourSlots = 120

	// maxDayOffset is the oldest day before the run's day counted by the day.
	// An object older than that is counted only in Older.
	maxDayOffset = 100 * 366

	// autoBins is the most bins an automatic resolution chooses, and
	// minAutoBins the fewest it shows, padded with empty bins before the data.
	autoBins    = 60
	minAutoBins = 12

	// maxBins is the most bins any timeline shows; Older holds the rest.
	maxBins = 120

	// tailDivisor sets the share of the oldest objects, one in tailDivisor,
	// that an automatic timeline leaves to Older instead of stretching its axis
	// back to them, so one stray date does not flatten every bar.
	tailDivisor = 100
)

// Timeline is the objects last modified at or before the run, in contiguous UTC
// calendar bins of one Resolution, oldest first. Older holds the objects dated
// before the first bin. An object with no modification time, or one dated after
// the run, is in neither.
type Timeline struct {
	Resolution Resolution
	Bins       []TimeBin
	Older      Measure
}

// TimeBin is the objects last modified from Start up to, not including, End.
type TimeBin struct {
	Start time.Time
	End   time.Time
	Measure
}

// modifiedCounts counts the objects dated at or before the run by UTC calendar
// day and, for the last hourSlots hours, by UTC hour. Offsets count back from
// the run's own day and hour. Dated also holds objects too old to count by day.
type modifiedCounts struct {
	days  []Measure
	hours [hourSlots]Measure
	dated Measure
}

// ceilMicro returns an instant in Unix microseconds, rounded up, so that a bound
// between two microseconds keeps the half-open range it states for objects,
// whose times are whole microseconds.
func ceilMicro(instant time.Time) int64 {
	micros := instant.UnixMicro()
	if time.UnixMicro(micros).Before(instant) {
		micros++
	}

	return micros
}

// floorDiv divides rounding toward negative infinity, so a date before 1970
// falls in its own day.
func floorDiv(value, divisor int64) int64 {
	quotient := value / divisor
	if value%divisor != 0 && (value < 0) != (divisor < 0) {
		quotient--
	}

	return quotient
}

// add counts one object modified at or before the run, in Unix microseconds,
// whose share is its measure. The scan calls this for every dated object, so
// it stays in integers.
func (counts *modifiedCounts) add(modified, reference int64, share Measure) {
	counts.dated.merge(share)

	hour := floorDiv(reference, microsecondsPerHour) - floorDiv(modified, microsecondsPerHour)
	if hour < hourSlots {
		counts.hours[hour].merge(share)
	}

	day := floorDiv(reference, microsecondsPerDay) - floorDiv(modified, microsecondsPerDay)
	if day > maxDayOffset {
		return
	}
	if int(day) >= len(counts.days) {
		counts.days = append(counts.days, make([]Measure, int(day)+1-len(counts.days))...)
	}
	counts.days[day].merge(share)
}

func (counts *modifiedCounts) merge(other *modifiedCounts) {
	counts.dated.merge(other.dated)
	mergeMeasures(counts.hours[:], other.hours[:])
	if len(other.days) > len(counts.days) {
		counts.days = append(counts.days, make([]Measure, len(other.days)-len(counts.days))...)
	}
	mergeMeasures(counts.days[:len(other.days)], other.days)
}

// timeline bins the counts. Its window ends at the run, or just before the
// filter's end, and starts at the filter's start, else at the oldest object. An
// automatic resolution is the finest that shows the window in at most autoBins
// bins once the oldest one in tailDivisor objects is set aside; those stay in
// the window only if they fit the same bins. The SQL below is a month
// resolution; another changes date_trunc's part, and a week starts on Monday in
// both.
//
// DuckDB timeline:
//
//	SELECT
//	  date_trunc('month', last_modified)::TIMESTAMP AS label,
//	  count(*) AS objects,
//	  sum(size) AS bytes
//	FROM objects
//	WHERE age_days >= 0
//	GROUP BY label;
func (counts *modifiedCounts) timeline(reference time.Time, filter Filter, requested Resolution) Timeline {
	return counts.timelineFrom(reference, filter, requested, ResolutionHour)
}

// timelineFrom is timeline with an automatic resolution no finer than
// finest: counts of whole months alone, placed on the first day of each,
// give the bins of a month or coarser exactly and of nothing finer.
func (counts *modifiedCounts) timelineFrom(reference time.Time, filter Filter, requested, finest Resolution) Timeline {
	reference = reference.UTC()
	result := Timeline{Resolution: requested}
	if requested == ResolutionAuto {
		result.Resolution = max(ResolutionDay, finest)
	}
	if counts.dated.Objects == 0 {
		return result
	}

	var from, before *time.Time
	if filter.Modified != nil {
		from, before = filter.Modified.GTE, filter.Modified.LT
	}
	last := reference
	if before != nil {
		if end := time.UnixMicro(ceilMicro(*before)).UTC(); !end.After(reference) {
			last = end.Add(-time.Microsecond)
		}
	}
	hourFloor := reference.Truncate(time.Hour).Add(-(hourSlots - 1) * time.Hour)
	first, padded := counts.oldest(reference, false), requested == ResolutionAuto
	if from != nil {
		first, padded = time.UnixMicro(ceilMicro(*from)).UTC(), false
	}
	if first.After(last) {
		first = last
	}
	if requested == ResolutionAuto {
		result.Resolution, first = counts.autoWindow(reference, first, last, hourFloor, from == nil, finest)
	}

	// Hours exist only for the last hourSlots; a window that ends before them
	// is shown by the day.
	if result.Resolution == ResolutionHour && last.Before(hourFloor) {
		result.Resolution = ResolutionDay
	}
	floor := binStart(reference, ResolutionDay).AddDate(0, 0, -maxDayOffset)
	if result.Resolution == ResolutionHour {
		floor = hourFloor
	}
	limit := maxBins
	if requested == ResolutionAuto {
		limit = autoBins
	}
	starts := binStarts(first, last, result.Resolution, floor, limit, padded)
	result.Bins = counts.bins(starts, reference, result.Resolution)

	result.Older = counts.dated
	for _, bin := range result.Bins {
		result.Older.remove(bin.Measure)
	}

	return result
}

// oldest returns the start of the oldest hour or day holding an object; with
// trim, the oldest one after the first one in tailDivisor objects. It counts by
// the hour when every object is recent enough to have been.
func (counts *modifiedCounts) oldest(reference time.Time, trim bool) time.Time {
	tail := int64(0)
	if trim {
		tail = counts.dated.Objects / tailDivisor
	}

	var hourly int64
	for _, measure := range counts.hours {
		hourly += measure.Objects
	}
	if hourly == counts.dated.Objects {
		offset := tailOffset(counts.hours[:], 0, tail)
		return reference.Truncate(time.Hour).Add(-time.Duration(offset) * time.Hour)
	}

	var daily int64
	for _, measure := range counts.days {
		daily += measure.Objects
	}
	offset := tailOffset(counts.days, counts.dated.Objects-daily, tail)

	return binStart(reference, ResolutionDay).AddDate(0, 0, -offset)
}

// tailOffset returns the largest offset whose objects, with every older one and
// beyond objects older still, are more than tail.
func tailOffset(measures []Measure, beyond, tail int64) int {
	older := beyond
	for offset := len(measures) - 1; offset >= 0; offset-- {
		older += measures[offset].Objects
		if older > tail {
			return offset
		}
	}

	return 0
}

// autoWindow returns the finest resolution that shows first through last in at
// most autoBins bins, and where its bins start. With trim it measures without
// the oldest one in tailDivisor objects, then takes back every object that still
// fits those bins.
func (counts *modifiedCounts) autoWindow(reference, first, last, hourFloor time.Time, trim bool, finest Resolution) (Resolution, time.Time) {
	if !trim {
		return autoResolution(first, last, hourFloor, finest), first
	}

	resolution := autoResolution(counts.oldest(reference, true), last, hourFloor, finest)
	limit := binStep(binStart(last, resolution), resolution, 1-autoBins)
	if resolution == ResolutionHour && limit.Before(hourFloor) {
		limit = hourFloor
	}
	if !first.Before(limit) {
		return resolution, first
	}

	return resolution, counts.oldestSince(reference, limit, resolution == ResolutionHour)
}

// oldestSince returns the start of the oldest hour, with hourly, or day at or
// after since that holds an object, or since when none does.
func (counts *modifiedCounts) oldestSince(reference, since time.Time, hourly bool) time.Time {
	unit, measures, start := 24*time.Hour, counts.days, binStart(reference, ResolutionDay)
	if hourly {
		unit, measures, start = time.Hour, counts.hours[:], reference.Truncate(time.Hour)
	}

	micros := unit.Microseconds()
	limit := floorDiv(reference.UnixMicro(), micros) - floorDiv(since.UnixMicro(), micros)
	for offset := min(limit, int64(len(measures)-1)); offset >= 0; offset-- {
		if measures[offset].Objects > 0 {
			return start.Add(-time.Duration(offset) * unit)
		}
	}

	return since
}

// autoResolution returns the finest resolution, no finer than finest, that
// shows first through last in at most autoBins bins. Hours qualify only
// within the hourly counts.
func autoResolution(first, last, hourFloor time.Time, finest Resolution) Resolution {
	for resolution := max(ResolutionHour, finest); resolution < ResolutionYear; resolution++ {
		if resolution == ResolutionHour && first.Before(hourFloor) {
			continue
		}
		if binCount(first, last, resolution, autoBins+1) <= autoBins {
			return resolution
		}
	}

	return ResolutionYear
}

// binCount counts the bins from the one holding first to the one holding last,
// stopping at limit.
func binCount(first, last time.Time, resolution Resolution, limit int) int {
	count := 1
	for start := binStart(last, resolution); start.After(first) && count < limit; start = binStep(start, resolution, -1) {
		count++
	}

	return count
}

// binStarts returns the starts of the bins from the one holding first to the
// one holding last, oldest first, at most limit and none starting before floor,
// the oldest counted instant, so every bin is fully counted. With pad it adds
// empty bins before them, to minAutoBins.
func binStarts(first, last time.Time, resolution Resolution, floor time.Time, limit int, pad bool) []time.Time {
	if start := binStart(floor, resolution); start.Before(floor) {
		floor = binStep(start, resolution, 1)
	}
	if first.Before(floor) {
		first = floor
	}

	var starts []time.Time
	start := binStart(last, resolution)
	if start.Before(floor) {
		return nil
	}
	for len(starts) < limit {
		starts = append(starts, start)
		if !start.After(first) {
			break
		}
		start = binStep(start, resolution, -1)
	}
	for pad && len(starts) < minAutoBins {
		start = binStep(starts[len(starts)-1], resolution, -1)
		if start.Before(floor) {
			break
		}
		starts = append(starts, start)
	}

	for left, right := 0, len(starts)-1; left < right; left, right = left+1, right-1 {
		starts[left], starts[right] = starts[right], starts[left]
	}

	return starts
}

// bins sums the hours or days inside each bin. Every bin of a day or coarser
// resolution starts and ends on a UTC day.
func (counts *modifiedCounts) bins(starts []time.Time, reference time.Time, resolution Resolution) []TimeBin {
	referenceHour := floorDiv(reference.UnixMicro(), microsecondsPerHour)
	referenceDay := floorDiv(reference.UnixMicro(), microsecondsPerDay)

	bins := make([]TimeBin, len(starts))
	for index, start := range starts {
		end := binStep(start, resolution, 1)
		bin := TimeBin{Start: start, End: end}
		if resolution == ResolutionHour {
			offset := referenceHour - floorDiv(start.UnixMicro(), microsecondsPerHour)
			if offset >= 0 && offset < hourSlots {
				bin.Measure = counts.hours[offset]
			}
		} else {
			newest := referenceDay - floorDiv(end.UnixMicro(), microsecondsPerDay) + 1
			oldest := referenceDay - floorDiv(start.UnixMicro(), microsecondsPerDay)
			for offset := max(newest, 0); offset <= oldest && offset < int64(len(counts.days)); offset++ {
				bin.merge(counts.days[offset])
			}
		}
		bins[index] = bin
	}

	return bins
}

// binStart returns the start of the UTC bin holding moment. A week starts on
// Monday.
func binStart(moment time.Time, resolution Resolution) time.Time {
	moment = moment.UTC()
	year, month, day := moment.Date()
	switch resolution {
	case ResolutionHour:
		return moment.Truncate(time.Hour)
	case ResolutionDay:
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	case ResolutionWeek:
		monday := (int(moment.Weekday()) + 6) % 7
		return time.Date(year, month, day-monday, 0, 0, 0, 0, time.UTC)
	case ResolutionMonth:
		return time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	case ResolutionQuarter:
		return time.Date(year, month-(month-1)%3, 1, 0, 0, 0, 0, time.UTC)
	}

	return time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
}

// binStep moves a bin start by steps bins.
func binStep(start time.Time, resolution Resolution, steps int) time.Time {
	switch resolution {
	case ResolutionHour:
		return start.Add(time.Duration(steps) * time.Hour)
	case ResolutionDay:
		return start.AddDate(0, 0, steps)
	case ResolutionWeek:
		return start.AddDate(0, 0, 7*steps)
	case ResolutionMonth:
		return start.AddDate(0, steps, 0)
	case ResolutionQuarter:
		return start.AddDate(0, 3*steps, 0)
	}

	return start.AddDate(steps, 0, 0)
}
