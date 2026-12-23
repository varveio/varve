// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/localstack"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testdocker"
)

const localStackImage = "localstack/localstack:4.8.1"

func TestBucketRefreshAgainstLocalStack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	testdocker.RequireLinux(ctx, t, os.Getenv("VARVE_REQUIRE_LOCALSTACK") == "1")

	container, err := localstack.Run(ctx, localStackImage)
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start LocalStack: %v", err)
	}

	containerEndpoint, err := container.PortEndpoint(ctx, "4566/tcp", "http")
	if err != nil {
		t.Fatalf("resolve LocalStack endpoint: %v", err)
	}
	endpoint := startLoopbackForwarder(t, containerEndpoint)

	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_SESSION_TOKEN", "test")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	provider := newLocalStackS3Client(t, ctx, endpoint)
	bucketName := "varve-localstack-refresh"
	if _, err := provider.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String(bucketName)}); err != nil {
		t.Fatalf("create fixture Bucket: %v", err)
	}

	objects := make(map[string][]byte, 1003)
	for index := 0; index < 1000; index++ {
		objects[fmt.Sprintf("parent/child/item-%04d", index)] = []byte{'x'}
	}
	exactKey := "parent/child/exact +%2F.txt"
	objects[exactKey] = []byte("exact!")
	objects["parent/sibling.bin"] = []byte("sibling")
	objects["outside.txt"] = []byte("out")
	putObjects(t, ctx, provider, bucketName, objects)

	record := openV1Record(t)
	created, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: swathtest.NewStorageSettings(apiv1.NewS3Bucket{
			Bucket:      bucketName,
			Region:      "us-east-1",
			EndpointURL: &endpoint,
			PathStyle:   new(true),
		}),
		LiveListing: new(true),
	})
	if err != nil {
		t.Fatalf("create configured Bucket: %v", err)
	}
	storageID := swathtest.StorageIDOf(t, created.Storage)
	for _, path := range []string{"parent/", "parent/child/", exactKey} {
		if _, err := record.Register(ctx, created.Storage.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatalf("register %q: %v", path, err)
		}
	}
	contents := liveContents(t, ctx, record.backend.Explore, storageID, "parent/", 1)
	if want := []string{"prefix parent/child/", "object parent/sibling.bin"}; !reflect.DeepEqual(contents, want) {
		t.Fatalf("live contents of parent/ = %q, want %q", contents, want)
	}

	parentBefore := refreshedBucketPath(t, ctx, record, storageID, "parent/", storage.PathRefreshRequest{})
	assertStats(t, "parent/", parentBefore, 1002, 1013)
	childBefore := observationOf(t, record, storageID, "parent/child/")
	assertStats(t, "parent/child/", childBefore, 1001, 1006)

	deleteObject(t, ctx, provider, bucketName, "parent/child/item-0000")
	putObjects(t, ctx, provider, bucketName, map[string][]byte{
		exactKey:                      []byte("eleven-byte"),
		"parent/child/new-object.txt": []byte("12345"),
	})

	childRefresh := refreshedBucketPath(t, ctx, record, storageID, "parent/child/", storage.PathRefreshRequest{})
	assertStats(t, "parent/child/", childRefresh, 1001, 1015)

	parentAfter := observationOf(t, record, storageID, "parent/")
	assertObservationUnchanged(t, "parent/", parentBefore, parentAfter)

	incomplete := refreshedBucketPath(t, ctx, record, storageID, "parent/child/", storage.PathRefreshRequest{MaxEntries: new(int64(1)), RequireFull: new(false)})
	if incomplete == nil || incomplete.Coverage != reconcile.CoverageTruncated {
		t.Fatalf("incomplete child = %+v, want truncated", incomplete)
	}

	putObjects(t, ctx, provider, bucketName, map[string][]byte{exactKey: []byte("thirteen-byte")})
	exact := refreshedBucketPath(t, ctx, record, storageID, exactKey, storage.PathRefreshRequest{})
	if exact == nil || exact.Kind != reconcile.KindObject || exact.Exact == nil || exact.Exact.Bytes != 13 || exact.Exact.ModifiedAt == nil || exact.Stats != nil {
		t.Fatalf("exact object = %#v", exact)
	}

	deleteObject(t, ctx, provider, bucketName, "parent/child/item-0001")
	putObjects(t, ctx, provider, bucketName, map[string][]byte{"parent/child/later.txt": []byte("123456789")})
	laterRefresh := refreshedBucketPath(t, ctx, record, storageID, "parent/child/", storage.PathRefreshRequest{})
	assertStats(t, "parent/child/", laterRefresh, 1001, 1025)
}

func newLocalStackS3Client(t *testing.T, ctx context.Context, endpoint string) *awss3.Client {
	t.Helper()

	configuration, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "test")),
	)
	if err != nil {
		t.Fatalf("configure fixture S3 client: %v", err)
	}

	return awss3.NewFromConfig(configuration, func(options *awss3.Options) {
		options.BaseEndpoint = aws.String(endpoint)
		options.UsePathStyle = true
	})
}

func putObjects(t *testing.T, ctx context.Context, provider *awss3.Client, bucket string, objects map[string][]byte) {
	t.Helper()

	jobs := make(chan string)
	var wait sync.WaitGroup
	var firstErr error
	var errorOnce sync.Once

	for range 24 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for key := range jobs {
				body := objects[key]
				_, err := provider.PutObject(ctx, &awss3.PutObjectInput{
					Bucket:        aws.String(bucket),
					Key:           aws.String(key),
					Body:          bytes.NewReader(body),
					ContentLength: aws.Int64(int64(len(body))),
				})
				if err != nil {
					errorOnce.Do(func() { firstErr = fmt.Errorf("put fixture object %q: %w", key, err) })
				}
			}
		}()
	}
	for key := range objects {
		jobs <- key
	}
	close(jobs)
	wait.Wait()
	if firstErr != nil {
		t.Fatal(firstErr)
	}
}

func deleteObject(t *testing.T, ctx context.Context, provider *awss3.Client, bucket, key string) {
	t.Helper()

	if _, err := provider.DeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}); err != nil {
		t.Fatalf("delete fixture object %q: %v", key, err)
	}
}

// refreshedBucketPath refreshes a registered path of a Bucket and returns
// its observation afterwards.
func refreshedBucketPath(t *testing.T, ctx context.Context, record *v1Record, id extid.StorageID, path string, request storage.PathRefreshRequest) *storage.ObservationRecord {
	t.Helper()

	if _, err := record.backend.Refresher.RefreshPath(ctx, id, path, request); err != nil {
		t.Fatalf("refresh %q: %v", path, err)
	}
	return observationOf(t, record, id, path)
}

// liveContents pages path's live entries, limit rows at a time, and returns
// each row's kind and path.
func liveContents(t *testing.T, ctx context.Context, service *explore.Service, id extid.StorageID, path string, limit int) []string {
	t.Helper()

	live := storage.EntrySourceLive
	request := explore.EntriesRequest{Source: &live, Limit: limit}
	var rows []string
	for {
		page, err := service.ListEntries(ctx, id, path, request)
		if err != nil {
			t.Fatalf("live contents of %q: %v", path, err)
		}
		if page.Truncated || page.Source != storage.EntrySourceLive {
			t.Fatalf("live contents page = %#v", page)
		}
		for _, item := range page.Items {
			rows = append(rows, fmt.Sprintf("%s %s", item.Kind, item.Key))
		}
		if page.NextCursor == nil {
			return rows
		}
		request.Cursor = page.NextCursor
	}
}

func assertStats(t *testing.T, path string, observation *storage.ObservationRecord, objects, bytes int64) {
	t.Helper()

	if observation == nil || observation.Coverage != reconcile.CoverageFull {
		t.Fatalf("Prefix %q = %+v, want full coverage", path, observation)
	}
	if observation.Kind != reconcile.KindPrefix {
		t.Fatalf("Prefix %q kind = %v, want prefix", path, observation.Kind)
	}
	if observation.Stats == nil || observation.Stats.Count != objects || observation.Stats.Bytes != bytes {
		t.Fatalf("Prefix %q stats = %#v, want (%d objects, %d bytes)", path, observation.Stats, objects, bytes)
	}
}

func assertObservationUnchanged(t *testing.T, path string, before, after *storage.ObservationRecord) {
	t.Helper()

	if before == nil || after == nil || !reflect.DeepEqual(after.Stats, before.Stats) || !after.ObservedAt.Equal(before.ObservedAt) {
		t.Fatalf("Prefix %q observation changed: before=%#v after=%#v", path, before, after)
	}
}

func startLoopbackForwarder(t *testing.T, upstreamURL string) string {
	t.Helper()

	parsed, err := url.Parse(upstreamURL)
	if err != nil || parsed.Host == "" {
		t.Fatalf("parse LocalStack endpoint %q: %v", upstreamURL, err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for LocalStack loopback forwarding: %v", err)
	}

	forwarder := &tcpForwarder{
		listener:    listener,
		upstream:    parsed.Host,
		connections: make(map[net.Conn]struct{}),
	}
	forwarder.wait.Add(1)
	go forwarder.serve()
	t.Cleanup(forwarder.close)

	return "http://" + listener.Addr().String()
}

type tcpForwarder struct {
	listener net.Listener
	upstream string

	mutex       sync.Mutex
	connections map[net.Conn]struct{}
	closed      bool
	wait        sync.WaitGroup
}

func (forwarder *tcpForwarder) serve() {
	defer forwarder.wait.Done()

	for {
		connection, err := forwarder.listener.Accept()
		if err != nil {
			return
		}
		if !forwarder.track(connection) {
			_ = connection.Close()
			return
		}

		forwarder.wait.Add(1)
		go forwarder.proxy(connection)
	}
}

func (forwarder *tcpForwarder) proxy(downstream net.Conn) {
	defer forwarder.wait.Done()
	defer forwarder.untrack(downstream)
	defer downstream.Close()

	upstream, err := net.DialTimeout("tcp", forwarder.upstream, 5*time.Second)
	if err != nil {
		return
	}
	if !forwarder.track(upstream) {
		_ = upstream.Close()
		return
	}
	defer forwarder.untrack(upstream)
	defer upstream.Close()

	copied := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, downstream)
		copied <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(downstream, upstream)
		copied <- struct{}{}
	}()
	<-copied
}

func (forwarder *tcpForwarder) track(connection net.Conn) bool {
	forwarder.mutex.Lock()
	defer forwarder.mutex.Unlock()

	if forwarder.closed {
		return false
	}
	forwarder.connections[connection] = struct{}{}

	return true
}

func (forwarder *tcpForwarder) untrack(connection net.Conn) {
	forwarder.mutex.Lock()
	delete(forwarder.connections, connection)
	forwarder.mutex.Unlock()
}

func (forwarder *tcpForwarder) close() {
	forwarder.mutex.Lock()
	forwarder.closed = true
	_ = forwarder.listener.Close()
	for connection := range forwarder.connections {
		_ = connection.Close()
	}
	forwarder.mutex.Unlock()

	forwarder.wait.Wait()
}
