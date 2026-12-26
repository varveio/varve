// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// TestOpenUnresolvableEndpoint fails a live S3 lister at an endpoint whose
// host does not exist at once, as host_not_found with the host the read
// is sent to, before swath's retries can spend half a minute on it.
func TestOpenUnresolvableEndpoint(t *testing.T) {
	if !inProxyEnvironment(t) {
		return
	}
	t.Cleanup(UseHostLookup(noHostExists))

	const region, endpoint = "lab", "https://minio.nonexistent.invalid:9000"
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Name: "archive", Options: map[string]string{"region": region, "endpoint_url": endpoint, "path_style": "false"}}
	lister, err := Open(context.Background(), Request{Bucket: &bucket, Anonymous: true})
	if err == nil {
		_ = lister.Close()
		t.Fatal("Open() succeeded, want host_not_found before swath is asked")
	}

	const host = "archive.minio.nonexistent.invalid"
	var unreachable *storage.BucketUnreachableError
	if !errors.As(err, &unreachable) || unreachable.Reason != "host_not_found" || unreachable.Host != host {
		t.Fatalf("Open() = %v, want host_not_found for %s", err, host)
	}
}

// TestCheckHost names the host each Bucket's requests are sent to, as the
// transport dials it, when the resolver says it does not exist; it asks
// nothing about an address or a name longer than DNS allows.
func TestCheckHost(t *testing.T) {
	if !inProxyEnvironment(t, "STORAGE_EMULATOR_HOST=") {
		return
	}
	t.Cleanup(UseHostLookup(noHostExists))

	label := strings.Repeat("a", 63)
	cases := []struct {
		name, region, endpoint string
		pathStyle              bool
		want                   string
	}{
		{"archive", "us-east1", "", false, "archive.s3.us-east1.amazonaws.com"},
		{"archive", "us-east1", "", true, "s3.us-east1.amazonaws.com"},
		{"archive", "fips-us-west-2", "", true, "s3-fips.us-west-2.amazonaws.com"},
		{"archive", "aws-global", "", true, "s3.amazonaws.com"},
		{"archive", "cn-north-1", "", true, "s3.cn-north-1.amazonaws.com.cn"},
		{"archive", "lab", "https://objects.example", false, "archive.objects.example"},
		{"archive", "lab", "https://objects.example", true, "objects.example"},
		{"my.archive", "lab", "https://objects.example", false, "objects.example"},
		{"archive", "lab", "http://127.0.0.1:9000", false, ""},
		{"archive", "lab", "https://bücher.example", true, "xn--bcher-kva.example"},
		{"archive", "lab", "https://" + label + "a.example", true, ""},
		{"archive", "lab", "https://" + strings.Repeat(label+".", 4) + "example", true, ""},
	}
	for _, c := range cases {
		bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Name: c.name, Options: map[string]string{"region": c.region, "path_style": strconv.FormatBool(c.pathStyle)}}
		if c.endpoint != "" {
			bucket.Options["endpoint_url"] = c.endpoint
		}
		checkHost(t, bucket, c.want)
	}

	checkHost(t, storage.BucketRecord{Provider: storage.BucketProviderGCS, Name: "archive"}, "storage.googleapis.com")
	checkHost(t, storage.BucketRecord{Provider: storage.BucketProviderAzure, Namespace: "media", Name: "archive"}, "media.blob.core.windows.net")
}

// TestCheckHostThroughAProxy asks nothing of the resolver for a request
// the environment sends through a proxy, which resolves the host itself,
// and asks about one that NO_PROXY names by the host it is sent to.
func TestCheckHostThroughAProxy(t *testing.T) {
	if !inProxyEnvironment(t, "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=archive.objects.example") {
		return
	}
	t.Cleanup(UseHostLookup(noHostExists))

	const region, endpoint = "us-east1", "https://objects.example"
	checkHost(t, storage.BucketRecord{Provider: storage.BucketProviderS3, Name: "archive", Options: map[string]string{"region": region, "path_style": "false"}}, "")
	checkHost(t, storage.BucketRecord{Provider: storage.BucketProviderS3, Name: "archive", Options: map[string]string{"region": region, "endpoint_url": endpoint, "path_style": "false"}}, "archive.objects.example")
}

// TestCheckListingHostProxyPrecedence pins how CheckListingHost resolves
// proxy and emulator environment variables through getenv: scheme selection,
// uppercase-over-lowercase precedence with empty-string fallback, NO_PROXY
// host matching, CGI handling, and fresh evaluation on each call.
func TestCheckListingHostProxyPrecedence(t *testing.T) {
	t.Cleanup(UseHostLookup(noHostExists))

	const (
		proxy        = "http://proxy.internal:8080"
		invalidProxy = "http://proxy\x7f.internal:8080"
	)
	httpsBucket := storage.BucketRecord{
		Provider: storage.BucketProviderS3,
		Name:     "archive",
		Options:  map[string]string{"region": "lab", "endpoint_url": "https://objects.example", "path_style": "false"},
	}
	httpsPathStyleBucket := storage.BucketRecord{
		Provider: storage.BucketProviderS3,
		Name:     "archive",
		Options:  map[string]string{"region": "lab", "endpoint_url": "https://objects.example", "path_style": "true"},
	}
	httpBucket := storage.BucketRecord{
		Provider: storage.BucketProviderS3,
		Name:     "archive",
		Options:  map[string]string{"region": "lab", "endpoint_url": "http://objects.example", "path_style": "false"},
	}
	httpLocalhostBucket := storage.BucketRecord{
		Provider: storage.BucketProviderS3,
		Name:     "archive",
		Options:  map[string]string{"region": "lab", "endpoint_url": "http://localhost:9000", "path_style": "true"},
	}
	gcsBucket := storage.BucketRecord{
		Provider: storage.BucketProviderGCS,
		Name:     "archive",
	}

	cases := []struct {
		name   string
		bucket storage.BucketRecord
		env    map[string]string
		want   string
	}{
		{
			name:   "no proxy looks up HTTPS host",
			bucket: httpsBucket,
			want:   "archive.objects.example",
		},
		{
			name:   "no proxy looks up HTTP host",
			bucket: httpBucket,
			want:   "archive.objects.example",
		},
		{
			name:   "HTTPS_PROXY skips lookup for https",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy},
			want:   "",
		},
		{
			name:   "https_proxy skips lookup for https",
			bucket: httpsBucket,
			env:    map[string]string{"https_proxy": proxy},
			want:   "",
		},
		{
			name:   "HTTPS_PROXY does not apply to http",
			bucket: httpBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy},
			want:   "archive.objects.example",
		},
		{
			name:   "https_proxy does not apply to http",
			bucket: httpBucket,
			env:    map[string]string{"https_proxy": proxy},
			want:   "archive.objects.example",
		},
		{
			name:   "HTTP_PROXY skips lookup for http",
			bucket: httpBucket,
			env:    map[string]string{"HTTP_PROXY": proxy},
			want:   "",
		},
		{
			name:   "http_proxy skips lookup for http",
			bucket: httpBucket,
			env:    map[string]string{"http_proxy": proxy},
			want:   "",
		},
		{
			name:   "HTTP_PROXY does not apply to https",
			bucket: httpsBucket,
			env:    map[string]string{"HTTP_PROXY": proxy},
			want:   "archive.objects.example",
		},
		{
			name:   "http_proxy does not apply to https",
			bucket: httpsBucket,
			env:    map[string]string{"http_proxy": proxy},
			want:   "archive.objects.example",
		},
		{
			name:   "uppercase HTTPS_PROXY overrides lowercase https_proxy when uppercase is invalid",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": invalidProxy, "https_proxy": proxy},
			want:   "archive.objects.example",
		},
		{
			name:   "uppercase HTTPS_PROXY overrides lowercase https_proxy when lowercase is invalid",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "https_proxy": invalidProxy},
			want:   "",
		},
		{
			name:   "empty HTTPS_PROXY falls back to lowercase https_proxy",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": "", "https_proxy": proxy},
			want:   "",
		},
		{
			name:   "uppercase HTTP_PROXY overrides lowercase http_proxy when uppercase is invalid",
			bucket: httpBucket,
			env:    map[string]string{"HTTP_PROXY": invalidProxy, "http_proxy": proxy},
			want:   "archive.objects.example",
		},
		{
			name:   "uppercase HTTP_PROXY overrides lowercase http_proxy when lowercase is invalid",
			bucket: httpBucket,
			env:    map[string]string{"HTTP_PROXY": proxy, "http_proxy": invalidProxy},
			want:   "",
		},
		{
			name:   "empty HTTP_PROXY falls back to lowercase http_proxy",
			bucket: httpBucket,
			env:    map[string]string{"HTTP_PROXY": "", "http_proxy": proxy},
			want:   "",
		},
		{
			name:   "uppercase NO_PROXY overrides lowercase no_proxy when uppercase excludes another host",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": "other.example", "no_proxy": "archive.objects.example"},
			want:   "",
		},
		{
			name:   "uppercase NO_PROXY overrides lowercase no_proxy when uppercase excludes target",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": "archive.objects.example", "no_proxy": "other.example"},
			want:   "archive.objects.example",
		},
		{
			name:   "empty NO_PROXY falls back to lowercase no_proxy",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": "", "no_proxy": "archive.objects.example"},
			want:   "archive.objects.example",
		},
		{
			name:   "NO_PROXY matches host case-insensitively",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": "ARCHIVE.OBJECTS.EXAMPLE"},
			want:   "archive.objects.example",
		},
		{
			name:   "NO_PROXY domain suffix matches subdomain",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": "objects.example"},
			want:   "archive.objects.example",
		},
		{
			name:   "NO_PROXY leading dot matches subdomain",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": ".objects.example"},
			want:   "archive.objects.example",
		},
		{
			name:   "NO_PROXY leading dot does not match bare domain",
			bucket: httpsPathStyleBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": ".objects.example"},
			want:   "",
		},
		{
			name:   "NO_PROXY wildcard disables proxy",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": "*"},
			want:   "archive.objects.example",
		},
		{
			name:   "NO_PROXY trims whitespace in comma-separated list",
			bucket: httpsBucket,
			env:    map[string]string{"HTTPS_PROXY": proxy, "NO_PROXY": " other.example , archive.objects.example "},
			want:   "archive.objects.example",
		},
		{
			name:   "localhost bypasses HTTP_PROXY",
			bucket: httpLocalhostBucket,
			env:    map[string]string{"HTTP_PROXY": proxy},
			want:   "localhost",
		},
		{
			name:   "CGI REQUEST_METHOD skips lookup when HTTP_PROXY applies",
			bucket: httpBucket,
			env:    map[string]string{"HTTP_PROXY": proxy, "REQUEST_METHOD": "GET"},
			want:   "",
		},
		{
			name:   "GCS emulator uses HTTP_PROXY from getenv",
			bucket: gcsBucket,
			env:    map[string]string{storage.GCSEmulatorVariable: "http://gcs-emu.example:4443", "HTTP_PROXY": proxy},
			want:   "",
		},
		{
			name:   "GCS emulator ignores HTTPS_PROXY for http scheme",
			bucket: gcsBucket,
			env:    map[string]string{storage.GCSEmulatorVariable: "http://gcs-emu.example:4443", "HTTPS_PROXY": proxy},
			want:   "gcs-emu.example",
		},
		{
			name:   "GCS emulator honors NO_PROXY",
			bucket: gcsBucket,
			env:    map[string]string{storage.GCSEmulatorVariable: "http://gcs-emu.example:4443", "HTTP_PROXY": proxy, "NO_PROXY": "gcs-emu.example"},
			want:   "gcs-emu.example",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkListingHost(t, tc.bucket, func(name string) string { return tc.env[name] }, tc.want)
		})
	}

	// Verify getenv is read fresh on each call, not cached across calls.
	env := map[string]string{"HTTPS_PROXY": proxy}
	getenv := func(name string) string { return env[name] }
	checkListingHost(t, httpsBucket, getenv, "")
	delete(env, "HTTPS_PROXY")
	checkListingHost(t, httpsBucket, getenv, "archive.objects.example")
}

// checkListingHost fails t unless CheckListingHost of bucket with getenv is
// host_not_found for want, or, for a want of "", nil.
func checkListingHost(t *testing.T, bucket storage.BucketRecord, getenv func(string) string, want string) {
	t.Helper()

	err := CheckListingHost(context.Background(), bucket, getenv)
	var unreachable *storage.BucketUnreachableError
	switch {
	case want == "" && err != nil:
		t.Errorf("CheckListingHost(%s %s) = %v, want nil", bucket.Provider, bucket.Name, err)
	case want != "" && (!errors.As(err, &unreachable) || unreachable.Reason != "host_not_found" || unreachable.Host != want):
		t.Errorf("CheckListingHost(%s %s) = %v, want host_not_found for %s", bucket.Provider, bucket.Name, err, want)
	}
}

// checkHost fails t unless CheckHost of bucket is host_not_found for want,
// or, for a want of "", nil.
func checkHost(t *testing.T, bucket storage.BucketRecord, want string) {
	t.Helper()

	err := CheckHost(context.Background(), bucket)
	var unreachable *storage.BucketUnreachableError
	switch {
	case want == "" && err != nil:
		t.Errorf("CheckHost(%s %s) = %v, want nil", bucket.Provider, bucket.Name, err)
	case want != "" && (!errors.As(err, &unreachable) || unreachable.Reason != "host_not_found" || unreachable.Host != want):
		t.Errorf("CheckHost(%s %s) = %v, want host_not_found for %s", bucket.Provider, bucket.Name, err, want)
	}
}

// noHostExists answers every host as one that does not exist, asking no
// resolver.
func noHostExists(_ context.Context, host string) ([]string, error) {
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// proxyVariables are the variables http.ProxyFromEnvironment reads.
var proxyVariables = []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD"}

// inProxyEnvironment reports whether this process runs t with no proxy
// variables but those of env. http.ProxyFromEnvironment reads them once
// in a process, so in the test's own process it runs t again in a child
// of this binary with the environment's proxy variables replaced by env,
// fails t unless the child ran and passed it, and is false.
func inProxyEnvironment(t *testing.T, env ...string) bool {
	t.Helper()

	const marker = "SWATHSOURCE_TEST_CHILD"
	if os.Getenv(marker) == t.Name() {
		return true
	}

	command := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	for _, variable := range os.Environ() {
		if name, _, _ := strings.Cut(variable, "="); !slices.Contains(proxyVariables, name) {
			command.Env = append(command.Env, variable)
		}
	}
	command.Env = append(command.Env, marker+"="+t.Name())
	command.Env = append(command.Env, env...)

	output, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "--- PASS: "+t.Name()) {
		t.Fatalf("the child that runs %s: %v\n%s", t.Name(), err, output)
	}
	return false
}
