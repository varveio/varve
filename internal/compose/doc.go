// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package compose wires Varve's domain services, listing readers, listing
// runner, drop-offs, and server backends over store interfaces.
//
// It depends on no concrete record adapter (such as internal/sqlite), so both
// Varve's local service and hosts backed by other stores share one
// composition, one live-listing policy decorator, and one set of shared read
// bounds.
package compose
