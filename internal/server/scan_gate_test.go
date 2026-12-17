// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

// held is the turns taken now.
func (gate *scanGate) held() int {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return gate.taken
}

// queued is the requests in line now.
func (gate *scanGate) queued() int {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return len(gate.line)
}
