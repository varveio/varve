// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	cloudstorage "cloud.google.com/go/storage"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/fakegcsserver"
	"github.com/testcontainers/testcontainers-go/modules/localstack"
	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testdocker"
)

// bucketAnswers is what askBucket learns from one Bucket lister: the
// entries and Self of some levels, and some lookups. Times are left out: a live Bucket and its inventory differ there.
type bucketAnswers struct {
	Pages   map[string][]string
	Selves  map[string]string
	Lookups map[string]string
}

// askBucket asks a Bucket lister what browse and refresh ask of it, paging
// limit children at a time.
func askBucket(ctx context.Context, lister Lister, limit int) (bucketAnswers, error) {
	result := bucketAnswers{Pages: map[string][]string{}, Selves: map[string]string{}, Lookups: map[string]string{}}

	for _, prefix := range []string{"", "a/", "a/c/", "deep/one/"} {
		request := listing.PageRequest{Prefix: []byte(prefix), Limit: limit}
		for {
			page, err := lister.Page(ctx, request)
			if err != nil {
				return bucketAnswers{}, fmt.Errorf("page %q: %w", prefix, err)
			}
			for _, entry := range page.Entries {
				result.Pages[prefix] = append(result.Pages[prefix], describeObject(entry))
			}
			if page.Self != nil {
				result.Selves[prefix] = describeObject(*page.Self)
			}
			if page.Next == "" {
				break
			}
			request.Token = page.Next
		}
	}

	for _, key := range []string{"a/", "a/b", "a/c", "missing"} {
		found, err := lister.Lookup(ctx, []byte(key))
		if err != nil {
			return bucketAnswers{}, fmt.Errorf("lookup %q: %w", key, err)
		}
		switch found.State {
		case listing.LookupPresent:
			result.Lookups[key] = "present " + describeObject(*found.Entry)
		case listing.LookupAbsent:
			result.Lookups[key] = "absent"
		default:
			result.Lookups[key] = fmt.Sprintf("unknown: %v", found.Reason)
		}
	}

	return result, nil
}

func describeObject(entry listing.Entry) string {
	if entry.Size == nil {
		return describe(entry)
	}
	return fmt.Sprintf("%s %d", describe(entry), *entry.Size)
}

// expectedBucketAnswers is what askBucket learns from the keys that
// internal/swathtest/testdata/gen.sh lists into s3-objects.
var expectedBucketAnswers = bucketAnswers{
	Pages: map[string][]string{
		"": {
			`object "a" 1`,
			`prefix "a/"`,
			`prefix "ab/"`,
			`prefix "bulk/"`,
			`prefix "deep/"`,
			`prefix "nulls/"`,
			`object "z" 9`,
		},
		"a/": {
			`object "a/b" 10`,
			`object "a/b0" 100`,
			`prefix "a/c/"`,
		},
		"a/c/":      {`object "a/c/d" 5`},
		"deep/one/": {`prefix "deep/one/two/"`},
	},
	Selves: map[string]string{"a/": `object "a/" 0`},
	Lookups: map[string]string{
		"a/":      `present object "a/" 0`,
		"a/b":     `present object "a/b" 10`,
		"a/c":     "absent",
		"missing": "absent",
	},
}

// fixtureObjects are the keys and sizes of the s3-objects fixture.
func fixtureObjects() map[string]int64 {
	objects := map[string]int64{
		"a":                     1,
		"a/":                    0,
		"a/b":                   10,
		"a/b0":                  100,
		"a/c/d":                 5,
		"ab/x":                  1000,
		"deep/one/two/file.txt": 7,
		"nulls/no-metadata":     3,
		"z":                     9,
	}
	for index := range 1100 {
		objects[fmt.Sprintf("bulk/%05d", index)] = int64(index + 1)
	}
	return objects
}

// TestBucketListersAnswerAsTheirInventory asks the same questions of the
// s3-objects inventory and of the same keys in LocalStack and in
// fake-gcs-server, opened live through Open, and expects the same answers.
func TestBucketListersAnswerAsTheirInventory(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	dataset, err := reader.OpenDir(ctx, filepath.Join("..", "swathtest", "testdata", "s3-objects"), seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer dataset.Close()
	if err := dataset.CheckSchema(ctx); err != nil {
		t.Fatal(err)
	}
	expectAnswers(t, ctx, func() (Lister, error) { return OpenInventory(dataset) }, 2)

	t.Run("s3", func(t *testing.T) {
		bucket := localStackBucket(t, ctx)
		expectAnswers(t, ctx, func() (Lister, error) { return Open(ctx, Request{Bucket: bucket}) }, 2)
	})
	// fake-gcs-server answers a delimiter listing with every child, whatever
	// maxResults asks, and swath refuses a page longer than asked for as
	// listing.ErrInvalidPage; a limit above any level's children keeps each
	// level to one page there.
	t.Run("gcs", func(t *testing.T) {
		bucket := fakeGCSBucket(t, ctx)
		expectAnswers(t, ctx, func() (Lister, error) { return Open(ctx, Request{Bucket: bucket}) }, 200)
	})
}

func expectAnswers(t *testing.T, ctx context.Context, open func() (Lister, error), limit int) {
	t.Helper()

	lister, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer lister.Close()

	got, err := askBucket(ctx, lister, limit)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expectedBucketAnswers) {
		t.Errorf("answers:\n got %#v\nwant %#v", got, expectedBucketAnswers)
	}
}

// localStackBucket starts LocalStack, puts the fixture's objects in a new
// Bucket there, and returns its binding. Credentials come from the
// environment, as for any S3 Bucket.
func localStackBucket(t *testing.T, ctx context.Context) *storage.BucketRecord {
	t.Helper()
	testdocker.RequireLinux(ctx, t, os.Getenv("VARVE_REQUIRE_LOCALSTACK") == "1")

	container, err := localstack.Run(ctx, "localstack/localstack:4.8.1")
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start LocalStack: %v", err)
	}
	endpoint, err := container.PortEndpoint(ctx, "4566/tcp", "http")
	if err != nil {
		t.Fatalf("resolve LocalStack endpoint: %v", err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	configuration, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	client := awss3.NewFromConfig(configuration, func(options *awss3.Options) {
		options.BaseEndpoint = aws.String(endpoint)
		options.UsePathStyle = true
	})
	name := "varve-swathsource"
	if _, err := client.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String(name)}); err != nil {
		t.Fatalf("create fixture Bucket: %v", err)
	}
	putFixture(t, func(key string, body []byte) error {
		_, err := client.PutObject(ctx, &awss3.PutObjectInput{Bucket: aws.String(name), Key: aws.String(key), Body: bytes.NewReader(body)})
		return err
	})

	region := "us-east-1"
	pathStyle := true
	return &storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: name, Region: &region, EndpointURL: &endpoint, UsePathStyle: &pathStyle}
}

// fakeGCSBucket starts fake-gcs-server, names it in STORAGE_EMULATOR_HOST,
// puts the fixture's objects in a new Bucket there, and returns its
// binding.
func fakeGCSBucket(t *testing.T, ctx context.Context) *storage.BucketRecord {
	t.Helper()
	testdocker.RequireLinux(ctx, t, os.Getenv("VARVE_REQUIRE_FAKE_GCS") == "1")

	container, err := fakegcsserver.Run(ctx, "fsouza/fake-gcs-server:1.55.1")
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start fake GCS server: %v", err)
	}
	emulator, err := container.StorageURL(ctx)
	if err != nil {
		t.Fatalf("resolve fake GCS server URL: %v", err)
	}
	t.Setenv("STORAGE_EMULATOR_HOST", emulator)

	client, err := cloudstorage.NewClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	name := "varve-swathsource"
	if err := client.Bucket(name).Create(ctx, "", nil); err != nil {
		t.Fatalf("create fixture Bucket: %v", err)
	}
	putFixture(t, func(key string, body []byte) error {
		writer := client.Bucket(name).Object(key).NewWriter(ctx)
		if _, err := writer.Write(body); err != nil {
			_ = writer.Close()
			return err
		}
		return writer.Close()
	})

	return &storage.BucketRecord{Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: name}
}

// putFixture puts each fixture object, of its size, through put, from a
// few goroutines.
func putFixture(t *testing.T, put func(key string, body []byte) error) {
	t.Helper()

	keys := make(chan string)
	var wait sync.WaitGroup
	var failure error
	var once sync.Once
	objects := fixtureObjects()
	for range 16 {
		wait.Go(func() {
			for key := range keys {
				if err := put(key, make([]byte, objects[key])); err != nil {
					once.Do(func() { failure = fmt.Errorf("put %q: %w", key, err) })
				}
			}
		})
	}
	for key := range objects {
		keys <- key
	}
	close(keys)
	wait.Wait()

	if failure != nil {
		t.Fatal(failure)
	}
}

// TestS3OptionsReadThroughTheBucketsElseItsAccountsProfile checks the
// profile a live S3 lister reads through: the Bucket's own, else its cloud
// account's, else none for the ambient credential chain.
func TestS3OptionsReadThroughTheBucketsElseItsAccountsProfile(t *testing.T) {
	region, pathStyle := "us-east-1", false
	own, account := "audit", "prod-read"
	for _, test := range []struct {
		name    string
		own     *string
		account *string
		want    string
	}{
		{name: "none"},
		{name: "account", account: &account, want: account},
		{name: "own over account", own: &own, account: &account, want: own},
	} {
		bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Name: "logs", Region: &region, UsePathStyle: &pathStyle, AWSProfile: test.own, CloudAccountAWSProfile: test.account}
		options, err := s3Options(bucket)
		if err != nil || options.S3.Profile != test.want || options.S3.Region != region {
			t.Errorf("%s: s3Options() = (%+v, %v), want profile %q", test.name, options, err, test.want)
		}
	}
}
