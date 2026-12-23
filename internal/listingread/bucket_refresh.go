// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// errBucketBudgetReached stops a live Bucket walk once it has taken the
// refresh's MaxEntries.
var errBucketBudgetReached = errors.New("bucket refresh: entry budget reached")

// errBucketUnsized fails a refresh that meets an object without a size.
var errBucketUnsized = errors.New("bucket refresh: an object has no size")

// bucketObserver observes registered Bucket paths from the Bucket as it is
// now, through one live lister: an exact key by one Lookup, and a prefix,
// with every registered path under it, by one Walk whose objects package
// du sums per prefix path, beside which one Page ends the walk when the
// provider cannot be reached (probe). It keeps no key once the walk has
// passed it.
// provider is the Bucket's, which says how a refusal of the lister is
// answered (failure).
type bucketObserver struct {
	lister   swathsource.Lister
	version  string
	provider storage.BucketProvider

	// walkRefused is a Bucket at a Cloudflare R2 endpoint
	// (swathsource.WalkRefused), which takes no capture (bucketRanges.arm):
	// its live walk is a plain read, not written into an inventory.
	walkRefused bool

	// capture is the capture the next ObserveMany's walk feeds
	// (bucketRanges.arm), or nil.
	capture *bucketCapture
}

// ObserveMany returns one result per captured path, in order. The entry
// limit counts the keys below the addressed prefix, not the object at
// exactly it. A walk that stops on a limit leaves every path a lower bound:
// truncated, with what the walk took, and not meaningful while nothing at
// the path was taken.
// It lists keys and enters no folder, so it counts none over budget.
func (observer *bucketObserver) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	if ctx == nil || observer == nil || observer.lister == nil || observer.version == "" {
		return nil, errors.New("bucket refresh: invalid observer")
	}
	if limits.MaxEntries < 0 || limits.MaxDuration < 0 {
		return nil, errors.New("bucket refresh: limits must not be negative")
	}
	if err := validateBucketTargets(target.Path, paths); err != nil {
		return nil, err
	}
	capture := observer.capture
	observer.capture = nil

	if target.Path != "" && !strings.HasSuffix(target.Path, "/") {
		return observer.lookup(ctx, target.Path, limits.MaxDuration)
	}
	results, err := observer.walk(ctx, paths, limits, capture)
	if errors.Is(err, errWalkAgain) {
		results, err = observer.walk(ctx, paths, limits, nil)
	}
	return results, err
}

// Close closes the lister.
func (observer *bucketObserver) Close() error {
	return observer.lister.Close()
}

func (observer *bucketObserver) lookup(ctx context.Context, key string, maxDuration time.Duration) ([]observation.TargetResult, error) {
	lookupCtx, cancel := bucketBudgetContext(ctx, maxDuration)
	defer cancel()

	started := time.Now().UTC()
	answer, err := observer.lister.Lookup(lookupCtx, []byte(key))
	through := time.Now().UTC()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil && lookupCtx.Err() != nil {
		return nil, noMeaningfulBucketBudget()
	}
	if err != nil {
		return nil, observer.failure("lookup", err)
	}

	target := newBucketTarget(key)
	kind := observation.KindAbsent
	switch {
	case answer.State == listing.LookupAbsent, observer.azureDirectory(answer, key):
	case answer.State == listing.LookupPresent:
		if answer.Entry == nil || string(answer.Entry.Key) != key {
			return nil, observer.failure("lookup", errors.New("present without the key's entry"))
		}
		if !bucketSized(*answer.Entry) {
			return nil, observer.failure("lookup", errBucketUnsized)
		}
		target.exact = bucketExact(*answer.Entry)
		kind = observation.KindObject
	default:
		return nil, observer.failure("lookup", errors.Join(errors.New("key state unknown"), answer.Reason))
	}

	result := target.result(kind, nil, observation.CoverageFull, started, through, observer.version)
	return []observation.TargetResult{{Path: key, Meaningful: true, Result: result}}, nil
}

// azureDirectory reports whether answer is swath's lookup of key in an
// Azure container whose namespace is hierarchical, where key names a
// directory: present as the prefix key plus "/". No object is at key, so
// the exact key is absent; the directory is the prefix path's to observe.
func (observer *bucketObserver) azureDirectory(answer listing.LookupResult, key string) bool {
	return observer.provider == storage.BucketProviderAzure &&
		answer.State == listing.LookupPresent &&
		answer.Entry != nil &&
		answer.Entry.Kind == listing.KindPrefix &&
		string(answer.Entry.Key) == key+"/"
}

// walk is one walk of the addressed prefix, paths[0], which capture, when
// it is not nil, hands to swath to write into a version of the inventory
// in use. A walk swath may have stopped short is errWalkAgain, before
// anything is answered.
func (observer *bucketObserver) walk(ctx context.Context, paths []string, limits observation.Limits, capture *bucketCapture) ([]observation.TargetResult, error) {
	walkCtx, cancel := bucketBudgetContext(ctx, limits.MaxDuration)
	defer cancel()

	accumulator, err := newBucketAccumulator(paths)
	if err != nil {
		return nil, err
	}
	budget := bucketEntryBudget{addressed: paths[0], max: limits.MaxEntries}
	emit := func(batch listing.WalkBatch) error {
		entries, limited := budget.take(batch.Entries)
		if err := accumulator.add(entries); err != nil {
			return err
		}
		if limited {
			return errBucketBudgetReached
		}

		for _, unread := range batch.Unread {
			accumulator.unread(unread)
		}
		return nil
	}

	listCtx, endList := context.WithCancelCause(walkCtx)
	defer endList(nil)

	started := time.Now().UTC()
	required := capture != nil && capture.prepare.required
	// A plain walk requeues pages whose retries are spent. The probe
	// stops it when it cannot connect; the required capture uses Swath's
	// bounded listing and needs no separate provider request.
	unreachable := func() error { return nil }
	if !required {
		unreachable = observer.probe(listCtx, paths[0], endList)
	}
	request := listing.WalkRequest{Prefix: []byte(paths[0]), RequeueExhausted: !required}
	if capture != nil {
		_, err = capture.walk(listCtx, observer.lister, request, emit)
	} else {
		_, err = observer.lister.Walk(listCtx, request, emit)
	}
	through := time.Now().UTC()
	probeErr := unreachable()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if errors.Is(err, errWalkAgain) && probeErr == nil {
		if required {
			return accumulator.results(true, started, through, observer.version)
		}
		return nil, err
	}
	if errors.Is(err, storage.ErrPathRecordNotFound) {
		return nil, err
	}
	if err != nil && probeErr != nil {
		return nil, observer.failure("list", probeErr)
	}
	// Only the budget's own error, or the context error its deadline
	// caused, stops the walk; any other failure fails the refresh.
	stopped := err != nil && (errors.Is(err, errBucketBudgetReached) || (walkCtx.Err() != nil && bucketContextEnded(err)))
	if err != nil && !stopped {
		return nil, observer.failure("list", err)
	}

	return accumulator.results(stopped, started, through, observer.version)
}

// probe asks one page of prefix beside the walk. When the page fails to
// connect to the provider at all (connectionFailed) it ends the walk with
// that failure: swath's walk asks again, for as long as it lives, a page
// whose retries a transient failure exhausted, so without the probe a
// provider that cannot be reached would never end a refresh that sets no
// deadline. Any other answer of the page, a provider's HTTP answer such
// as 503 among them, is the walk's to give, and the probe never holds the
// walk back. The returned unreachable stops the probe and returns the
// failure with which it ended the walk, or nil.
func (observer *bucketObserver) probe(ctx context.Context, prefix string, endWalk context.CancelCauseFunc) (unreachable func() error) {
	probeCtx, stop := context.WithCancel(ctx)
	failed := make(chan error, 1)
	go func() {
		_, err := observer.lister.Page(probeCtx, listing.PageRequest{Prefix: []byte(prefix), Limit: 1})
		if probeCtx.Err() != nil || !connectionFailed(err) {
			failed <- nil
			return
		}
		endWalk(err)
		failed <- err
	}()

	return func() error {
		stop()
		return <-failed
	}
}

// connectionFailed reports whether err is an unavailable store whose
// client could not open a connection to it: a dial that was refused,
// timed out or found no address.
func connectionFailed(err error) bool {
	var operation *net.OpError
	return errors.Is(err, listing.ErrUnavailable) && errors.As(err, &operation) && operation.Op == "dial"
}

// bucketEntryBudget is a walk's entry limit: max keys below the addressed
// prefix, none when max is zero. The object at exactly the addressed
// prefix is taken and not counted.
type bucketEntryBudget struct {
	addressed string
	max       int64
	charged   int64
}

// take returns the entries of a batch the limit admits, and whether it
// stopped the walk at the one after them, which is not taken.
func (budget *bucketEntryBudget) take(entries []listing.Entry) ([]listing.Entry, bool) {
	for index, entry := range entries {
		if string(entry.Key) == budget.addressed {
			continue
		}
		if budget.max > 0 && budget.charged == budget.max {
			return entries[:index], true
		}
		budget.charged++
	}

	return entries, false
}

// validateBucketTargets checks that paths start with the addressed path,
// that an exact key addresses only itself, and that every other path is a
// distinct path under the addressed prefix.
func validateBucketTargets(addressed string, paths []string) error {
	if len(paths) == 0 || paths[0] != addressed {
		return errors.New("bucket refresh: captured targets must begin with the addressed prefix")
	}
	if addressed != "" && !strings.HasSuffix(addressed, "/") {
		if len(paths) != 1 {
			return errors.New("bucket refresh: exact targets cannot contain captured descendants")
		}
		return nil
	}

	seen := make(map[string]struct{}, len(paths))
	seen[addressed] = struct{}{}
	for _, path := range paths[1:] {
		if !strings.HasPrefix(path, addressed) || path == addressed {
			return errors.New("bucket refresh: captured target is outside the addressed prefix")
		}
		if _, exists := seen[path]; exists {
			return errors.New("bucket refresh: captured target paths must be unique")
		}
		seen[path] = struct{}{}
	}

	return nil
}

// bucketBudgetContext ends after maxDuration, when one is set.
func bucketBudgetContext(ctx context.Context, maxDuration time.Duration) (context.Context, context.CancelFunc) {
	if maxDuration <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, maxDuration)
}

func noMeaningfulBucketBudget() error {
	return apierr.New(apierr.CodeNoMeaningfulResult, "observation budget expired before target kind was established", nil)
}

// failure is bucketProviderFailure of the observer's operation. For an
// Azure container a walk swath's lister refuses for the storage account's
// namespace (azureNotListable) is also storage.ErrNotListable: never an
// empty or partial answer.
func (observer *bucketObserver) failure(operation string, cause error) error {
	if observer.provider == storage.BucketProviderAzure && azureNotListable(cause) {
		cause = errors.Join(storage.ErrNotListable, cause)
	}
	return bucketProviderFailure(observer.provider, operation, cause)
}

// azureNotFlat matches pinned swath's refusal, under AzureRefuseHNS, of an
// Azure container whose storage account's namespace is hierarchical or
// cannot be established flat: its whole admission diagnostic, which is an
// inventory report's message and, after listing.ErrUnsupported's words, a
// live walk's error. swath classes it unsupported, as it does an ordinary
// provider 4xx, and says which only in its message; a provider's error,
// which swath prefixes with the request it refused, does not match whatever
// its message says. The provider's message swath embeds may span lines.
var azureNotFlat = regexp.MustCompile(`(?s)^(` + regexp.QuoteMeta(listing.ErrUnsupported.Error()+": ") +
	`)?Azure Blob: account [a-z0-9]+(` +
	` has a hierarchical namespace \([^()]+\); only flat accounts are listed|` +
	`: cannot establish that its namespace is flat \(.*\); only flat accounts are listed \(--azure-assume-flat asserts it\))$`)

// AzureNotFlat reports whether message is pinned swath's refusal of an
// Azure container whose namespace is hierarchical, or cannot be
// established flat (azureNotFlat): an inventory report's message, or a
// live walk's error.
func AzureNotFlat(message string) bool {
	return azureNotFlat.MatchString(message)
}

// azureNotListableWords are the words of pinned swath's refusals of a
// level for its order (a page).
var azureNotListableWords = []string{
	"which is not in byte order",
	"in an order that is not byte order",
	"holds a hierarchical namespace's directories",
	"the account's namespace cannot be read",
}

// azureNotListable reports whether err is swath's refusal of an Azure
// container's namespace (azureNotFlat) or level order
// (azureNotListableWords).
func azureNotListable(err error) bool {
	if !errors.Is(err, listing.ErrUnsupported) {
		return false
	}
	message := err.Error()
	if azureNotFlat.MatchString(message) {
		return true
	}
	for _, words := range azureNotListableWords {
		if strings.Contains(message, words) {
			return true
		}
	}
	return false
}

// unloadableCredentials is err of a live lister that did not open. Varve
// gives swath no endpoint for an Azure container, so what its constructor
// refuses as unsupported is the environment's credentials, such as a SAS
// that names a parameter swath sets itself: credentials that cannot be
// loaded, which the contract answers as a refusal, access_denied.
func unloadableCredentials(provider storage.BucketProvider, err error) error {
	if provider == storage.BucketProviderAzure && errors.Is(err, listing.ErrUnsupported) {
		return &storage.BucketUnreachableError{Reason: "access_denied", Err: err}
	}
	return err
}

// bucketProviderFailure is UNAVAILABLE with the operation and without the
// provider's message, which stays on the wrapped cause only. A failure the
// lister classes as a refusal, redirect, missing or unreachable Bucket
// wraps a storage.BucketUnreachableError, which a live read answers
// as STORAGE_UNREACHABLE.
func bucketProviderFailure(provider storage.BucketProvider, operation string, cause error) error {
	if failure := bucketUnreachable(provider, false, cause); failure != nil {
		cause = failure
	}
	return apierr.Wrap(apierr.CodeUnavailable, "bucket provider request failed", map[string]any{"operation": operation}, cause)
}

// bucketUnreachable maps a provider failure to the reason for a live read.
func bucketUnreachable(provider storage.BucketProvider, transient bool, err error) *storage.BucketUnreachableError {
	failure := &storage.BucketUnreachableError{Err: err}
	// A transient S3 read also needs to report failed region discovery
	// when a 301 has no region header. Recorded reads keep Swath's classification.
	var response interface {
		error
		Library() string
	}
	if transient && provider == storage.BucketProviderS3 && errors.As(err, &response) &&
		(response.Library() == "S3 301" || strings.HasPrefix(response.Library(), "S3 301 ")) {
		failure.Reason = "region_redirect"
		failure.Region = RedirectRegion(response.Error())
		return failure
	}
	switch {
	case errors.Is(err, listing.ErrAuth):
		failure.Reason = "access_denied"
	case errors.Is(err, listing.ErrNotFound):
		failure.Reason = "not_found"
	case errors.Is(err, listing.ErrUnavailable):
		failure.Reason = "network"
	case provider == storage.BucketProviderS3 && errors.Is(err, listing.ErrInvalidRequest):
		// Swath also uses ErrInvalidRequest for invalid caller input.
		// Only a provider response in this class denotes a redirect.
		if !errors.As(err, &response) {
			return nil
		}
		failure.Reason = "region_redirect"
		failure.Region = RedirectRegion(response.Error())
	default:
		return nil
	}
	return failure
}

// bucketAccumulator keeps, per captured path, the object at exactly it and
// what the walk could not read, and sums the prefix paths ("" and those
// ending in "/") through a du tally. It keeps nothing of a key once it has
// been added.
type bucketAccumulator struct {
	targets []bucketTarget
	indexes map[string]int
	tally   *du.Tally
}

func newBucketAccumulator(paths []string) (*bucketAccumulator, error) {
	targets := make([]bucketTarget, len(paths))
	indexes := make(map[string]int, len(paths))
	var prefixes []string
	for index, path := range paths {
		targets[index] = newBucketTarget(path)
		indexes[path] = index
		if targets[index].directory {
			prefixes = append(prefixes, path)
		}
	}

	tally, err := du.New(du.Options{Prefixes: prefixes})
	if err != nil {
		return nil, fmt.Errorf("bucket refresh: %w", err)
	}
	return &bucketAccumulator{targets: targets, indexes: indexes, tally: tally}, nil
}

// add sums every entry into each prefix path its key begins with and,
// once the tally has taken the batch, keeps the object at exactly each
// captured path among them. An object without a size fails the refresh,
// and a batch the tally refuses leaves nothing behind.
func (accumulator *bucketAccumulator) add(entries []listing.Entry) error {
	for _, entry := range entries {
		if !bucketSized(entry) {
			return errBucketUnsized
		}
	}
	if err := accumulator.tally.Add(entries); err != nil {
		return err
	}

	for _, entry := range entries {
		if index, ok := accumulator.indexes[string(entry.Key)]; ok {
			accumulator.targets[index].exact = bucketExact(entry)
		}
	}
	return nil
}

// unread marks truncated every captured path that holds the place the walk
// could not read, or lies under it, and counts it by its reason's class.
func (accumulator *bucketAccumulator) unread(place listing.Unread) {
	key := string(place.Key)
	for index := range accumulator.targets {
		target := &accumulator.targets[index]
		holds := target.directory && strings.HasPrefix(key, target.path)
		if !holds && !strings.HasPrefix(target.path, key) {
			continue
		}

		target.truncated = true
		switch {
		case errors.Is(place.Reason, listing.ErrAuth):
			target.exclusions.PermissionDenied++
		case errors.Is(place.Reason, listing.ErrOtherDevice):
			target.exclusions.NestedMount++
		default:
			target.exclusions.IOError++
		}
	}
}

// results maps each captured path to its result. A path is meaningful when
// the walk finished and read it, or when the walk took anything at it; the
// root is always a prefix.
func (accumulator *bucketAccumulator) results(stopped bool, started, through time.Time, version string) ([]observation.TargetResult, error) {
	tallied := make(map[string]du.Totals)
	for _, totals := range accumulator.tally.Result() {
		tallied[totals.Prefix] = totals
	}

	results := make([]observation.TargetResult, len(accumulator.targets))
	for index, target := range accumulator.targets {
		coverage := observation.CoverageFull
		if stopped || target.truncated {
			coverage = observation.CoverageTruncated
		}

		totals := tallied[target.path]
		result := observation.TargetResult{Path: target.path}
		if coverage == observation.CoverageFull || target.seen(totals) {
			result.Meaningful = true
			result.Result = target.result(target.kind(totals), bucketStats(totals), coverage, started, through, version)
		}
		results[index] = result
	}
	if !results[0].Meaningful {
		return nil, noMeaningfulBucketBudget()
	}

	return results, nil
}

// bucketTarget is what a refresh has found at one captured path beside its
// sums: the object at exactly it, and the places under it the walk could
// not read.
type bucketTarget struct {
	path       string
	directory  bool
	truncated  bool
	exclusions observation.Exclusions
	exact      *observation.Exact
}

func newBucketTarget(path string) bucketTarget {
	return bucketTarget{path: path, directory: path == "" || strings.HasSuffix(path, "/")}
}

// bucketSized reports whether an object has a size.
func bucketSized(entry listing.Entry) bool {
	return entry.Size != nil && *entry.Size >= 0
}

// bucketExact is a sized object's size and modification time.
func bucketExact(entry listing.Entry) *observation.Exact {
	exact := &observation.Exact{Bytes: *entry.Size}
	if entry.LastModified != nil {
		modifiedAt := entry.LastModified.UTC()
		exact.ModifiedAt = &modifiedAt
	}
	return exact
}

// bucketContextEnded reports whether err is a context's own error.
func bucketContextEnded(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// seen reports whether the walk took anything at the path: an object at
// or, for a prefix path, under it.
func (target bucketTarget) seen(totals du.Totals) bool {
	return target.exact != nil || totals.Files > 0
}

// kind is what the walk showed at the path: the root is a prefix, and any
// other path holding nothing is absent. A prefix path groups objects when
// it holds one besides the object at exactly it.
func (target bucketTarget) kind(totals du.Totals) observation.Kind {
	exact := int64(0)
	if target.exact != nil {
		exact = 1
	}
	grouped := target.path == "" || (target.directory && totals.Files > exact)

	switch {
	case !target.seen(totals) && target.path != "":
		return observation.KindAbsent
	case target.exact != nil && grouped:
		return observation.KindObjectAndPrefix
	case target.exact != nil:
		return observation.KindObject
	default:
		return observation.KindPrefix
	}
}

// bucketStats is a prefix path's objects, their bytes and the newest one's
// time, unknown when an object has none.
func bucketStats(totals du.Totals) *observation.Stats {
	stats := observation.Stats{Count: totals.Files, Bytes: totals.Size, UnsizedFiles: totals.SizeMissing}
	if totals.Newest != nil && totals.NewestMissing == 0 {
		modifiedAt := totals.Newest.UTC()
		stats.ModifiedAt = &modifiedAt
	}
	return &stats
}

// result is the path's result as kind: its exact facts for an object, and
// stats, which a lookup does not have, for a prefix.
func (target bucketTarget) result(kind observation.Kind, stats *observation.Stats, coverage observation.Coverage, startedAt, observedAt time.Time, version string) observation.Result {
	result := observation.Result{
		Kind:            kind,
		Coverage:        coverage,
		Consistency:     observation.ConsistencyBestEffort,
		StartedAt:       startedAt,
		ObservedAt:      observedAt,
		Producer:        "varve",
		ProducerVersion: version,
		Exclusions:      target.exclusions,
	}
	if kind == observation.KindObject || kind == observation.KindObjectAndPrefix {
		result.Exact = target.exact
	}
	if kind == observation.KindPrefix || kind == observation.KindObjectAndPrefix {
		result.Stats = stats
	}

	return result
}

var _ observation.MultiSource = (*bucketObserver)(nil)
