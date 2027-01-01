// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// How a listing is sent is stated in api/v1/spec/cli/sending-a-listing.md.

// dropOffVariable is the environment variable that chooses how the files of a
// listing travel.
const dropOffVariable = "VARVE_DROP_OFF_KIND"

// dropOffs are the drop-offs a server offers this command.
type dropOffs struct {
	most map[apiv1.DropOffKind]int64

	// named is the kind VARVE_DROP_OFF_KIND names, "" for none.
	named apiv1.DropOffKind
}

// listingDropOffs reads what the server offers, before the command makes or
// finds a listing. It refuses when no listing can be sent. untaken says what a
// read-only server does not do then.
func (s *session) listingDropOffs(ctx context.Context, untaken string) (dropOffs, error) {
	named := apiv1.DropOffKind(s.app.env(dropOffVariable))
	switch named {
	case "", apiv1.DropOffKindUpload, apiv1.DropOffKindServerFolder:
	default:
		return dropOffs{}, mistakef("%s: %q is not upload or server_folder", dropOffVariable, displayOperand(string(named)))
	}
	record, err := s.getRecord(ctx)
	if err != nil {
		return dropOffs{}, err
	}
	if record.Server.ReadOnly {
		return dropOffs{}, newFailure(apierr.CodeReadOnly, map[string]any{"reason": "operation"}, "the server is read-only, so "+untaken)
	}
	if len(record.Server.DropOffs) == 0 {
		return dropOffs{}, newFailure(apierr.CodeNotImplemented, nil, "this server takes no listing from a client")
	}
	offered := dropOffs{most: map[apiv1.DropOffKind]int64{}, named: named}
	for _, offer := range record.Server.DropOffs {
		offered.most[offer.Kind] = offer.MaxBytes
	}
	if _, offers := offered.most[named]; named != "" && !offers {
		return dropOffs{}, newFailure(apierr.CodeInvalidRequest, map[string]any{"field": "kind", "reason": "kind_not_offered"},
			fmt.Sprintf("this server does not offer the drop-off %s, which %s names", named, dropOffVariable))
	}
	return offered, nil
}

// kindFor is the first kind that this command can use and that takes a listing
// of size bytes. It looks up the command's machine only when that decides.
func (s *session) kindFor(ctx context.Context, offered dropOffs, size int64) (apiv1.DropOffKind, error) {
	first := offered.named
	switch {
	case first != "":
	case s.endpoint == "":
		first = apiv1.DropOffKindServerFolder
	default:
		first = apiv1.DropOffKindUpload
	}
	most, offers := offered.most[first]
	if offers && size <= most {
		return first, nil
	}

	folder, offers := offered.most[apiv1.DropOffKindServerFolder]
	if offered.named == "" && localEndpoint(s.endpoint) && offers && folder > most {
		elsewhere, err := s.namedMachine(ctx)
		if err != nil {
			return "", err
		}
		if elsewhere == nil {
			if size <= folder {
				return apiv1.DropOffKindServerFolder, nil
			}
			most = folder
		}
	}
	var steps []step
	if s.app.loopback && s.namedHere(ctx) == nil {
		steps = []step{{"to send it on the server's machine", "use the server's socket as the endpoint"}}
	}
	return "", newFailure(apierr.CodeInvalidRequest, map[string]any{"limit_bytes": most},
		fmt.Sprintf("the listing is %s, and this server takes at most %s from this client", formatBytes(size), formatBytes(most)), steps...)
}

// localEndpoint reports whether endpoint is a socket or a named pipe, which
// only this machine reaches.
func localEndpoint(endpoint string) bool {
	return strings.HasPrefix(endpoint, "unix:") || strings.HasPrefix(endpoint, "npipe:")
}

// sentListing says how a listing is committed: who made it, and where it was
// when it existed already. A nil use puts the inventory in use.
type sentListing struct {
	origin       apiv1.DropOffOrigin
	importedFrom *string
	use          *bool
}

// sendListing sends the listing this command made in folder to the storage id,
// and commits it (commitListing).
func (s *session) sendListing(ctx context.Context, id, label, folder string, offered dropOffs) (*apiv1.CreateInventoryResult, []byte, error) {
	made, err := localfs.OpenFolder(folder)
	if err != nil {
		return nil, nil, unsentListing(label, err)
	}
	listing, err := swathlist.HoldListing(made)
	if err != nil {
		return nil, nil, unsentListing(label, err)
	}
	defer listing.Close()
	return s.sendHeld(ctx, id, label, listing, offered, sentListing{origin: apiv1.DropOffOriginClient})
}

func unsentListing(label string, err error) error {
	return localFailure("the listing of "+label+" cannot be sent", err)
}

// sendHeld is sendListing of an open listing, committed as sent says.
func (s *session) sendHeld(ctx context.Context, id, label string, listing *swathlist.HeldListing, offered dropOffs, sent sentListing) (*apiv1.CreateInventoryResult, []byte, error) {
	kind, err := s.kindFor(ctx, offered, listing.Bytes)
	if err != nil {
		return nil, nil, err
	}

	handle, err := s.dropListing(ctx, id, kind, sent.origin, listing)
	var local *heldFileError
	if errors.As(err, &local) {
		return nil, nil, unsentListing(label, local.err)
	}
	if err != nil {
		return nil, nil, sendAgain(err)
	}
	digest := storage.ManifestDigest(listing.ManifestSHA256)
	request := apiv1.CommitInventoryRequest{Handle: &handle, ManifestDigest: &digest, ImportedFrom: sent.importedFrom, Use: sent.use}
	began := time.Now()
	for {
		response, err := persistently(ctx, untoldCommit, nil, func() (*apiv1.CommitInventoryResponse, error) {
			return s.client.CommitInventoryWithResponse(ctx, id, request)
		})
		if untoldCommit(err) {
			return nil, nil, maybeRecorded(s.app.host, err, label)
		}
		if err != nil {
			return nil, nil, sendAgain(err)
		}
		committed, body, err := s.commitListing(ctx, response, label)
		// The handle of a commit that failed names its drop-off still. One whose
		// end was not seen (stoppedAsking) goes on.
		_, unseen := errors.AsType[*madeFailure](err)
		if unseen || !busyServer(err) || time.Since(began) >= busyAllowance {
			return committed, body, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(busyPause):
		}
	}
}

// commitListing waits until the commit that commitInventory answered with
// response has ended, showing progress as inventory create does. It returns the
// answer and its body with the inventory as it ended. The error of one that
// failed is returned as the server's refusal of the listing (commitFailure).
// label is the storage.
func (s *session) commitListing(ctx context.Context, response *apiv1.CommitInventoryResponse, label string) (*apiv1.CreateInventoryResult, []byte, error) {
	recorded := response.JSON201
	if recorded == nil {
		recorded = response.JSON200
	}
	recorded, err := answered(recorded, response.Status())
	if err != nil {
		return nil, nil, err
	}
	ended, endedBody, err := s.waitListing(ctx, recorded.Inventory, label)
	if isCode(err, apierr.CodeInventoryNotFound) {
		return nil, nil, deletedMeanwhile(s.app.host, err, label)
	}
	if err != nil {
		return nil, nil, err
	}
	if ended.Status == apiv1.InventoryStatusFailed && ended.Error != nil {
		return nil, nil, commitFailure(*ended.Error)
	}
	body := response.Body
	if endedBody != nil {
		if body, err = withMembers(body, map[string]json.RawMessage{"inventory": endedBody}); err != nil {
			return nil, nil, err
		}
	}
	return &apiv1.CreateInventoryResult{Inventory: ended, Created: recorded.Created}, body, nil
}

// commitFailure is reason, why a commit failed, as the error of the command. The
// server has no words for a LISTING_FAILED of a commit but that it is a fault.
func commitFailure(reason apiv1.ErrorBody) error {
	code := apierr.Code(reason.Code)
	if reason.Code == apiv1.ErrorCodeLISTINGFAILED {
		code = apierr.CodeInternal
	}
	return apierr.New(code, reason.Message, reason.Details)
}

// dropListing puts the listing's files at a drop-off of kind, and returns the
// drop-off's handle. It never writes over a file. When it cannot write to the
// server's folder, it reserves another drop-off once.
func (s *session) dropListing(ctx context.Context, id string, kind apiv1.DropOffKind, origin apiv1.DropOffOrigin, listing *swathlist.HeldListing) (string, error) {
	for attempt := 1; ; attempt++ {
		response, err := s.client.ReserveDropOffWithResponse(ctx, id, apiv1.ReserveDropOffRequest{Kind: kind, Origin: &origin})
		if err != nil {
			return "", err
		}
		made, err := answered(response.JSON201, response.Status())
		if err != nil {
			return "", err
		}
		if kind == apiv1.DropOffKindUpload {
			return made.Handle, s.uploadListing(ctx, id, made.Handle, listing)
		}

		putAt := ""
		if made.PutAt != nil {
			putAt = *made.PutAt
		}
		err = writeListing(ctx, putAt, listing)
		var local *heldFileError
		switch {
		case err == nil, errors.As(err, &local), ctx.Err() != nil:
			return made.Handle, err
		case attempt == 2:
			return "", newFailure(apierr.CodeUnavailable, nil, printable("the listing cannot be written to "+putAt+": "+systemReason(err)))
		}
	}
}

// heldFileError is a failure to read the listing sent, which is no fault of
// where it goes.
type heldFileError struct{ err error }

func (failure *heldFileError) Error() string { return failure.err.Error() }

func (failure *heldFileError) Unwrap() error { return failure.err }

// uploadListing sends each file of the listing in a request of its own.
func (s *session) uploadListing(ctx context.Context, id, handle string, listing *swathlist.HeldListing) error {
	for _, file := range listing.Files {
		err := s.uploadDropOffFile(ctx, id, handle, file.Name, func() (io.ReadCloser, int64, error) {
			content, err := listing.Open(file)
			if err != nil {
				return nil, 0, &heldFileError{err}
			}
			return content, file.Bytes, nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// uploadDropOffFile uploads one file to a drop-off, reopening it via open on
// each retry.
func (s *session) uploadDropOffFile(ctx context.Context, id, handle, name string, open func() (io.ReadCloser, int64, error)) error {
	_, err := persistently(ctx, busyServer, nil, func() (*apiv1.UploadDropOffFileResponse, error) {
		content, size, err := open()
		if err != nil {
			return nil, err
		}
		defer content.Close()
		params := &apiv1.UploadDropOffFileParams{Name: name}
		response, err := s.client.UploadDropOffFileWithBodyWithResponse(ctx, id, handle, params, "application/octet-stream", io.NopCloser(content), wholeBody(size))
		if err != nil {
			return nil, err
		}
		_, err = answered(response.JSON200, response.Status())
		return response, err
	})
	return err
}

// wholeBody states the length of a request's body and has the server accept it
// before it is sent. A server receiving other files can then refuse at once.
func wholeBody(size int64) apiv1.RequestEditorFn {
	return func(_ context.Context, request *http.Request) error {
		request.ContentLength = size
		if size == 0 {
			request.Body = http.NoBody
			return nil
		}
		request.Header.Set("Expect", "100-continue")
		return nil
	}
}

// writeListing creates each file of the listing below putAt, a folder that the
// server made. It overwrites no file and follows no link, on the way to putAt
// or below it.
func writeListing(ctx context.Context, putAt string, listing *swathlist.HeldListing) error {
	target, err := localfs.OpenUnlinkedFolder(ctx, putAt)
	if err != nil {
		return err
	}
	defer target.Close()
	for _, file := range listing.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := writeHeldFile(target, listing, file); err != nil {
			return err
		}
	}
	return nil
}

func writeHeldFile(target *localfs.Folder, listing *swathlist.HeldListing, file swathlist.HeldFile) error {
	content, err := listing.Open(file)
	if err != nil {
		return &heldFileError{err}
	}
	defer content.Close()
	written, err := target.CreatePath(file.Name)
	if err != nil {
		return err
	}
	_, err = io.Copy(written, heldReader{content})
	return errors.Join(err, written.Close())
}

// heldReader marks a failure to read the listing (heldFileError).
type heldReader struct{ io.Reader }

func (reader heldReader) Read(p []byte) (int, error) {
	n, err := reader.Reader.Read(p)
	if err != nil && err != io.EOF {
		err = &heldFileError{err}
	}
	return n, err
}

// systemReason is why the system refused a file, without the file's name.
func systemReason(err error) string {
	var file *fs.PathError
	if errors.As(err, &file) {
		return file.Err.Error()
	}
	return err.Error()
}

// How often, and for how long, a file or a commit is sent again.
const (
	busyPause     = time.Second
	busyAllowance = time.Minute
)

// persistently sends the request again while passing accepts its failure, and
// once when the connection ended before an answer or retryOnce accepts it.
func persistently[R any](ctx context.Context, passing, retryOnce func(error) bool, send func() (R, error)) (R, error) {
	var since time.Time
	resent := false
	for {
		response, err := send()
		switch {
		case err == nil || ctx.Err() != nil:
			return response, err
		case apiclient.Unanswered(err) || (retryOnce != nil && retryOnce(err)):
			if resent {
				return response, err
			}
			resent = true
		case passing(err):
			if since.IsZero() {
				since = time.Now()
			}
			if time.Since(since) >= busyAllowance {
				return response, err
			}
			select {
			case <-ctx.Done():
				return response, ctx.Err()
			case <-time.After(busyPause):
			}
		default:
			return response, err
		}
	}
}

// busyServer reports whether err is UNAVAILABLE as the server answered it.
func busyServer(err error) bool {
	return serverFailed(err, apierr.CodeUnavailable)
}

// untoldCommit reports whether the inventory may have been recorded though its
// commit failed with err. The same commit sent again tells. See
// api/v1/spec/cli/sending-a-listing.md#when-the-listing-may-have-been-recorded.
func untoldCommit(err error) bool {
	return serverFailed(err, apierr.CodeUnavailable, apierr.CodeInternal)
}

// serverError returns err as an *apierr.Error answered by the server itself.
// An answer from something in front of the server has its status in details.
func serverError(err error) (*apierr.Error, bool) {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return nil, false
	}
	_, foreign := failure.Details()["status"]
	return failure, !foreign
}

// serverFailed reports whether err is one of codes as the server answered it.
// A redirect, which the client words as INTERNAL, has a status below 500.
func serverFailed(err error, codes ...apierr.Code) bool {
	failure, ok := serverError(err)
	return ok && slices.Contains(codes, failure.Code()) && failure.HTTPStatus() >= http.StatusInternalServerError
}

// maybeRecorded is err, an untoldCommit that did not pass, with a step to look
// before sending again. Another run could record the listing twice. The
// sentence says so too, since machine refresh prints it alone. label is the
// storage.
func maybeRecorded(h host, err error, label string) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return err
	}
	text := failureText{
		sentence: failure.Message() + "; the listing may have been recorded, so look before you send it again",
		steps:    []step{seeRecorded(h, label)},
	}
	if failure.Code() == apierr.CodeInternal {
		text.steps = append(text.steps, faultSteps()...)
	}
	return explained(failure, text)
}

// seeRecorded is the step that lists the inventories of the storage label.
func seeRecorded(h host, label string) step {
	return step{"to see what is recorded", h.commandLine(programName+" inventory list", label)}
}

// sendAgain is err, the failure of a send, with the step that sends the
// listing again when its drop-off has ended.
func sendAgain(err error) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Details()["reason"] != "handle_not_valid" {
		return err
	}
	return explained(failure, failureText{sentence: failure.Message(), steps: []step{{"to send the listing again", "run the command again"}}})
}

// deletedMeanwhile is err, the failure of a wait for a commit, with the step for
// an inventory deleted before the command saw how it ended. label is the
// storage.
func deletedMeanwhile(h host, err error, label string) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInventoryNotFound {
		return err
	}
	return explained(failure, failureText{sentence: failure.Message(), steps: []step{seeRecorded(h, label)}})
}
