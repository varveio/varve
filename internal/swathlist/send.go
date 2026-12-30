// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
)

// ListDisk lists the whole tree at root, the top of its mount. It does so as
// the server's lister does (holdRoot): kept to root's filesystem and following
// no link. The folder opened must be top, the directory the caller found at
// root and checked. Another put there since is localfs.ErrRootChanged, and
// nothing is listed. It writes the listing into a new folder of parent, which
// should be on another disk, and returns its path. swath's log goes to log. A
// listing that did not complete is an error naming how it ended. The caller
// removes parent, and what is in it.
func ListDisk(ctx context.Context, root string, top storage.TopMarker, parent string, log io.Writer) (string, error) {
	output := filepath.Join(parent, "listing")
	options := swath.ListOptions{
		Source:        root,
		Output:        output,
		OneFileSystem: true,
		Metadata:      "stat",
		Stdout:        log,
		Stderr:        log,
	}
	held, err := holdRoot(ctx, &options)
	if err != nil {
		return "", fmt.Errorf("list %s: %w", root, err)
	}
	defer held.Close()
	if err := localfs.CheckRoot(ctx, held, top); err != nil {
		return "", fmt.Errorf("list %s: %w", root, err)
	}
	result, err := swath.List(ctx, options)
	if err != nil {
		return "", fmt.Errorf("list %s: %w", root, err)
	}
	if result.Status != swath.ListCompleted {
		return "", fmt.Errorf("list %s: the listing %s (%s)", root, result.Status, result.Class)
	}
	return output, nil
}

// ListBucket lists the whole Bucket listing names (BucketListing)
// in this process, as ListDisk does a disk. A failure is a *ListError. The
// caller first calls IgnoreEndpointEnvironment, so that an S3 endpoint is only
// the Bucket's own.
func ListBucket(ctx context.Context, listing Listing, parent string, log io.Writer) (string, error) {
	output := filepath.Join(parent, "listing")
	listing.Output = output
	result, err := swath.List(ctx, listing.options(log, nil))
	if err == nil && result.Status != swath.ListCompleted {
		err = fmt.Errorf("the listing %s (%s)", result.Status, result.Class)
	}
	if err != nil {
		return "", &ListError{Source: listing.Source, Class: result.Class, Cause: result.Cause, Err: err}
	}
	return output, nil
}

// ListError is a listing of a Bucket that did not complete. Class is its
// outcome's class in swath, and Cause the provider's class of the error, when
// one is known.
type ListError struct {
	Source, Class, Cause string
	Err                  error
}

func (err *ListError) Error() string {
	return "list " + err.Source + ": " + err.Err.Error()
}

func (err *ListError) Unwrap() error {
	return err.Err
}

// IgnoreEndpointEnvironment makes every AWS client of this process take an S3
// endpoint only from its options, as a listing child does. AWS_ENDPOINT_URL and
// a profile's endpoint_url then count for nothing, in a server that the process
// runs too. It sets a variable of the whole process, the only way the AWS SDK
// offers, to the same value at every call. A command that reads a Bucket itself
// calls it before it opens one.
func IgnoreEndpointEnvironment() error {
	name, value, _ := strings.Cut(ignoreEndpointEnvironment, "=")
	return os.Setenv(name, value)
}

// ListFailureReason is the reason of STORAGE_UNREACHABLE that err, a failure of
// ListBucket, is (storage.BucketUnreachableError). It is "" for a failure with
// none of the reasons.
func ListFailureReason(err error) string {
	var ended *ListError
	errors.As(err, &ended)
	switch {
	case errors.Is(err, swath.ErrSourceDenied):
		return "access_denied"
	case errors.Is(err, swath.ErrSourceNotFound):
		return "not_found"
	case ended == nil:
		return ""
	case ended.Class == "fatal" && ended.Cause == "region_redirect":
		return "region_redirect"
	case ended.Class == "stuck" && ended.Cause == "unreachable", ended.Class == "fatal" && ended.Cause == "" && ConnectFailed(err.Error()):
		return "network"
	}
	return ""
}

// ConnectFailed reports whether message, Swath's of a fatal end with no cause,
// is of a connection that was not made, in the words of net.OpError: Swath
// gives a WebHDFS NameNode it cannot connect to no cause.
func ConnectFailed(message string) bool {
	return strings.Contains(message, ": dial tcp")
}
