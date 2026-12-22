// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/varveio/varve/internal/storage"
)

// pageFlags are --limit and --all of a list.
type pageFlags struct {
	limit string
	all   bool
}

func (p *pageFlags) add(command *cobra.Command) {
	stringFlag(command, &p.limit, "limit", "L", formN, "Print at most N rows, up to 1000 (default 100)")
	command.Flags().BoolVar(&p.all, "all", false, "Print every row")
}

// limitValue is --limit as the operation's limit, or nil when not given.
func (p *pageFlags) limitValue() *int {
	if p.limit == "" {
		return nil
	}
	limit, _ := parseN(p.limit)
	value := int(min(limit, 1<<31-1))

	return &value
}

// pagesLimit is limit for a list that reads one page, and no limit with
// --all: a walk of every page has none over it, as ls has none, and an
// interrupt stops it.
func pagesLimit(all bool, limit time.Duration) time.Duration {
	if all {
		return 0
	}

	return limit
}

// page is the part of every page the command line reads.
type page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
	Total      *int64  `json:"total"`
}

// pages are the answers of one list: its items in the order they were
// answered, the last page, and the body to print with -o json.
type pages[T any] struct {
	items []T
	last  page[T]
	body  []byte
}

// readEachPage calls fetch once, or with --all again with each next_cursor
// until an answer has none (api/v1/spec/cli/output-formats.md#pages-joined, *Pages joined*).
// The joined body has every page's items, a null next_cursor, and every
// other member as the last page answered it. It gives each page's items to
// answered, when it is not nil, as soon as that page is answered. An error
// from answered ends the list with that error. When answered prints the
// rows as they arrive (pageInfo.printed), its body is the last page as
// answered, not the pages joined: nothing prints it. An answer that is
// JSON null ends the list before answered is given it.
func readEachPage[T any](all bool, fetch func(cursor *string) ([]byte, error), answered func(items []T, page pageInfo) error) (pages[T], error) {
	var (
		result   pages[T]
		rawItems []json.RawMessage
		cursor   *string
		printed  bool
	)
	for {
		body, err := fetch(cursor)
		if err != nil {
			return pages[T]{}, err
		}
		// A null answer is refused before answered prints anything of
		// it, so a first page that fails prints nothing on stdout.
		if bytes.Equal(bytes.TrimSpace(body), []byte("null")) {
			return pages[T]{}, errors.New("the server's answer is not a JSON object")
		}

		var typed page[T]
		if err := json.Unmarshal(body, &typed); err != nil {
			return pages[T]{}, fmt.Errorf("the server's answer is not a page: %w", err)
		}
		if answered != nil {
			if err := answered(typed.Items, pageInfo{nextCursor: typed.NextCursor, total: typed.Total, printed: &printed}); err != nil {
				return pages[T]{}, err
			}
		}

		result.items = append(result.items, typed.Items...)
		result.last = typed
		result.body = body
		if !printed {
			var raw struct {
				Items []json.RawMessage `json:"items"`
			}
			if err := json.Unmarshal(body, &raw); err != nil {
				return pages[T]{}, fmt.Errorf("the server's answer is not a page: %w", err)
			}
			rawItems = append(rawItems, raw.Items...)
		}

		if !all || typed.NextCursor == nil {
			break
		}
		cursor = typed.NextCursor
	}

	if !all || printed {
		return result, nil
	}

	joined, err := joinBody(result.body, rawItems)
	if err != nil {
		return pages[T]{}, err
	}
	result.body = joined
	result.last.NextCursor = nil

	return result, nil
}

// joinBody is the last page's body with items replaced and next_cursor
// null.
func joinBody(last []byte, items []json.RawMessage) ([]byte, error) {
	if items == nil {
		items = []json.RawMessage{}
	}
	joined, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}

	return withMembers(last, map[string]json.RawMessage{"items": joined, "next_cursor": json.RawMessage("null")})
}

// withMembers is body, a JSON object as the server answered it, with each
// member of replaced set to its value and every other member kept as it
// was answered, so nothing the client does not model is lost or changed.
// A nil replacement removes the member. Use the raw value "null" for JSON null.
func withMembers(body []byte, replaced map[string]json.RawMessage) ([]byte, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(body, &members); err != nil {
		return nil, fmt.Errorf("the server's answer is not a JSON object: %w", err)
	}
	if members == nil {
		return nil, errors.New("the server's answer is not a JSON object")
	}
	for name, value := range replaced {
		if value == nil {
			delete(members, name)
			continue
		}
		members[name] = value
	}

	return json.Marshal(members)
}

// noteCut writes the note of a list that --limit, or the default limit,
// cut: printed with table, wide and tsv.
func (a *app) noteCut(command *cobra.Command, shown int, last pageInfo) {
	if a.format == formatJSON || last.nextCursor == nil {
		return
	}

	sentence := FormatCount(int64(shown)) + " shown, and there are more; --all for every row"
	if last.total != nil {
		sentence = fmt.Sprintf("%s of %s shown; --all for every row", FormatCount(int64(shown)), FormatCount(*last.total))
	}
	writeMessage(command.ErrOrStderr(), "note", sentence, nil)
}

// pageOptions are listOptions for a list of pages whose last is last: a
// list that was cut counts its rows in the note of the cut, not twice.
func (a *app) pageOptions(last pageInfo) listOptions {
	options := a.listOptions()
	if last.nextCursor != nil {
		options.counts = nil
	}

	return options
}

// pageInfo is what noteCut reads of the last page. A rowStream given a
// page sets printed, when it is not nil, to whether it printed its rows.
type pageInfo struct {
	nextCursor *string
	total      *int64
	printed    *bool
}

func (p pages[T]) info() pageInfo {
	return pageInfo{nextCursor: p.last.NextCursor, total: p.last.Total}
}

// printPages writes a list: its joined body with -o json, otherwise its
// rows and the note of a cut list.
func printPages[T any](a *app, command *cobra.Command, writer io.Writer, columns []column[T], result pages[T]) error {
	if a.format == formatJSON {
		return writeJSON(writer, result.body)
	}

	if err := writeList(writer, a.format, a.pageOptions(result.info()), columns, result.items); err != nil {
		return err
	}
	a.noteCut(command, len(result.items), result.info())

	return nil
}

// rowStream prints a list as its pages are answered
// (api/v1/spec/cli/output-formats.md#rows-as-they-arrive, *Rows as they arrive*). With --all and -o tsv
// it writes each page's rows when that page is answered, and the header row
// with the first page answered, even one with no row: -o tsv prints its
// header row for a list with no row. Otherwise it writes nothing until the
// last page is answered, and print then writes the list whole. With --all
// it shows the rows read so far as progress on standard error when that is
// a terminal, from the first page answered until end. JSON and TSV
// streaming to a terminal suppress the progress line.
type rowStream[R any] struct {
	app       *app
	command   *cobra.Command
	columns   []column[R]
	streaming bool
	headed    bool
	progress  rowsProgress
}

func newRowStream[R any](a *app, command *cobra.Command, all bool, columns []column[R]) *rowStream[R] {
	return newRowStreamWithProgress(a, command, all, columns, true)
}

func newRowStreamWithProgress[R any](a *app, command *cobra.Command, all bool, columns []column[R], showProgress bool) *rowStream[R] {
	stream := &rowStream[R]{
		app:       a,
		command:   command,
		columns:   columns,
		streaming: all && a.format == formatTSV,
	}
	if showProgress && !(stream.streaming && a.screen.outTerminal) {
		stream.progress.writer, stream.progress.color = a.progressWriter()
		stream.progress.now = a.now
		stream.progress.line = &a.screen.listLine
	}
	if showProgress && all {
		stream.progress.start(strings.TrimPrefix(command.CommandPath(), command.Root().Name()+" "), false)
	}

	return stream
}

// page is given the rows of each page as it is answered.
func (s *rowStream[R]) page(rows []R, answered pageInfo) error {
	s.progress.answered(len(rows), answered.total)
	if s.streaming && (len(rows) > 0 || !s.headed) {
		options := s.app.listOptions()
		options.noHeader = options.noHeader || s.headed
		if err := writeTSV(s.command.OutOrStdout(), options, s.columns, rows); err != nil {
			return err
		}
		s.headed = true
	}
	if answered.printed != nil {
		*answered.printed = s.streaming
	}

	return nil
}

// end removes the line of progress. Deferred by the command, it does so
// before the error of a page that failed is written.
func (s *rowStream[R]) end() time.Duration {
	return s.progress.end()
}

// print writes, once the last page is answered, what page has not: the
// list whole with printPages, or nothing when its rows were printed as
// they arrived.
func (s *rowStream[R]) print(result pages[R]) error {
	s.end()
	if s.streaming {
		return nil
	}

	return printPages(s.app, s.command, s.command.OutOrStdout(), s.columns, result)
}

// rowsProgress is the line of progress of a list that takes time: the
// list, the rows answered so far, the time since the first request and
// the rows a second. Like the waiting line it shows nothing for the first
// second, then a frame every second, between pages too, drawn on a
// goroutine of its own from the first page answered, or from the first
// request where the list asks it, until end.
type rowsProgress struct {
	line    *progressLine
	writer  io.Writer
	color   bool
	now     func() time.Time
	started bool
	began   time.Time
	stop    chan struct{}
	done    chan struct{}

	// mu guards what a frame shows, which the pages change as they are
	// answered while the goroutine draws.
	mu     sync.Mutex
	target string
	read   int64
	total  *int64
	live   *storage.LiveProgress
}

// start shows the line under target, the list it reads, its time counted
// from now and drawn from the first page answered, or with fromRequest
// from now. Started again, it renames the list, and with fromRequest
// draws from now.
func (p *rowsProgress) start(target string, fromRequest bool) {
	p.mu.Lock()
	p.target = target
	p.mu.Unlock()
	if p.writer == nil {
		return
	}

	if !p.started {
		p.started = true
		p.began = p.now()
	}
	if fromRequest {
		p.run()
	}
}

// run starts drawing, a second after start at the earliest, unless it has.
func (p *rowsProgress) run() {
	if p.stop != nil {
		return
	}

	p.stop = make(chan struct{})
	p.done = make(chan struct{})
	go p.draw(progressAfter(max(0, firstFrame-p.now().Sub(p.began))))
}

// progressAfter is time.After, which a test replaces with its clock.
var progressAfter = time.After

// draw shows a frame when frame fires and every second after, and removes
// it when end stops it.
func (p *rowsProgress) draw(frame <-chan time.Time) {
	defer close(p.done)
	defer p.line.end(p.writer)
	for {
		select {
		case <-p.stop:
			return
		case now := <-frame:
			p.line.draw(p.writer, p.fields(now), p.color)
			frame = progressAfter(redrawEvery)
		}
	}
}

// answered counts the rows of a page answered, keeps its total, and
// starts drawing once the line is started.
func (p *rowsProgress) answered(rows int, total *int64) {
	p.mu.Lock()
	p.read += int64(rows)
	p.total = total
	p.mu.Unlock()

	if p.started {
		p.run()
	}
}

// end removes the line and returns the time since start, or zero if
// progress was inactive. A page answered after it draws nothing.
func (p *rowsProgress) end() time.Duration {
	if !p.started {
		return 0
	}
	elapsed := p.now().Sub(p.began)
	p.started = false
	if p.stop != nil {
		close(p.stop)
		<-p.done
		p.stop = nil
	}
	return elapsed
}

func (p *rowsProgress) updateLive(update storage.LiveProgress) {
	p.mu.Lock()
	p.live = &update
	p.mu.Unlock()
}

// fields are a frame's fields at now: the phase and the list, the rows
// read and the list's total where the last page gave one, the time since
// the first request, and the rows a second over it once there are any.
func (p *rowsProgress) fields(now time.Time) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.live != nil {
		return liveProgressFields(*p.live, now.Sub(p.began))
	}
	rows := FormatCount(p.read) + " rows"
	if p.read == 1 {
		rows = "1 row"
	}
	if p.total != nil {
		rows = FormatCount(p.read) + " of " + FormatCount(*p.total) + " rows"
	}
	waited := now.Sub(p.began)
	fields := []string{"reading " + p.target, rows, elapsed(waited) + " elapsed"}
	if p.read > 0 && waited > 0 {
		fields = append(fields, FormatCount(int64(float64(p.read)/waited.Seconds()+0.5))+" rows/s")
	}

	return fields
}
