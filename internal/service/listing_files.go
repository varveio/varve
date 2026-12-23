// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

// listingRoot is home with every symbolic link in its path resolved, once,
// when the backend is composed: the one root from which the runner writes
// and removes its listings (listingrun.Options.Home). Below it, both refuse
// a symbolic link. A home that cannot be resolved is its own root, as the
// lister opened it before.
func listingRoot(home Home) Home {
	resolved, err := resolveHomeDirectory(string(home))
	if err != nil {
		return home
	}
	return Home(resolved)
}
