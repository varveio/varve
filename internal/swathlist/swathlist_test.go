// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/storage"
)

func TestBucketListingDescribesTheLiveBucket(t *testing.T) {
	region, endpoint, profile := "eu-west-1", "http://127.0.0.1:9000", "prod-read"
	pathStyle, virtualHost := true, false
	s3 := storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "archive", Region: &region, UsePathStyle: &virtualHost, AWSProfile: &profile}
	recordedAnonymous := s3
	recordedAnonymous.Anonymous = true
	gcs := storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Name: "research", AWSProfile: &profile}
	azure := storage.BucketRefreshBinding{Provider: storage.BucketProviderAzure, StorageAccount: "fixtureacct", Name: "fixture-container"}

	for _, test := range []struct {
		name       string
		bucket     storage.BucketRefreshBinding
		emulator   string
		anonymous  bool
		source     string
		connection source.Options
	}{
		{
			name:       "S3 virtual host",
			bucket:     storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "archive", Region: &region, UsePathStyle: &virtualHost},
			source:     "s3://archive",
			connection: source.Options{S3: source.S3Options{Region: region}},
		},
		{
			name:       "S3 endpoint path style",
			bucket:     storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "archive", Region: &region, EndpointURL: &endpoint, UsePathStyle: &pathStyle},
			source:     "s3://archive",
			connection: source.Options{Endpoint: endpoint, S3: source.S3Options{Region: region, PathStyle: true}},
		},
		{
			name:       "S3 profile",
			bucket:     s3,
			source:     "s3://archive",
			connection: source.Options{S3: source.S3Options{Region: region, Profile: profile}},
		},
		{
			name:       "S3 anonymous sends no credentials",
			bucket:     s3,
			anonymous:  true,
			source:     "s3://archive",
			connection: source.Options{Anonymous: true, S3: source.S3Options{Region: region}},
		},
		{
			name:       "the inventory's mode, not the Bucket's since",
			bucket:     recordedAnonymous,
			source:     "s3://archive",
			connection: source.Options{S3: source.S3Options{Region: region, Profile: profile}},
		},
		{name: "GCS has no AWS profile", bucket: gcs, source: "gs://research"},
		{name: "GCS anonymous", bucket: gcs, anonymous: true, source: "gs://research", connection: source.Options{Anonymous: true}},
		{
			name:       "GCS emulator",
			bucket:     gcs,
			emulator:   "127.0.0.1:4443",
			source:     "gs://research",
			connection: source.Options{Endpoint: "http://127.0.0.1:4443/storage/v1/", Anonymous: true},
		},
		{
			name:       "Azure",
			bucket:     azure,
			source:     "az://fixtureacct/fixture-container",
			connection: source.Options{Azure: source.AzureOptions{RefuseHNS: true}},
		},
		{
			name:       "Azure anonymous",
			bucket:     azure,
			anonymous:  true,
			source:     "az://fixtureacct/fixture-container",
			connection: source.Options{Anonymous: true, Azure: source.AzureOptions{RefuseHNS: true}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := BucketListing(test.bucket, test.emulator, test.anonymous)
			if err != nil {
				t.Fatal(err)
			}
			if want := (Listing{Source: test.source, Connection: &test.connection}); !reflect.DeepEqual(got, want) {
				t.Fatalf("BucketListing() = %s %+v, want %s %+v", got.Source, got.Connection, want.Source, want.Connection)
			}
		})
	}
}

func TestBucketListingRefusesAnIncompleteBinding(t *testing.T) {
	for name, bucket := range map[string]storage.BucketRefreshBinding{
		"S3 without region": {Provider: storage.BucketProviderS3, Name: "archive"},
		"unknown provider":  {Provider: "azure", Name: "archive"},
	} {
		if _, err := BucketListing(bucket, "", false); err == nil {
			t.Fatalf("%s: BucketListing() succeeded", name)
		}
	}
}

// TestListingRoundTripsThroughTheDocument sends each kind of listing
// through the document a child reads, and checks that it reads the same
// listing and gives swath the options it describes.
func TestListingRoundTripsThroughTheDocument(t *testing.T) {
	region, profile, pathStyle := "eu-west-1", "prod-read", true
	s3, err := BucketListing(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "archive", Region: &region, UsePathStyle: &pathStyle, AWSProfile: &profile}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	azure, err := BucketListing(storage.BucketRefreshBinding{Provider: storage.BucketProviderAzure, StorageAccount: "fixtureacct", Name: "fixture-container"}, "", true)
	if err != nil {
		t.Fatal(err)
	}

	for name, listing := range map[string]Listing{
		"S3":         s3,
		"Filesystem": FilesystemListing("/data/work"),
		"Azure":      azure,
		"resume":     ResumeListing(true),
	} {
		t.Run(name, func(t *testing.T) {
			listing.Output, listing.Report = "inv_one", "inv_one.2.report.json"
			document, err := json.Marshal(listing)
			if err != nil {
				t.Fatal(err)
			}
			got, err := ReadListing(bytes.NewReader(document))
			if err != nil || !reflect.DeepEqual(got, listing) {
				t.Fatalf("ReadListing(%s) = (%+v, %v), want %+v", document, got, err, listing)
			}
		})
	}

	s3.Output, s3.Report = "inv_one", "inv_one.1.report.json"
	options := s3.options(nil, nil)
	want := swath.ListOptions{Source: "s3://archive", Output: "inv_one", Report: "inv_one.1.report.json", Connection: &source.Options{S3: source.S3Options{Region: region, Profile: "prod-read", PathStyle: pathStyle}}}
	if !reflect.DeepEqual(options, want) {
		t.Fatalf("options() = %+v, want %+v", options, want)
	}
	if options := FilesystemListing("/data/work").options(nil, nil); options.Source != "/data/work" || !options.OneFileSystem || options.Connection != nil {
		t.Fatalf("Filesystem options() = %+v", options)
	}
}

func TestReadListingRefusesWhatIsNotOneListing(t *testing.T) {
	for _, document := range []string{
		`{"source": "/data/work", "output": "inv_one"}`,
		`{"source": "/data/work", "report": "r"}`,
		`{"output": "inv_one", "report": "r"}`,
		`{"source": "/data/work", "resume": true, "output": "inv_one", "report": "r"}`,
		`{"source": "/data/work", "output": "inv_one", "report": "r", "include": ["a*"]}`,
		`{"source": "/data/work", "output": "inv_one", "report": "r"} {}`,
		`{"source": "/data/work", "output": "inv_one", "rep`,
	} {
		if listing, err := ReadListing(strings.NewReader(document)); err == nil {
			t.Fatalf("ReadListing(%s) = %+v, want an error", document, listing)
		}
	}
}

// TestAReasonCrossesFromChildToParent lists a local root that is not
// there, writes its end as a child does and reads it as the parent does:
// the parent's error matches swath's reason with errors.Is and no other,
// with swath's message.
func TestAReasonCrossesFromChildToParent(t *testing.T) {
	dir := t.TempDir()
	result, listErr := swath.List(t.Context(), swath.ListOptions{Source: filepath.Join(dir, "missing"), Output: filepath.Join(dir, "run")})
	if !errors.Is(listErr, swath.ErrSourceNotFound) {
		t.Fatalf("List() error = %v, want ErrSourceNotFound", listErr)
	}

	var lines bytes.Buffer
	writer := &lineWriter{output: &lines}
	writer.write(childLine{Progress: &swath.ListProgress{RowsFetched: 1}})
	writer.write(childLine{End: endLineOf(result, listErr)})
	end, err := readEnd(&lines, false)
	if err != nil {
		t.Fatal(err)
	}

	if !errors.Is(end.Err, swath.ErrSourceNotFound) || errors.Is(end.Err, swath.ErrSourceDenied) || errors.Is(end.Err, swath.ErrOutputInUse) || errors.Is(end.Err, swath.ErrUsage) {
		t.Fatalf("the parent's error %v matches the wrong reasons", end.Err)
	}
	if end.Err.Error() != listErr.Error() || end.Result != result || end.Result.Status != swath.ListFailed {
		t.Fatalf("End = %+v (%v), want %+v (%v)", end.Result, end.Err, result, listErr)
	}
}

// TestAChildLineIsBounded writes, as a child does, the end of a listing
// whose error message is longer than a child gives, in characters that
// JSON escapes, and reads it as the parent does: the parent reads the end,
// its message cut. It reads a line exactly as long as a parent reads, its
// newline included. It then reads a child that writes a line longer than
// a parent reads and nothing after it, by far or by one byte, and keeps
// its end open: the parent stops reading once past the bound, with a line
// that is not a listing message, without waiting for the line to end.
func TestAChildLineIsBounded(t *testing.T) {
	var lines bytes.Buffer
	writer := &lineWriter{output: &lines}
	failure := errors.New(strings.Repeat("\x01", 2*maxEndMessage))
	writer.write(childLine{End: endLineOf(swath.ListResult{Status: swath.ListFailed, Class: "fatal"}, failure)})
	end, err := readEnd(&lines, false)
	if err != nil || end.Err == nil || len(end.Err.Error()) > maxEndMessage {
		t.Fatalf("End = (%+v, %v), want a failure with a message of at most %d bytes", end.Result, err, maxEndMessage)
	}

	progress := `{"progress":{"RowsFetched":3}}`
	lines.Reset()
	lines.WriteString(progress + strings.Repeat(" ", maxLineBytes-len(progress)-1) + "\n")
	writer.write(childLine{End: endLineOf(swath.ListResult{Status: swath.ListCompleted, Class: "ok", Complete: true}, nil)})
	if end, err := readEnd(&lines, false); err != nil || end.Result.Status != swath.ListCompleted {
		t.Fatalf("End after a line of %d bytes = (%+v, %v), want a completed listing", maxLineBytes, end.Result, err)
	}

	for _, length := range []int{2 * maxLineBytes, maxLineBytes + 1} {
		endless, child := io.Pipe()
		go func() { _, _ = child.Write(bytes.Repeat([]byte("x"), length)) }()
		read := make(chan error, 1)
		go func() {
			_, err := readEnd(endless, false)
			read <- err
		}()
		select {
		case err := <-read:
			if !errors.Is(err, ErrListingLost) || !errors.Is(err, errNotAMessage) {
				t.Fatalf("readEnd of a line of %d bytes = %v, want a line that is not a listing message", length, err)
			}
		case <-time.After(waitLimit):
			t.Fatalf("readEnd of a line of %d bytes did not return within %s", length, waitLimit)
		}
		_ = endless.Close()
	}
}

func TestChildEnvironment(t *testing.T) {
	got := childEnvironment([]string{
		"HOME=/people/alice",
		"SWATH_CPUPROFILE=/data/varve.db",
		"AWS_PROFILE=archive",
		"SWATH_MEMPROFILE=/data/varve.db",
		"VARVE_TOKEN=test-token",
		"VARVE_TOKEN_FILE=/run/secrets/varve-token",
		"VARVE_TOKEN_FILE_BACKUP=/run/secrets/backup",
	})
	want := []string{"HOME=/people/alice", "AWS_PROFILE=archive", "VARVE_TOKEN_FILE_BACKUP=/run/secrets/backup", ignoreEndpointEnvironment}
	if !slices.Equal(got, want) {
		t.Fatalf("childEnvironment() = %q, want %q", got, want)
	}
}

// TestAChildsCommandHasItsEnvironmentAlone builds, and does not start, the
// command of a child whose environment names one variable: the command has
// it, filtered by childEnvironment, and none of this process's, so a
// variable of this process its caller left out is absent; a command with
// no program is refused before anything starts. That a child started with
// no environment has none of this process's is
// TestAChildGivenNoEnvironmentHasNoneOfThisProcesss.
func TestAChildsCommandHasItsEnvironmentAlone(t *testing.T) {
	t.Setenv("VARVE_TEST_PARENT_SECRET", "kept-out")
	command, err := childCommand(Command{Path: "/bin/lister", Args: []string{"child"}, Env: []string{"PATH=/bin", "SWATH_CPUPROFILE=/data/varve.db"}}, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"PATH=/bin", ignoreEndpointEnvironment}; !slices.Equal(command.Env, want) {
		t.Fatalf("the child's environment = %q, want %q", command.Env, want)
	}
	if want := []string{"/bin/lister", "child"}; command.Path != "/bin/lister" || !slices.Equal(command.Args, want) {
		t.Fatalf("the child's command = %s %q, want /bin/lister %q", command.Path, command.Args, want)
	}

	if _, err := childCommand(Command{Env: []string{"PATH=/bin"}}, nil, io.Discard); err == nil {
		t.Fatal("a command with no program was built")
	}
}
