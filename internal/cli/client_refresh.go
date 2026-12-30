// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// readerVersion is the producer version of the reads this command line makes.
// The record keeps none.
const readerVersion = "varve"

// clientLimits are the limits of a read made on the client. A zero deadline is
// no time limit. alone reads the path named and none of the registered paths
// under it, which keep what they have.
type clientLimits struct {
	maxEntries  int64
	deadline    time.Time
	requireFull bool
	alone       bool
}

// allowsAnother reports whether the time limit allows another read.
func (limits clientLimits) allowsAnother() bool {
	return limits.deadline.IsZero() || time.Now().Before(limits.deadline)
}

// remaining is what is left of the time limit, 0 for none.
func (limits clientLimits) remaining() time.Duration {
	if limits.deadline.IsZero() {
		return 0
	}
	// At least a nanosecond: a limit of zero would be none.
	return max(time.Until(limits.deadline), time.Nanosecond)
}

// unlimited reports whether the read has no entry or duration bound and covers
// the whole target, so it may write an inventory patch.
func (limits clientLimits) unlimited() bool {
	return limits.maxEntries == 0 && limits.deadline.IsZero() && !limits.alone
}

// maxClientRefreshAttempts is the most reads one refresh makes, as
// refreshPath's own limit.
const maxClientRefreshAttempts = 3

// clientRefreshJob groups the parameters of one client-side path refresh.
type clientRefreshJob struct {
	at     resolved
	reader clientReader
	limits clientLimits
}

// patchCapture carries the inputs and output of capturing a client refresh
// patch during one walk.
type patchCapture struct {
	arm             ArmPatch
	base            []byte
	baseListsFolder bool
	mode            storage.CaptureMode
	dir             string
	written         []byte
}

// refreshOnClient reads the path at itself and publishes the observations (and
// inventory patch when the plan offers an inventory base). It reads again when
// a conflict occurs (PATH_REFRESH_CONFLICT). Its last read keeps paths
// registered during the read as not_reached.
func (s *session) refreshOnClient(ctx context.Context, at resolved, reader clientReader, limits clientLimits) (*apiv1.RefreshResult, []byte, error) {
	job := clientRefreshJob{at: at, reader: reader, limits: limits}
	for attempt := 1; ; attempt++ {
		result, body, err := s.refreshOnClientOnce(ctx, job, attempt == maxClientRefreshAttempts)
		if attempt < maxClientRefreshAttempts && limits.allowsAnother() && isCode(err, apierr.CodePathRefreshConflict) {
			continue
		}
		return result, body, err
	}
}

// refreshOnClientOnce is one attempt of refreshOnClient. last, or an ended
// time limit, keeps a path registered during the read as not_reached instead
// of failing with PATH_REFRESH_CONFLICT.
func (s *session) refreshOnClientOnce(ctx context.Context, job clientRefreshJob, last bool) (*apiv1.RefreshResult, []byte, error) {
	plan, err := s.beginOnClient(ctx, job.at, job.limits.unlimited())
	if err != nil {
		return nil, nil, err
	}

	var patch *patchCapture
	if plan.InventoryBase != nil && s.app.armPatch != nil {
		dir, err := os.MkdirTemp("", "varve-patch-")
		if err != nil {
			return nil, nil, localFailure("the refresh patch could not be staged", err)
		}
		defer os.RemoveAll(dir)
		kind := extid.Filesystem
		if job.at.storage.Kind == apiv1.StorageKindBucket {
			kind = extid.Bucket
		}
		patch = &patchCapture{
			arm:             s.app.armPatch,
			base:            plan.InventoryBase.Manifest,
			baseListsFolder: plan.InventoryBase.BaseListsFolder,
			mode:            storage.RangeCaptureMode(kind, plan.Registered, job.limits.requireFull),
			dir:             dir,
		}
	}

	body, err := s.readPlanned(ctx, job, *plan, patch)
	if err != nil {
		return nil, nil, err
	}
	return s.completeOnClient(ctx, job, body, patch, last || !job.limits.allowsAnother())
}

// beginOnClient begins the refresh of at.
func (s *session) beginOnClient(ctx context.Context, at resolved, includeBase bool) (*apiv1.PathRefreshPlan, error) {
	params := &apiv1.BeginPathRefreshParams{Path: at.path, IncludeInventoryBase: &includeBase}
	begun, err := s.client.BeginPathRefreshWithResponse(ctx, string(at.storage.ID), params)
	if err != nil {
		return nil, err
	}
	return answered(begun.JSON200, begun.Status())
}

// readPlanned reads the paths of plan, or only the path named under
// job.limits.alone, and returns the completion that says what it found. Once it
// read any path, it gives each it did not read as blocked.
func (s *session) readPlanned(ctx context.Context, job clientRefreshJob, plan apiv1.PathRefreshPlan, patch *patchCapture) (apiv1.CompletePathRefreshRequest, error) {
	body := apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths}
	paths := plan.Paths
	if job.limits.alone && len(paths) > 1 {
		paths = paths[:1]
	}
	results, empty, err := job.reader.read(ctx, job.at.path, paths, job.limits, patch, job.at.label())
	s.noteClientRead(job.reader, err)
	if err != nil {
		return body, err
	}
	if err := job.reader.recheck(ctx, job.at.label()); err != nil {
		return body, err
	}
	if len(results) > 0 {
		for _, path := range plan.Paths[len(paths):] {
			results = append(results, apiv1.PathReadResult{Path: path, Blocked: new(true)})
		}
	}
	body.Results = results
	if empty != nil {
		body.StorageEmpty = new(true)
		body.UnreadPath = empty.Unread
	}
	return body, nil
}

// completeOnClient publishes body, which says what the read found, uploading any
// captured patch to a drop-off reserved with its PlanToken first. last allows paths
// registered during the read, kept as not_reached.
func (s *session) completeOnClient(ctx context.Context, job clientRefreshJob, body apiv1.CompletePathRefreshRequest, patch *patchCapture, last bool) (*apiv1.RefreshResult, []byte, error) {
	if job.limits.requireFull {
		body.RequireFull = new(true)
	}
	if last {
		body.AllowNewRegistrations = new(true)
	}

	if patch != nil && len(patch.written) > 0 {
		handle, digest, err := s.uploadRefreshPatch(ctx, string(job.at.storage.ID), body.PlanToken, patch)
		if err != nil {
			return nil, nil, err
		}
		body.Handle = &handle
		body.PatchManifestDigest = &digest
	}

	response, err := persistently(ctx, busyServer, completeRetryOnce, func() (*apiv1.CompletePathRefreshResponse, error) {
		resp, err := s.client.CompletePathRefreshWithResponse(ctx, string(job.at.storage.ID), &apiv1.CompletePathRefreshParams{Path: job.at.path}, body)
		if err != nil {
			return nil, err
		}
		if _, err := answered(resp.JSON200, resp.Status()); err != nil {
			return resp, err
		}
		return resp, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return response.JSON200, response.Body, nil
}

// patchPartList decodes the part paths listed in patch.json for uploading.
type patchPartList struct {
	Parts []struct {
		Path string `json:"path"`
	} `json:"parts"`
}

// uploadRefreshPatch reserves an upload drop-off bound to planToken, uploads
// patch.json and each part listed in it, and returns the drop-off handle and
// patch_manifest_digest.
func (s *session) uploadRefreshPatch(ctx context.Context, storageID, planToken string, patch *patchCapture) (string, string, error) {
	var listed patchPartList
	if err := json.Unmarshal(patch.written, &listed); err != nil {
		return "", "", localFailure("the refresh patch could not be read", err)
	}
	reserved, err := persistently(ctx, busyServer, nil, func() (*apiv1.ReserveDropOffResponse, error) {
		resp, err := s.client.ReserveDropOffWithResponse(ctx, storageID, apiv1.ReserveDropOffRequest{
			Kind:      apiv1.DropOffKindUpload,
			PlanToken: &planToken,
		})
		if err != nil {
			return nil, err
		}
		if _, err := answered(resp.JSON201, resp.Status()); err != nil {
			return resp, err
		}
		return resp, nil
	})
	if err != nil {
		return "", "", err
	}
	handle := reserved.JSON201.Handle

	// Upload patch.json first, then each part in listed order.
	if err := s.uploadDropOffFile(ctx, storageID, handle, storage.PatchManifestName, func() (io.ReadCloser, int64, error) {
		return io.NopCloser(bytes.NewReader(patch.written)), int64(len(patch.written)), nil
	}); err != nil {
		return "", "", err
	}
	if len(listed.Parts) > 0 {
		dir, err := localfs.OpenFolder(patch.dir)
		if err != nil {
			return "", "", localFailure("the refresh patch could not be read", err)
		}
		defer dir.Close()
		for _, part := range listed.Parts {
			err := s.uploadDropOffFile(ctx, storageID, handle, part.Path, func() (io.ReadCloser, int64, error) {
				content, err := dir.OpenPath(part.Path)
				if err != nil {
					return nil, 0, &heldFileError{err}
				}
				info, err := content.Stat()
				if err != nil {
					_ = content.Close()
					return nil, 0, &heldFileError{err}
				}
				return content, info.Size(), nil
			})
			if err != nil {
				var local *heldFileError
				if errors.As(err, &local) {
					return "", "", localFailure("the refresh patch could not be read", local.err)
				}
				return "", "", err
			}
		}
	}

	sum := sha256.Sum256(patch.written)
	return handle, storage.ManifestDigest(hex.EncodeToString(sum[:])), nil
}

// completeRetryOnce reports whether completePathRefresh retries err once
// (INTERNAL or 408 answered by the server itself).
func completeRetryOnce(err error) bool {
	if serverFailed(err, apierr.CodeInternal) {
		return true
	}
	failure, ok := serverError(err)
	return ok && failure.HTTPStatus() == http.StatusRequestTimeout
}

// readDiskOnClient reads path and paths in one walk. It enters no other device
// and follows no symbolic link.
func readDiskOnClient(ctx context.Context, disk *clientDisk, path string, paths []string, limits clientLimits, patch *patchCapture) ([]apiv1.PathReadResult, *storage.EmptyStorage, error) {
	bound, err := localfs.NewSource(readerVersion).Bind(storage.FormatFilesystemLocator(disk.path))
	if err != nil {
		return nil, nil, err
	}
	// The root the read opens by name must be the top clientDiskFor checked.
	bound.RequireRoot(disk.top)
	return observeOnClient(ctx, extid.Filesystem, bound, path, paths, limits, patch)
}

// observeOnClient reads path and paths of a storage of kind with observer
// within limits. A read that a limit stopped before it found anything at path
// gives no result. empty is storage.FoundStorageEmpty of the read, nil for a path
// read alone.
func observeOnClient(ctx context.Context, kind extid.Type, observer observation.MultiSource, path string, paths []string, limits clientLimits, patch *patchCapture) (results []apiv1.PathReadResult, empty *storage.EmptyStorage, err error) {
	var collect func() ([]byte, error)
	if patch != nil && patch.arm != nil {
		collect, err = patch.arm(observer, path, patch.base, patch.baseListsFolder, patch.mode, patch.dir)
		if err != nil {
			return nil, nil, err
		}
	}
	bounds := observation.Limits{MaxEntries: limits.maxEntries, MaxDuration: limits.remaining()}
	found, err := observation.ObserveMany(ctx, observer, observation.Target{Path: path}, paths, bounds)
	var failure *apierr.Error
	if errors.As(err, &failure) && failure.Code() == apierr.CodeNoMeaningfulResult {
		return []apiv1.PathReadResult{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if collect != nil {
		written, err := collect()
		if err != nil {
			return nil, nil, err
		}
		patch.written = written
	}
	if !limits.alone {
		if empty, err = storage.FoundStorageEmpty(ctx, kind, observer, found, limits.remaining()); err != nil {
			return nil, nil, err
		}
	}

	results = make([]apiv1.PathReadResult, len(found))
	for index, result := range found {
		results[index] = pathReadResult(result)
	}
	return results, empty, nil
}

// clientReadFailure is err, a failed read of the disk of the Filesystem id, as
// the server words its own. A root that cannot be opened is
// STORAGE_UNREACHABLE.
func clientReadFailure(ctx context.Context, id, label string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, storage.ErrFilesystemRootNotOpened) {
		return newFailure(apierr.CodeStorageUnreachable, map[string]any{"storage_id": id, "reason": "not_a_mount"},
			label+" cannot be reached: its folder cannot be opened")
	}
	var refusal *apierr.Error
	if errors.Is(err, storage.ErrPathRecordNotFound) || errors.As(err, &refusal) {
		return err
	}
	return localFailure(label+" could not be read", err)
}

// localFailure is UNAVAILABLE in sentence's words, for a failure of this
// machine to read or send what it read. It adds the file and the operating
// system's words only when a file failed.
func localFailure(sentence string, err error) error {
	var file *fs.PathError
	if errors.As(err, &file) {
		sentence += ": " + file.Op + " " + file.Path + ": " + file.Err.Error()
	}
	return newFailure(apierr.CodeUnavailable, nil, printable(sentence))
}

// pathReadResult is result as completePathRefresh takes it.
func pathReadResult(result observation.TargetResult) apiv1.PathReadResult {
	wired := apiv1.PathReadResult{Path: result.Path, Reached: result.Meaningful}
	if result.Blocked {
		wired.Blocked = new(true)
	}
	if result.Unwalked {
		wired.Unwalked = new(true)
	}
	if !result.Meaningful {
		return wired
	}

	client := storage.ClientObservationOf(result.Result)
	found := &apiv1.PathReadObservation{
		Kind:              apiv1.ObservedKind(client.Kind),
		Coverage:          apiv1.Coverage(client.Coverage),
		UnreadEntriesOnly: client.UnreadEntriesOnly,
	}
	if entry := client.Entry; entry != nil {
		found.Entry = &apiv1.EntryFacts{SizeBytes: entry.SizeBytes, AllocatedBytes: entry.AllocatedBytes, LastModifiedAt: readTime(entry.ModifiedAt)}
	}
	if subtree := client.Subtree; subtree != nil {
		found.Subtree = &apiv1.SubtreeFacts{
			FileCount:         subtree.Count,
			SizeBytes:         subtree.SizeBytes,
			AllocatedBytes:    subtree.AllocatedBytes,
			UnsizedFiles:      subtree.UnsizedFiles,
			UnmeasuredEntries: subtree.UnmeasuredEntries,
			LastModifiedAt:    readTime(subtree.ModifiedAt),
		}
	}
	if exclusions := client.Exclusions; exclusions != nil {
		found.Exclusions = &apiv1.Exclusions{
			PermissionDenied: exclusions.PermissionDenied,
			NestedMount:      exclusions.NestedMount,
			Symlink:          exclusions.Symlink,
			OverBudget:       exclusions.Budget,
			IoError:          exclusions.IOError,
		}
	}
	wired.Observation = found
	return wired
}

// readTime is a time as the wire carries it: nil for a year RFC 3339 cannot
// write.
func readTime(at *time.Time) *apiv1.Timestamp {
	if at == nil || !storage.WritableYear(at) {
		return nil
	}
	return &wire.Time{Time: *at}
}

// listOnClient lists a storage on the client and sends the listing. It returns
// the server's answer and the inventory in it. It refuses --no-wait, and a
// server that takes no listing, before it lists anything.
func (s *session) listOnClient(ctx context.Context, reader clientReader, noWait bool) (inventory apiv1.Inventory, body []byte, err error) {
	named := reader.named()
	label := s.storageLabel(ctx, string(named.ID))
	offered, err := s.listingDropOffs(ctx, label+" is not listed")
	if err != nil {
		return inventory, nil, err
	}
	if noWait {
		return inventory, nil, newFailure(apierr.CodeInvalidRequest, nil,
			label+" is listed on the client, by this command, so --no-wait cannot leave the listing to the server",
			step{"to list it", "leave out --no-wait"})
	}

	sent, body, err := s.listAndSend(ctx, reader, label, offered)
	if err != nil {
		return inventory, nil, err
	}
	return sent.Inventory, body, nil
}

// listAndSend lists the storage, checks that it is still the one found, and
// sends the listing. It returns commitInventory's answer and its body.
func (s *session) listAndSend(ctx context.Context, reader clientReader, label string, offered dropOffs) (*apiv1.CreateInventoryResult, []byte, error) {
	temporary, err := os.MkdirTemp("", "varve-send-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(temporary)
	dataset, err := reader.list(ctx, s, temporary)
	s.noteClientRead(reader, err)
	if err != nil {
		return nil, nil, err
	}
	if err := reader.recheck(ctx, label); err != nil {
		return nil, nil, err
	}
	return s.sendListing(ctx, string(reader.named().ID), label, dataset, offered)
}

// firstMeasurement is how long the first measurement of a path reads, as the
// server's does.
const firstMeasurement = 5 * time.Second

// clientMeasurement groups the inputs for taking a client-side first
// measurement after path registration.
type clientMeasurement struct {
	at       resolved
	result   *apiv1.PathWriteResult
	body     []byte
	metadata metadataFlags
	checked  func() clientReader
}

// measureOnClient takes the first measurement of a path just registered, when
// the server skipped it and this command reads the storage. It returns the
// updated write body and whether the client took ownership of the first
// measurement (so the caller does not re-note server credentials).
func (s *session) measureOnClient(ctx context.Context, req clientMeasurement) ([]byte, bool, error) {
	skipped := req.result.Refresh.Outcome == apiv1.RegistrationRefreshOutcomeSkipped
	if !req.result.Created || req.metadata.noRefresh || !skipped || req.result.Registration == nil || !req.at.storage.LiveListing {
		return req.body, false, nil
	}
	written := req.at
	written.path = req.result.Registration.Path

	var (
		reader    clientReader
		refreshed *apiv1.RefreshResult
		err       error
	)
	if req.checked != nil {
		reader = req.checked()
	} else {
		// The refusal is dropped: like the server, it measures no disk it does not
		// read.
		reader, _, err = s.clientReaderFor(ctx, req.at.storage, req.metadata.anonymous)
	}
	switch {
	case err != nil:
		// Failed before any read was attempted; no credentials were sent.
	case reader != nil:
		refreshed, _, err = s.refreshOnClient(ctx, written, reader, clientLimits{deadline: time.Now().Add(firstMeasurement), alone: true})
	default:
		return req.body, false, nil
	}

	if ctx.Err() != nil {
		return nil, true, ctx.Err()
	}
	if err == nil && !notReached(*refreshed, written.path) {
		req.result.Registration = refreshed.Registration
	}
	req.result.Refresh = firstReadingOutcome(written, refreshed, err)

	registration, err := json.Marshal(req.result.Registration)
	if err != nil {
		return nil, true, err
	}
	refresh, err := json.Marshal(req.result.Refresh)
	if err != nil {
		return nil, true, err
	}
	updated, err := withMembers(req.body, map[string]json.RawMessage{"registration": registration, "refresh": refresh})
	return updated, true, err
}

// firstReadingOutcome is the first measurement of written, as a registration's
// refresh reports it.
func firstReadingOutcome(written resolved, refreshed *apiv1.RefreshResult, err error) apiv1.RegistrationRefresh {
	var failure *apierr.Error
	switch {
	case errors.As(err, &failure):
		body := apiv1.ErrorBodyOf(failure)
		if body.Details == nil {
			body.Details = map[string]any{}
		}
		return apiv1.RegistrationRefresh{Outcome: apiv1.RegistrationRefreshOutcomeFailed, Error: &body}
	case err != nil:
		return apiv1.RegistrationRefresh{Outcome: apiv1.RegistrationRefreshOutcomeFailed, Error: &apiv1.ErrorBody{
			Code: apiv1.ErrorCodeUNAVAILABLE, Message: "the first reading of the path could not be made", Details: map[string]any{},
		}}
	case notReached(*refreshed, written.path):
		return apiv1.RegistrationRefresh{Outcome: apiv1.RegistrationRefreshOutcomeFailed, Error: &apiv1.ErrorBody{
			Code:    apiv1.ErrorCodeINCOMPLETECOVERAGE,
			Message: "the first reading found nothing at the path before it stopped",
			Details: map[string]any{"storage_id": string(written.storage.ID), "path": written.path, "truncated_count": 0, "not_reached_count": 1, "reason": "not_reached"},
		}}
	}
	live := apiv1.SourceLive
	return apiv1.RegistrationRefresh{Outcome: apiv1.RegistrationRefreshOutcomeSucceeded, Source: &live}
}

// notReached reports whether a refresh kept path as not_reached.
func notReached(result apiv1.RefreshResult, path string) bool {
	return len(result.Unchanged) > 0 && result.Unchanged[0].Path == path && result.Unchanged[0].Reason == apiv1.UnchangedReasonNotReached
}
