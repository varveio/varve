// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

// These command tests simulate a POSIX machine and shell on any test host.
func usePOSIXTargetGrammar(t *testing.T) {
	t.Helper()
	windows, typedForms := windowsTargetGrammar, formsToType
	windowsTargetGrammar, formsToType = false, true
	t.Cleanup(func() {
		windowsTargetGrammar, formsToType = windows, typedForms
	})
}
