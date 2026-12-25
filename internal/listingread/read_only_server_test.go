// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"fmt"
	"strings"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
)

// TestUnsupportedFeatureNamesNothingOfTheStore reports a feature the reader
// does not read, found under an error that quotes the store's request: the
// answer names the feature and the part, and nothing of the request.
func TestUnsupportedFeatureNamesNothingOfTheStore(t *testing.T) {
	cause := fmt.Errorf("GET https://datasets.s3.amazonaws.com/run/data/part-00000.parquet?X-Amz-Signature=abc for 123456789012: %w",
		&seekparquet.UnsupportedError{Code: "unsupported_encoding", Detail: "codec LZO in part data/part-00000.parquet"})
	unsupported, ok := unsupportedFeature(cause)
	if !ok {
		t.Fatal("the feature was not found")
	}
	message := unsupportedInventoryHandle(unsupported).Error()
	if !strings.Contains(message, "codec LZO") {
		t.Errorf("message = %q, want the feature named", message)
	}
	for _, secret := range []string{"datasets", "amazonaws", "X-Amz", "123456789012", "https://"} {
		if strings.Contains(message, secret) {
			t.Errorf("message says %q: %s", secret, message)
		}
	}
}
