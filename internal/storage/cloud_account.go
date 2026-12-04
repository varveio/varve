// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "regexp"

// gcpProjectIDForm says, for a refusal, the form gcpProjectIDPattern
// accepts: a Google Cloud project ID, or a domain-scoped one, which is a
// domain name, a colon and the ID.
const gcpProjectIDForm = "a Google Cloud project ID is 6 to 30 lowercase letters, digits and hyphens, starting with a letter and ending with a letter or digit, after an optional domain and a colon"

var (
	awsAccountIDPattern = regexp.MustCompile(`^[0-9]{12}$`)
	// gcpProjectIDPattern is the v1 path's form (checkProviderAccountID).
	gcpProjectIDPattern        = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*:)?[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	azureSubscriptionIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)
