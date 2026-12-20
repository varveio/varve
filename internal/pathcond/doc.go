// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package pathcond holds the vocabulary that a path query shares with the
// repository that answers it: the condition on one row and what it reads
// of the row, the bounds on figures and times, the refresh states, the
// registration methods, the sort fields, the key grammar and the order of
// tag values. It depends on the standard library and apierr alone, so the
// query reader (pathquery) does not depend on a repository. storage
// re-exports the names its own callers use.
package pathcond
