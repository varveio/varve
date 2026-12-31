// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/varveio/swath/reader/du/tree"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// The first and the longest pause between two getInventory calls while a
// command waits for a listing (api/v1/spec/cli/waiting-for-a-listing.md).
// The longest is under the waiting line's second, so that each frame
// shows a newer answer and a listing that has ended is seen within half a
// second.
const (
	firstPoll = 100 * time.Millisecond
	lastPoll  = 500 * time.Millisecond
)

// The longest pause between two of those calls while the server gives no answer,
// how long one of them may be without its whole answer, and how long the command
// goes on asking then, from when it sent the first that got none. The pause
// doubles from lastPoll. longestAnswer is over the time in which apiclient asks a
// server again that limits requests.
const (
	longestRetry   = 5 * time.Second
	longestAnswer  = 30 * time.Second
	retryAllowance = time.Minute
)

// errNoAnswer is a request that got no whole answer in its time.
var errNoAnswer = apierr.New(apierr.CodeUnavailable, "the server gives no answer", nil)

// waitInventory asks getInventory again until the inventory has ended and
// returns it as that last answer gave it. When standard error is a
// terminal it shows the listing's progress there meanwhile, whatever
// standard output is and never with -o json, and clears it before it
// returns and before each --verbose line of a request. An interrupt ends
// the wait with the context's error.
func (s *session) waitInventory(ctx context.Context, inventory apiv1.Inventory, slug string) (apiv1.Inventory, error) {
	ended, _, err := s.waitListing(ctx, inventory, slug)
	return ended, err
}

// waitListing is waitInventory, and also returns the body of the last
// getInventory answer as it was answered: nil when the listing had ended
// already and nothing was asked. It asks at its own pace, one request at
// a time, and shows the progress at the line's, from the last answer,
// while a request is on its way too.
func (s *session) waitListing(ctx context.Context, inventory apiv1.Inventory, slug string) (apiv1.Inventory, []byte, error) {
	word := "listing"
	if inventory.Origin == apiv1.InventoryOriginClient || inventory.Origin == apiv1.InventoryOriginImported {
		word = "reading"
	}
	return s.waitWork(ctx, inventory, slug, polledWork{
		word: word,
		of:   func(answer apiv1.Inventory) apiv1.Inventory { return answer },
		look: step{"to see how it ends", s.app.commandLine(programName+" inventory show", inventory.ID, "--wait")},
	})
}

// polledWork is work on an inventory that a command waits for (waitWork).
type polledWork struct {
	// word names it while it runs.
	word string

	// analysis is the ID of the analysis to ask for, nil for a listing.
	analysis *string

	// of is an answer as one of a listing, whose status, start and progress are
	// the work's.
	of func(apiv1.Inventory) apiv1.Inventory

	// look is the step for a command that gives up asking.
	look step
}

// waitWork is waitListing for work on inventory.
//
// A request that got no answer in time, or 502, 503 or 504, is no end of the work: it is
// asked again, until retryAllowance has passed with none.
func (s *session) waitWork(ctx context.Context, inventory apiv1.Inventory, slug string, waited polledWork) (apiv1.Inventory, []byte, error) {
	work := waited.of
	progress := s.listingProgress(slug, s.app.now())
	progress.word = waited.word
	progress.disk = progress.writer != nil && s.onDisk(ctx, inventory.StorageID)
	defer progress.clear()

	var body []byte
	var asking *inventoryPoll
	pause := firstPoll
	var asked, silent time.Time // when the last request was sent, and the first of those without an answer
	poll := time.NewTimer(pause)
	defer poll.Stop()
	frame := time.NewTimer(firstFrame)
	defer frame.Stop()
	for listingActive(work(inventory).Status) {
		select {
		case <-ctx.Done():
			// The request, which ctx ends, writes nothing after the wait.
			if asking != nil {
				<-asking.answered
			}
			return inventory, body, ctx.Err()
		case <-frame.C:
			// A frame follows the --verbose line of a request, whole.
			if asking != nil {
				<-asking.sent
			}
			progress.show(work(inventory), s.app.now())
			frame.Reset(redrawEvery)
		case <-poll.C:
			// The --verbose line of the request begins a line of its own.
			if s.app.verbose() {
				progress.clear()
			}
			asked = time.Now()
			allowed := longestAnswer
			if !silent.IsZero() {
				allowed = min(allowed, retryAllowance-time.Since(silent))
			}
			asking = s.askInventory(ctx, inventory.ID, waited.analysis, allowed)
		case answer := <-asking.answer():
			asking = nil
			if answer.err != nil && ctx.Err() == nil && passingFailure(answer.err) {
				pause = min(2*pause, longestRetry)
				if silent.IsZero() {
					silent, pause = asked, lastPoll
				}
				if time.Since(silent)+pause >= retryAllowance {
					return inventory, body, s.stoppedAsking(answer.err, waited.look)
				}
				poll.Reset(pause)
				continue
			}
			if answer.err != nil {
				return inventory, body, answer.err
			}
			if answer.response.JSON200 == nil {
				return inventory, body, unexpected(answer.response.Status())
			}
			inventory = *answer.response.JSON200
			body, silent = answer.response.Body, time.Time{}
			progress.observe(work(inventory))

			pause = min(2*pause, lastPoll)
			poll.Reset(pause)
		}
	}

	return inventory, body, nil
}

// passingFailure reports whether err, of a read, says only that no answer came
// from the server now: it said nothing in time, the connection failed, or 502, 503
// or 504 came back, from the server or from something in front of it.
func passingFailure(err error) bool {
	if errors.Is(err, errNoAnswer) || apiclient.Unanswered(err) {
		return true
	}
	failure, ok := errors.AsType[*apierr.Error](err)
	if !ok {
		return false
	}
	switch failure.HTTPStatus() {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// stoppedAsking is err, the failure with which a command gave up waiting. With an
// endpoint the work goes on without the command, and look is how to see it.
func (s *session) stoppedAsking(err error, look step) error {
	if s.endpoint == "" {
		return err
	}
	failure, ok := errors.AsType[*apierr.Error](err)
	if !ok {
		failure = apierr.Wrap(apierr.CodeUnavailable, err.Error(), nil, err)
	}
	return newFailure(failure.Code(), failure.Details(), failure.Message()+"; what the command waited for goes on there", look)
}

// inventoryPoll is one getInventory request on its way. sent is closed
// once its --verbose line has been written, before the request goes out,
// or once it has failed before that; answered carries its one answer.
type inventoryPoll struct {
	sent     chan struct{}
	answered chan inventoryAnswer
}

// inventoryAnswer is what a getInventory request came back with.
type inventoryAnswer struct {
	response *apiv1.GetInventoryResponse
	err      error
}

// askInventory starts a getInventory request for the inventory id, which shows
// analysis when it is not nil. One without its whole answer within allowed is
// given up, with errNoAnswer.
func (s *session) askInventory(ctx context.Context, id string, analysis *string, allowed time.Duration) *inventoryPoll {
	poll := &inventoryPoll{sent: make(chan struct{}), answered: make(chan inventoryAnswer, 1)}
	go func() {
		limited, cancel := context.WithTimeoutCause(ctx, allowed, errNoAnswer)
		defer cancel()
		// The request editor runs on this goroutine, before the request
		// goes out.
		closed := false
		sent := func() {
			if !closed {
				closed = true
				close(poll.sent)
			}
		}
		response, err := s.client.GetInventoryWithResponse(limited, id, &apiv1.GetInventoryParams{Analysis: analysis}, func(context.Context, *http.Request) error {
			sent()
			return nil
		})
		sent()
		// A server in this process that the deadline ended may answer nothing.
		if whole := err == nil && response.JSON200 != nil; !whole && errors.Is(context.Cause(limited), errNoAnswer) {
			err = errNoAnswer
		}
		poll.answered <- inventoryAnswer{response, err}
	}()

	return poll
}

// answer is the channel of the request's answer, nil when there is no
// request, so that a select never takes it.
func (p *inventoryPoll) answer() <-chan inventoryAnswer {
	if p == nil {
		return nil
	}

	return p.answered
}

// listingActive reports whether a listing is still on its way. The wait
// stops at any other status, so a status this build does not know ends
// it rather than holding the command for ever.
func listingActive(status apiv1.InventoryStatus) bool {
	switch status {
	case apiv1.InventoryStatusPending, apiv1.InventoryStatusRunning, apiv1.InventoryStatusCanceling:
		return true
	default:
		return false
	}
}

// putInUse reports whether a listing that has ended was put in use: it
// completed and its use_error is null.
func putInUse(inventory apiv1.Inventory) bool {
	return inventory.Status == apiv1.InventoryStatusCompleted && inventory.UseError == nil
}

// listingEnd is the exit of a command that waited for a listing: nil when
// the listing was put in use, errReported (exit 1) for any other end.
func listingEnd(inventory apiv1.Inventory) error {
	if putInUse(inventory) {
		return nil
	}

	return errReported
}

// reportListingEnd writes why a listing that was waited for was not put
// in use, when its answer says, and ends the command with exit 1. slug is
// the storage it lists.
func (s *session) reportListingEnd(ctx context.Context, inventory apiv1.Inventory, slug string) error {
	stderr := s.command.ErrOrStderr()
	switch {
	case inventory.Status == apiv1.InventoryStatusFailed && inventory.Error != nil:
		text := failureText{sentence: "the listing of " + slug + " failed: " + inventory.Error.Message}
		if inventory.Error.Details["reason"] == "region_redirect" {
			text.steps = s.app.connected(s.command, []step{regionRepair(s.app.host, slug, inventory.Error.Details)})
		}
		if inventory.Error.Details["setting"] != nil {
			text.steps = []step{{"to see what it takes", programName + " help environment"}}
		}
		if inventory.Error.Details["reason"] == "unknown" {
			text.steps = listerLog(inventory)
		}
		s.app.writeDiagnostic(stderr, "error", false, "", text, nil, nil)
	case inventory.Status == apiv1.InventoryStatusInterrupted && inventory.InterruptionReason != nil:
		s.app.writeDiagnostic(stderr, "error", false, "", s.interrupted(ctx, inventory, slug), nil, nil)
	case inventory.Status == apiv1.InventoryStatusCompleted && inventory.UseError != nil:
		s.app.writeDiagnostic(stderr, "error", false, "", s.notPutInUse(ctx, inventory, slug), nil, nil)
	}

	return listingEnd(inventory)
}

// interruptedBecause ends the sentence of a listing that was interrupted, by
// its reason.
var interruptedBecause = map[apiv1.InventoryInterruptionReason]string{
	apiv1.InventoryInterruptionReasonUnknown:       "Varve could not tell why",
	apiv1.InventoryInterruptionReasonStopped:       "it was stopped",
	apiv1.InventoryInterruptionReasonFolderInUse:   "another listing held its folder",
	apiv1.InventoryInterruptionReasonNetwork:       "it could not reach the storage over the network",
	apiv1.InventoryInterruptionReasonTimeout:       "it timed out",
	apiv1.InventoryInterruptionReasonDisk:          "the disk ran out of space",
	apiv1.InventoryInterruptionReasonConfiguration: "its configuration did not work",
	apiv1.InventoryInterruptionReasonProcessLost:   "the process that made it ended",
}

// interrupted says why inventory, a listing of the storage slug, was
// interrupted, and what carries it on when it can be resumed. An HDFS listing
// that reached no NameNode names the setting that gives them, and the step that
// reads it again: a resume asks the NameNodes the listing began with.
func (s *session) interrupted(ctx context.Context, inventory apiv1.Inventory, slug string) failureText {
	reason := *inventory.InterruptionReason
	because := cmp.Or(interruptedBecause[reason], string(reason))
	carryOn, again := "to carry it on", ""
	if reason == apiv1.InventoryInterruptionReasonNetwork {
		if listed, err := s.getStorage(ctx, string(inventory.StorageID)); err == nil && listed.Protocol != nil && *listed.Protocol == "hdfs" {
			because = "it could not reach a NameNode that " + swathlist.HDFSNameNodesVariable + " names"
			carryOn = "to carry it on once that NameNode answers"
			again = s.app.commandLine(programName+" inventory create", slug)
		}
	}
	text := failureText{sentence: "the listing of " + slug + " was interrupted: " + because}
	var steps []step
	if inventory.Resumable {
		steps = append(steps, step{carryOn, s.app.commandLine(programName+" inventory resume", inventory.ID)})
	}
	if again != "" {
		steps = append(steps, step{"to list it again after changing the setting", again})
	}
	text.steps = s.app.connected(s.command, steps)
	if reason == apiv1.InventoryInterruptionReasonUnknown {
		text.steps = append(listerLog(inventory), text.steps...)
	}
	return text
}

// listerLog is the step to the log of the lister's last attempt at inventory,
// which can say what Varve has no reason for: none unless the log is on this
// machine and holds anything.
func listerLog(inventory apiv1.Inventory) []step {
	if inventory.Location == nil || inventory.Attempt == nil {
		return nil
	}
	path := swathlist.InventoryFilesAt(*inventory.Location).LogPath(int64(*inventory.Attempt))
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}
	return []step{{"the lister's log", path}}
}

// notPutInUse says why inventory, of the storage slug, was not put in use, and
// what puts it in use when something does.
func (s *session) notPutInUse(ctx context.Context, inventory apiv1.Inventory, slug string) failureText {
	text := failureText{sentence: inventory.ID + " was not put in use: " + inventory.UseError.Message}
	if inventory.UseError.Code != apiv1.ErrorCodeINVENTORYNOTUSABLE {
		return text
	}
	switch inventory.UseError.Details["reason"] {
	case storage.UseRefusedNotOneFilesystem:
		text.steps = oneFilesystemStep(s.app.host, slug)
	case storage.UseRefusedEmptyListing:
		if named, err := s.getStorage(ctx, string(inventory.StorageID)); err == nil && named.Filesystem != nil {
			text.steps = append(text.steps, mountStep(named.Filesystem.Path))
		}
		text.steps = append(text.steps, s.app.connected(s.command, []step{{"if its files are gone", s.app.commandLine(programName+" inventory use", inventory.ID)}})...)
	case storage.UseRefusedNotFinished:
		text.steps = s.app.connected(s.command, []step{{"to put it in use", s.app.commandLine(programName+" inventory use", inventory.ID)}})
	case storage.UseRefusedUnreadable:
		if details := failureDetails(inventory.UseError.Details); details.text("cause") == storage.ReasonClientReader {
			text.steps = s.app.connected(s.command, s.clientListingSteps(ctx, details, slug))
		}
	}
	return text
}

// inventoryLine formats the inventory's ID and status, followed by
// " (N files, SIZE)" when completed and ", in use" when in use.
// When the file count is a lower bound, it has an "at least" prefix.
// With disk, of a storage that shows space on disk (session.onDisk), SIZE is
// that space, "4.0 KiB on disk". A null size is "—".
func inventoryLine(inventory apiv1.Inventory, disk bool) string {
	line := inventory.ID + " " + string(inventory.Status)
	if result := inventory.Result; inventory.Status == apiv1.InventoryStatusCompleted && result != nil {
		figure := sizeOrUnknown(result.SizeBytes)
		if disk {
			figure = onDiskText(result.AllocatedBytes)
		}
		line += " (" + lowerBound(fileCount(result.FileCount), inventoryResultIsLowerBound(result)) + ", " + figure + ")"
	}
	if inventory.InUse {
		line += ", in use"
	}

	return printable(line)
}

// listedDeletions is the most inventories deletedLine names.
const listedDeletions = 10

// deletedLine says which inventories were deleted when inventory completed or
// was recorded, "" for none and when the answer does not say.
func deletedLine(inventory apiv1.Inventory) string {
	if inventory.DeletedInventoryIDs == nil || len(*inventory.DeletedInventoryIDs) == 0 {
		return ""
	}
	deleted := *inventory.DeletedInventoryIDs
	noun := "older inventory"
	if len(deleted) > 1 {
		noun = "older inventories"
	}
	line := "Deleted " + FormatCount(int64(len(deleted))) + " " + noun + ", by the retention setting: " +
		strings.Join(deleted[:min(len(deleted), listedDeletions)], ", ")
	if more := len(deleted) - listedDeletions; more > 0 {
		line += " and " + FormatCount(int64(more)) + " more"
	}
	return printable(line)
}

// writeDeletedLine writes deletedLine of inventory after prefix, and nothing
// when it is "".
func writeDeletedLine(writer io.Writer, prefix string, inventory apiv1.Inventory) error {
	line := deletedLine(inventory)
	if line == "" {
		return nil
	}
	_, err := fmt.Fprintln(writer, prefix+line)
	return err
}

// The waiting line keeps swath list's pace: its first frame a second
// after the wait begins, so that a listing that ends sooner shows none,
// then a frame every second drawn over the last.
const (
	firstFrame  = time.Second
	redrawEvery = time.Second
)

// The parts of a frame, as swath list draws them: an indent, and its
// fields apart, each dimmed but the second, the entries, which is
// accented. ESC [2K erases the whole line under a redrawn frame.
const (
	frameIndent    = "  "
	frameSeparator = " · "
	eraseLine      = "\x1b[2K"
	dimColor       = "\x1b[2m"
	accentColor    = "\x1b[36m"
	resetColor     = "\x1b[0m"
)

// listingProgress is the waiting line: how far a listing has got, on a
// terminal's standard error. Its writer is nil when standard error is not
// a terminal, and with -o json, and then it shows nothing.
type listingProgress struct {
	writer io.Writer
	slug   string
	word   string // what is done while it runs, "" for listing
	disk   bool   // of a storage that shows space on disk (session.onDisk)
	color  bool
	// began is when the wait began, from which the time shown.
	began time.Time
	shown bool

	// The attempt, the entries and the time of the listing's last new
	// progress report, and the rate between the last two, which a frame
	// repeats until the next report: frames are drawn more often than the
	// listing reports. rated is false until an attempt has two reports
	// whose times follow each other; reported is whether the last answer
	// carried progress at all.
	attempt     int
	started     time.Time
	lastEntries int64
	lastReport  time.Time
	rate        float64
	rated       bool
	reported    bool
}

// observe takes inventory, an answer of the listing, into the rate. A
// wait gives it every answer, so that a report no frame drew still counts;
// the same report again changes nothing. Another attempt, fewer entries,
// or a report whose time does not follow the last one's begins the rate
// again from that report.
func (p *listingProgress) observe(inventory apiv1.Inventory) {
	attempt, started := 0, time.Time{}
	if inventory.Attempt != nil {
		attempt = *inventory.Attempt
	}
	if inventory.AttemptStartedAt != nil {
		started = inventory.AttemptStartedAt.Time
	}
	if attempt != p.attempt || !started.Equal(p.started) {
		p.attempt, p.started = attempt, started
		p.lastEntries, p.lastReport, p.rated = 0, time.Time{}, false
	}

	progress := inventory.Progress
	p.reported = progress != nil
	if progress == nil {
		return
	}

	entries, report := progress.EntryCount, progress.UpdatedAt.Time
	switch {
	case entries == p.lastEntries && report.Equal(p.lastReport):
		return
	case p.lastReport.IsZero() || entries < p.lastEntries || !report.After(p.lastReport):
		p.rated = false
	default:
		p.rate, p.rated = float64(entries-p.lastEntries)/report.Sub(p.lastReport).Seconds(), true
	}
	p.lastEntries, p.lastReport = entries, report
}

// listingProgress is the waiting line of a wait for the listing of the
// storage slug that begins at began.
func (s *session) listingProgress(slug string, began time.Time) listingProgress {
	writer, color := s.app.progressWriter()
	return listingProgress{writer: writer, slug: slug, color: color, began: began}
}

// show draws a frame of inventory, the last answer, at now.
func (p *listingProgress) show(inventory apiv1.Inventory, now time.Time) {
	if p.writer == nil {
		return
	}
	drawFrame(p.writer, p.fields(inventory, now), p.color)
	p.shown = true
}

// clear removes the frame, so what follows it on standard error begins a
// clean line.
func (p *listingProgress) clear() {
	if p.shown {
		eraseFrame(p.writer)
		p.shown = false
	}
}

// progressWriter is where a command a runs shows a line of progress, the
// waiting line or the line of a list that takes time, and whether in
// color: nil when standard error is not a terminal, and with -o json.
func (a *app) progressWriter() (io.Writer, bool) {
	if a.format == formatJSON || a.screen.progress == nil {
		return nil, false
	}

	return a.screen.progress, !a.flags.noColor && a.env("NO_COLOR") == "" && a.env("TERM") != "dumb"
}

// drawFrame draws fields as one frame over the last on writer, a
// terminal, cut at its width.
func drawFrame(writer io.Writer, fields []string, color bool) {
	width, _ := terminalWidth(writer)
	_, _ = io.WriteString(writer, "\r"+eraseLine+frameLine(fields, width, color))
}

// eraseFrame removes the frame drawn last on writer.
func eraseFrame(writer io.Writer) {
	_, _ = io.WriteString(writer, "\r"+eraseLine)
}

// fields are a frame's fields at now, most important first, as swath
// list's: the phase and the storage, the entries listed, their figure
// (frameFigure), the time waited, and the rate between the listing's last
// two progress reports (observe) with the listing's average. The rate is
// measured over the reports' own times, never the frames': a frame drawn
// between two reports repeats the last rate, where the entries of a whole
// report counted over one frame would show a rate too high, and the
// frames before the next report a rate of 0. Without two such reports of
// this attempt, and when the answer has no progress, the rate is the
// average. Like swath's, no percentage and no time left: a listing has no
// denominator.
func (p *listingProgress) fields(inventory apiv1.Inventory, now time.Time) []string {
	p.observe(inventory)

	var entries int64
	figure := frameFigure(p.disk, inventory.Progress)
	average := 0.0
	if progress := inventory.Progress; progress != nil {
		entries = progress.EntryCount
		started := inventory.AttemptStartedAt
		if started == nil && inventory.Origin != apiv1.InventoryOriginServer {
			started = &inventory.CreatedAt // The server reads a committed listing from then.
		}
		if started != nil {
			if listed := progress.UpdatedAt.Sub(started.Time); listed > 0 {
				average = float64(entries) / listed.Seconds()
			}
		}
	}
	rate := average
	if p.rated && p.reported {
		rate = p.rate
	}

	noun := "entries"
	if entries == 1 {
		noun = "entry"
	}
	fields := []string{listingPhase(inventory.Status, p.word) + " " + printable(p.slug), tree.Grouped(entries) + " " + noun}
	if figure != "" {
		fields = append(fields, figure)
	}

	return append(fields,
		elapsed(now.Sub(p.began))+" elapsed",
		fmt.Sprintf("%s entries/s (avg %s)", tree.Grouped(int64(max(rate, 0)+0.5)), tree.Grouped(int64(average+0.5))),
	)
}

// frameFigure is a frame's figure of a listing at progress, nil before its
// first: its size once it is more than nothing, and with disk, of a storage
// that shows space on disk (session.onDisk), that space, "0 B on disk" when it
// is known to be nothing and "— on disk" while it is unknown.
func frameFigure(disk bool, progress *apiv1.InventoryProgress) string {
	if !disk {
		if progress != nil && progress.SizeBytes > 0 {
			return tree.Size(progress.SizeBytes)
		}
		return ""
	}

	if progress == nil || progress.AllocatedBytes == nil {
		return unknownCell + " on disk"
	}
	return tree.Size(*progress.AllocatedBytes) + " on disk"
}

// listingPhase is the first word of a frame: starting before the listing
// runs, as swath's before its first request, and then word, "" for listing.
func listingPhase(status apiv1.InventoryStatus, word string) string {
	switch status {
	case apiv1.InventoryStatusPending:
		return "starting"
	case apiv1.InventoryStatusRunning:
		return cmp.Or(word, "listing")
	default:
		return printable(string(status))
	}
}

// elapsed is a time as swath list shows it: 12.3s, 4m05s, 2h03m.
func elapsed(d time.Duration) string {
	seconds := int64(d / time.Second)
	switch {
	case seconds < 60:
		return fmt.Sprintf("%.1fs", float64(d.Milliseconds())/1000)
	case seconds < 3600:
		return fmt.Sprintf("%dm%02ds", seconds/60, seconds%60)
	default:
		return fmt.Sprintf("%dh%02dm", seconds/3600, seconds%3600/60)
	}
}

// frameLine is fields as one frame, as swath list joins them: the whole
// trailing fields that would pass width (0: no bound) are left out, since
// a line that wraps strands its end under the next frame, and a first
// field wider than width is cut.
func frameLine(fields []string, width int, color bool) string {
	var line strings.Builder
	line.WriteString(frameIndent)
	cells := tree.Cells(frameIndent)
	for i, field := range fields {
		separator := frameSeparator
		if i == 0 {
			separator = ""
		}
		n := tree.Cells(separator + field)
		if width > 0 && cells+n > width {
			break
		}
		cells += n

		style := dimColor
		if i == 1 {
			style = accentColor
		}
		line.WriteString(colored(color, dimColor, separator) + colored(color, style, field))
	}

	if cells == tree.Cells(frameIndent) && len(fields) > 0 {
		return colored(color, dimColor, tree.Clip(frameIndent+fields[0], width))
	}
	return line.String()
}

// colored is text in style, when color is on and there is text.
func colored(color bool, style, text string) string {
	if !color || text == "" {
		return text
	}

	return style + text + resetColor
}
